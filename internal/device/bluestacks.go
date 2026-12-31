package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

const (
	focusQuery       = "dumpsys window displays | grep -E 'Display: mDisplayId=|mCurrentFocus=|mFocusedApp='"
	legacyFocusQuery = "dumpsys window | grep -E 'mCurrentFocus=|mFocusedApp='"
)

func validPackageName(name string) bool {
	if !strings.Contains(name, ".") {
		return false
	}
	for part := range strings.SplitSeq(name, ".") {
		if part == "" {
			return false
		}
		for i := 0; i < len(part); i++ {
			b := part[i]
			if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_') {
				return false
			}
		}
	}
	return true
}

func resolvePackage(layers []string, client string) (string, error) {
	for i := len(layers) - 1; i >= 0; i-- {
		data, err := readBoundedFile(filepath.Join(layers[i], "resource", "config.json"), 16<<20)
		if err != nil {
			continue
		}
		var doc struct {
			PackageName map[string]string `json:"packageName"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			continue
		}
		name, ok := doc.PackageName[client]
		if ok && validPackageName(name) {
			return name, nil
		}
	}
	return "", fmt.Errorf("MaaCore 资源中找不到 %s 的安卓包名", client)
}

func parseLauncher(output, pkg string) string {
	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		p, activity, ok := strings.Cut(trimmed, "/")
		if !ok || p != pkg || activity == "" {
			continue
		}
		valid := true
		for i := 0; i < len(activity); i++ {
			b := activity[i]
			if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '.' || b == '_') {
				valid = false
				break
			}
		}
		if valid {
			return trimmed
		}
	}
	return ""
}

type displayFocus struct {
	focus   string
	app     string
	focusOK bool
	appOK   bool
}

func looksLikeDisplayHeader(line string) bool {
	return strings.HasPrefix(line, "Display:") && strings.Contains(line, "mDisplayId=")
}

func parseDisplayID(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "Display: mDisplayId=")
	if !ok || rest == "" || rest[0] < '0' || rest[0] > '9' {
		return "", false
	}
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end < len(rest) && rest[end] != ' ' && rest[end] != '\t' {
		return "", false
	}
	return rest[:end], true
}

// parseDisplayFocus extracts mCurrentFocus and mFocusedApp for display 0 when
// per-display headers are present (e.g. Android 10+ with scrcpy or virtual
// displays), or the sole focus section when no display headers appear.
func parseDisplayFocus(output string) displayFocus {
	seenDisplay := false
	seenDisplay0 := false
	inTarget := true
	focusCount := 0
	appCount := 0
	var focus, app string
	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if looksLikeDisplayHeader(trimmed) {
			id, ok := parseDisplayID(trimmed)
			if !ok {
				return displayFocus{}
			}
			if !seenDisplay && (focusCount > 0 || appCount > 0) {
				return displayFocus{}
			}
			seenDisplay = true
			if id == "0" {
				if seenDisplay0 {
					return displayFocus{}
				}
				seenDisplay0 = true
				inTarget = true
			} else {
				inTarget = false
			}
			continue
		}
		if !inTarget {
			continue
		}
		if strings.HasPrefix(trimmed, "mCurrentFocus=") {
			focusCount++
			if focusCount > 1 {
				return displayFocus{}
			}
			focus = trimmed
		} else if strings.HasPrefix(trimmed, "mFocusedApp=") {
			appCount++
			if appCount == 1 {
				app = trimmed
			}
		}
	}
	if (seenDisplay && !seenDisplay0) || focusCount != 1 {
		return displayFocus{}
	}
	return displayFocus{
		focus:   focus,
		app:     app,
		focusOK: true,
		appOK:   appCount == 1,
	}
}

func isFocusedWindow(line, pkg string) bool {
	return strings.HasPrefix(line, "mCurrentFocus=Window{") && hasComponent(line, pkg)
}

func isFocused(output, pkg string) bool {
	d := parseDisplayFocus(output)
	return d.focusOK && isFocusedWindow(d.focus, pkg)
}

func hasComponent(line, pkg string) bool {
	for field := range strings.FieldsSeq(line) {
		if p, _, ok := strings.Cut(field, "/"); ok && p == pkg {
			return true
		}
	}
	return false
}

type androidPlayer struct {
	env    *env
	device *deviceConfig
	parent context.Context
	log    func(string)
}

func (p *androidPlayer) label() string {
	if p.device.avdName != "" {
		return "AVD " + p.device.avdName
	}
	return "蓝叠"
}

func (p *androidPlayer) wait(ctx context.Context, reason string) error {
	if err := p.parent.Err(); err != nil {
		return fmt.Errorf("已停止: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("等待%s超时，请检查%s实例、调试开关和游戏状态: %w", reason, p.label(), err)
	}
	if err := p.env.sleep(ctx, p.env.pollInterval); err != nil {
		if p.parent.Err() != nil {
			return fmt.Errorf("已停止: %w", p.parent.Err())
		}
		return fmt.Errorf("等待%s超时，请检查%s实例、调试开关和游戏状态: %w", reason, p.label(), err)
	}
	return nil
}

func (p *androidPlayer) adb(ctx context.Context, args ...string) (reply, error) {
	if err := p.parent.Err(); err != nil {
		return reply{}, fmt.Errorf("已停止: %w", err)
	}
	res, err := p.env.run(ctx, p.env.adbTimeout, p.device.adb, args...)
	if err != nil {
		if p.parent.Err() != nil {
			return reply{}, fmt.Errorf("已停止: %w", p.parent.Err())
		}
		if errors.Is(err, errCommandTimeout) || errors.Is(err, context.DeadlineExceeded) {
			return reply{}, fmt.Errorf("%s ADB 响应超时，请检查模拟器和端口: %w", p.label(), err)
		}
		return reply{}, fmt.Errorf("无法运行 ADB，请检查可执行文件路径: %w", err)
	}
	return res, nil
}

func (p *androidPlayer) shell(ctx context.Context, cmd ...string) (reply, error) {
	args := make([]string, 0, 3+len(cmd))
	args = append(args, "-s", p.device.address, "shell")
	args = append(args, cmd...)
	return p.adb(ctx, args...)
}

func (p *androidPlayer) online(ctx context.Context) (bool, error) {
	list, err := p.adb(ctx, "devices")
	if err != nil {
		return false, err
	}
	if !list.Success {
		return false, errors.New("无法读取 ADB 设备列表")
	}
	switch deviceState(list.Text, p.device.address) {
	case "device":
		return true, nil
	case "unauthorized", "authorizing":
		return false, errors.New("蓝叠尚未授权，请在模拟器中允许 ADB 调试")
	default:
		return false, nil
	}
}

func (p *androidPlayer) connect(ctx context.Context) (bool, error) {
	ok, err := p.online(ctx)
	if err != nil || ok {
		return ok, err
	}
	res, err := p.adb(ctx, "connect", p.device.address)
	if err != nil {
		return false, err
	}
	if strings.Contains(res.Text, "failed to authenticate") {
		return false, errors.New("请在蓝叠中允许 ADB 调试")
	}
	// The handshake may finish before the device appears in the list.
	// A refusal can also exit with code 0.
	ok, err = p.online(ctx)
	if err != nil {
		return false, err
	}
	if ok {
		return true, nil
	}
	return hasLinePrefix(res.Text, "connected to ") || hasLinePrefix(res.Text, "already connected to "), nil
}

func (p *androidPlayer) open(ctx context.Context, instance, pkg string) error {
	if p.env.testMode() {
		return errors.New("测试模式下禁止启动外部应用")
	}
	if !p.env.isDir(p.device.launch) {
		return fmt.Errorf("找不到应用 · %s", p.device.launch)
	}
	args := []string{"-g", "-n"}
	if p.device.hiddenLaunch() {
		args = append(args, "-j")
	}
	args = append(args,
		p.device.launch,
		"--args",
		"--player",
		"--guest",
		"--present=embed",
		"--chrome=mac",
		"--vm="+instance,
	)
	if pkg != "" {
		args = append(args, "--launch-package="+pkg)
		p.log(fmt.Sprintf("启动蓝叠 %s，请求直接打开 %s", instance, pkg))
	} else {
		p.log(fmt.Sprintf("启动蓝叠 %s", instance))
	}
	res, err := p.env.openApp(ctx, args)
	if err != nil {
		if p.parent.Err() != nil {
			return fmt.Errorf("已停止: %w", p.parent.Err())
		}
		return fmt.Errorf("无法启动蓝叠: %w", err)
	}
	if !res.Success {
		return fmt.Errorf("启动蓝叠失败 · %s", strings.TrimSpace(res.Text))
	}
	return nil
}

func (p *androidPlayer) androidReady(ctx context.Context) (bool, error) {
	ok, err := p.connect(ctx)
	if err != nil || !ok {
		return false, err
	}
	return p.bootComplete(ctx)
}

func (p *androidPlayer) bootComplete(ctx context.Context) (bool, error) {
	prop, err := p.shell(ctx, "getprop", "sys.boot_completed")
	if err != nil {
		return false, err
	}
	if !prop.Success || strings.TrimSpace(prop.Text) != "1" {
		return false, nil
	}
	pm, err := p.shell(ctx, "pm", "path", "android")
	if err != nil {
		return false, err
	}
	return pm.Success && hasLinePrefix(pm.Text, "package:"), nil
}

func (p *androidPlayer) waitAndroid(ctx context.Context) error {
	p.log(fmt.Sprintf("等待蓝叠 ADB 和 Android 就绪 · %s", p.device.address))
	for {
		ready, err := p.androidReady(ctx)
		if err == nil && ready {
			return nil
		}
		if err != nil {
			// The port forward can accept TCP well before adbd can complete a handshake.
			if !(errors.Is(err, errCommandTimeout) && ctx.Err() == nil) {
				if p.parent.Err() != nil {
					return fmt.Errorf("已停止: %w", p.parent.Err())
				}
				if ctx.Err() != nil {
					return fmt.Errorf("等待蓝叠和 Android 就绪超时，请检查蓝叠实例、调试开关和游戏状态: %w", ctx.Err())
				}
				return err
			}
		}
		if err := p.wait(ctx, "蓝叠和 Android 就绪"); err != nil {
			return err
		}
	}
}

func (p *androidPlayer) gameOpen(ctx context.Context, pkg string) (bool, error) {
	focus, err := p.shell(ctx, focusQuery)
	if err != nil {
		return false, err
	}
	if focus.Success && !strings.Contains(focus.Text, "mCurrentFocus=") && strings.Contains(focus.Text, "Display: mDisplayId=") {
		// Android 9 prints per-display headers under `displays` while keeping
		// global mCurrentFocus in the main window dump.
		focus, err = p.shell(ctx, legacyFocusQuery)
		if err != nil {
			return false, err
		}
	}
	return focus.Success && isFocused(focus.Text, pkg), nil
}

func (p *androidPlayer) startGame(ctx context.Context, pkg string, cold bool) error {
	pathReply, err := p.shell(ctx, "pm", "path", pkg)
	if err != nil {
		return err
	}
	if !pathReply.Success || !hasLinePrefix(pathReply.Text, "package:") {
		return fmt.Errorf("%s 未安装 %s，请检查实例和游戏区服", p.label(), pkg)
	}
	grace := p.env.now().Add(p.env.directGrace)
	for {
		open, err := p.gameOpen(ctx, pkg)
		if err != nil {
			return err
		}
		if open {
			p.log(fmt.Sprintf("明日方舟已在前台 · %s", pkg))
			return nil
		}
		if !cold || !p.env.now().Before(grace) {
			break
		}
		if err := p.wait(ctx, "蓝叠直启游戏"); err != nil {
			return err
		}
	}
	p.log(fmt.Sprintf("通过 ADB 启动明日方舟 · %s", pkg))
	// Desktop can resolve a package-only intent yet refuse to launch it.
	// Ask the selected guest for its exported launcher component.
	resolved, err := p.shell(
		ctx,
		"cmd",
		"package",
		"resolve-activity",
		"--brief",
		"-a",
		"android.intent.action.MAIN",
		"-c",
		"android.intent.category.LAUNCHER",
		"-p",
		pkg,
	)
	if err != nil {
		return err
	}
	component := ""
	if resolved.Success {
		component = parseLauncher(resolved.Text, pkg)
	}
	if component == "" {
		return fmt.Errorf("未找到 %s 的启动入口", pkg)
	}
	open, err := p.gameOpen(ctx, pkg)
	if err != nil {
		return err
	}
	if open {
		return nil
	}
	start, err := p.shell(
		ctx,
		"am",
		"start",
		"--activity-single-top",
		"-a",
		"android.intent.action.MAIN",
		"-c",
		"android.intent.category.LAUNCHER",
		"-n",
		component,
	)
	if err != nil {
		return err
	}
	if !start.Success || strings.Contains(start.Text, "Error:") || strings.Contains(start.Text, "Exception") {
		return fmt.Errorf("无法启动 %s · %s", pkg, strings.TrimSpace(start.Text))
	}
	for {
		open, err := p.gameOpen(ctx, pkg)
		if err != nil {
			return err
		}
		if open {
			p.log(fmt.Sprintf("明日方舟已在前台 · %s", pkg))
			return nil
		}
		if err := p.wait(ctx, "明日方舟进入前台"); err != nil {
			return err
		}
	}
}

func (e *env) prepareBlueStacks(ctx context.Context, layers []string, p *model.Profile, d *deviceConfig, startGame bool, log func(string)) error {
	if !d.bluestacks() {
		return errors.New("请在设备连接页开启蓝叠 Desktop 自动启动")
	}
	inst, err := e.bluestacksInstance(d.address)
	if err != nil {
		return err
	}
	canonical := fmt.Sprintf("127.0.0.1:%d", inst.port)
	d.address = canonical
	if p.Device != nil {
		p.Device["address"] = canonical
	}
	pkg := ""
	if startGame {
		pkg, err = resolvePackage(layers, d.client)
		if err != nil {
			return err
		}
	}

	begin := e.now()
	bootCtx, cancel := context.WithTimeout(ctx, e.bootTimeout)
	defer cancel()

	player := &androidPlayer{
		env:    e,
		device: d,
		parent: ctx,
		log:    log,
	}

	var cold bool
	connected, err := player.connect(bootCtx)
	if err != nil {
		// A booting VM can already accept TCP while ADB is still stalled.
		if errors.Is(err, errCommandTimeout) && bootCtx.Err() == nil {
			cold = false
		} else {
			return err
		}
	} else {
		cold = !connected
	}

	if cold {
		if err := player.open(bootCtx, inst.name, pkg); err != nil {
			return err
		}
	}
	if err := player.waitAndroid(bootCtx); err != nil {
		return err
	}
	afterInst, err := e.bluestacksInstance(d.address)
	if err != nil || afterInst.name != inst.name {
		return errors.New("蓝叠实例端口已变化，请在设备连接页重新选择")
	}
	desktop, err := player.shell(bootCtx, "pm", "path", "com.bluestacks.polaris")
	if err != nil {
		return err
	}
	if !desktop.Success || !hasLinePrefix(desktop.Text, "package:") {
		return errors.New("该端口未连接蓝叠 Desktop，请核对设备地址")
	}
	log(fmt.Sprintf("蓝叠 %s 已就绪 · %.1f 秒", inst.name, e.now().Sub(begin).Seconds()))

	if pkg != "" {
		if err := player.startGame(bootCtx, pkg, cold); err != nil {
			return err
		}
		if d.bluestacksFullscreen {
			if err := player.fullscreen(bootCtx, pkg); err != nil {
				return fmt.Errorf("请在蓝叠窗口菜单中选择「全屏」，或在设备连接页关闭自动全屏后重试: %w", err)
			}
		}
	}
	return nil
}

func playCoverBundleID(client string) string {
	switch client {
	case "YoStarEN":
		return "com.YoStarEN.Arknights"
	case "YoStarJP":
		return "com.YoStarJP.Arknights"
	case "YoStarKR":
		return "com.YoStarKR.Arknights"
	case "txwy":
		return "tw.txwy.ios.arknights"
	default:
		return "com.hypergryph.arknights"
	}
}

func (e *env) launchApp(ctx context.Context, p *model.Profile, d deviceConfig, log func(string)) error {
	auto := anyEnabledStartupLaunches(p.Tasks)
	var appPath string
	switch {
	case d.launch != "":
		appPath = d.launch
	case auto && d.play():
		home := e.userHome()
		if home == "" {
			return errors.New("无法定位用户主目录")
		}
		id := playCoverBundleID(d.client)
		appPath = filepath.Join(home, "Library", "Containers", "io.playcover.PlayCover", "Applications", id+".app")
	default:
		return nil
	}

	if e.testMode() {
		return errors.New("测试模式下禁止启动外部应用")
	}
	if !e.isDir(appPath) {
		return fmt.Errorf("找不到应用 · %s", appPath)
	}
	log(fmt.Sprintf("启动应用，等待 %d 秒", d.waitSeconds))
	var args []string
	if d.hiddenLaunch() {
		args = append(args, "-g", "-j")
	}
	args = append(args, appPath)
	res, err := e.openApp(ctx, args)
	if err != nil {
		return fmt.Errorf("启动应用失败: %w", err)
	}
	if !res.Success {
		return errors.New("启动应用失败")
	}
	if d.waitSeconds > 0 {
		if err := e.sleep(ctx, time.Duration(d.waitSeconds)*time.Second); err != nil {
			return fmt.Errorf("已停止: %w", err)
		}
	}
	return nil
}
