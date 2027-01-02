package device

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/keleus/maa-mygo/internal/model"
)

func sdkRootFromADB(adb string) string {
	if !filepath.IsAbs(adb) {
		return ""
	}
	dir := filepath.Dir(filepath.Clean(adb))
	if filepath.Base(dir) != "platform-tools" {
		return ""
	}
	root := filepath.Dir(dir)
	if !filepath.IsAbs(root) || root == "/" {
		return ""
	}
	return root
}

// Only use the emulator in an SDK installation. Prefer the SDK that owns the
// configured platform-tools/adb so ADB and Emulator never diverge across SDKs.
func (e *env) emulatorPath(adb string) (string, error) {
	roots := []string{
		sdkRootFromADB(adb),
		os.Getenv("ANDROID_HOME"),
		os.Getenv("ANDROID_SDK_ROOT"),
		filepath.Join(e.userHome(), "Library", "Android", "sdk"),
	}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			continue
		}
		path := filepath.Join(root, "emulator", "emulator")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && isExecutableFile(info) {
			return path, nil
		}
	}
	return "", errors.New("找不到 Android Emulator，请安装 SDK 模拟器组件或选择同一 SDK 下的 platform-tools/adb")
}

// AVD lifetime is independent of the worker. Do not inherit its output pipes
// or kill the emulator when the queue finishes or the user stops waiting.
func startAVD(path string, args ...string) (<-chan error, error) {
	cmd := exec.Command(path, args...)
	detachCommand(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return done, nil
}

// AVDGRPCPort maps an emulator console serial (emulator-5554..5682) to a
// deterministic loopback gRPC port starting at Android Emulator's default 8554.
func AVDGRPCPort(serial string) (int, bool) {
	raw, ok := model.AVDPort(serial)
	if !ok {
		return 0, false
	}
	console, err := strconv.Atoi(raw)
	if err != nil || console < 5554 || console%2 != 0 {
		return 0, false
	}
	return 8554 + (console-5554)/2, true
}

func availableLoopbackPort(port int) bool {
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

func (p *androidPlayer) launchAVD(ctx context.Context) (<-chan error, error) {
	if p.env.testMode() {
		return nil, errors.New("测试模式下禁止启动外部应用")
	}
	d := p.device
	path, err := p.env.emulatorPath(d.adb)
	if err != nil {
		return nil, err
	}
	list, err := p.env.run(ctx, p.env.adbTimeout, path, "-list-avds")
	if err != nil {
		return nil, fmt.Errorf("无法列出 AVD: %w", err)
	}
	names := strings.Split(strings.ReplaceAll(list.Text, "\r\n", "\n"), "\n")
	if !list.Success || !slices.Contains(names, d.avdName) {
		return nil, fmt.Errorf("找不到 AVD %s，请核对 Android Emulator 的虚拟机名称", d.avdName)
	}
	port, _ := model.AVDPort(d.address) // validated by parseDevice
	args := []string{"-avd", d.avdName, "-port", port, "-no-boot-anim", "-no-snapshot", "-no-metrics"}
	if grpcPort, ok := AVDGRPCPort(d.address); ok && availableLoopbackPort(grpcPort) {
		args = append(args, "-grpc", strconv.Itoa(grpcPort), "-grpc-use-token")
	}
	if d.launchHidden || d.viewerWindow {
		args = append(args, "-no-window")
	}
	if d.launchHidden {
		args = append(args, "-no-audio")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.log(fmt.Sprintf("启动 AVD %s · %s", d.avdName, d.address))
	done, err := p.env.startAVD(path, args...)
	if err != nil {
		return nil, fmt.Errorf("启动 AVD 失败: %w", err)
	}
	return done, nil
}

func (e *env) avdName(ctx context.Context, adb, serial string) (string, error) {
	r, err := e.run(ctx, e.adbTimeout, adb, "-s", serial, "emu", "avd", "name")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(r.Text)
	if !r.Success || len(fields) != 2 || fields[1] != "OK" {
		return "", nil
	}
	return fields[0], nil
}

func (e *env) checkAVD(ctx context.Context, d deviceConfig) error {
	name, err := e.avdName(ctx, d.adb, d.address)
	if err != nil {
		return err
	}
	if name == "" {
		return fmt.Errorf("无法确认 %s 的 AVD 名称，请检查模拟器状态", d.address)
	}
	if name != d.avdName {
		return fmt.Errorf("%s 当前为 AVD %s，与配置的 %s 不符，请核对设备序列号", d.address, name, d.avdName)
	}
	return nil
}

// CheckAVD verifies the binding again before a completion action, including
// on scheduled failures where the worker may never have connected.
func CheckAVD(ctx context.Context, values map[string]any) error {
	d, err := parseDevice(values, false)
	if err != nil || d.avdName == "" {
		return err
	}
	e := defaultEnv()
	if err := e.checkADBFile(d.adb); err != nil {
		return err
	}
	return e.checkAVD(ctx, d)
}

// The emulator console can be ready before adbd. Do not start a second
// copy during that interval, or when this AVD is already on another port.
func (p *androidPlayer) startMissingAVD(ctx context.Context, entries []adbEntry) (<-chan error, error) {
	d := p.device
	name, err := p.env.avdName(ctx, d.adb, d.address)
	if err != nil || name == d.avdName {
		return nil, err
	}
	if name != "" {
		return nil, fmt.Errorf("%s 已被 AVD %s 占用", d.address, name)
	}
	for _, other := range entries {
		if _, ok := model.AVDPort(other.serial); !ok || other.state != "device" {
			continue
		}
		if existing, _ := p.env.avdName(ctx, d.adb, other.serial); existing == d.avdName {
			return nil, fmt.Errorf("AVD %s 已在 %s 运行，请核对设备序列号", d.avdName, other.serial)
		}
	}
	return p.launchAVD(ctx)
}

func (p *androidPlayer) avdReady(ctx context.Context) (bool, error) {
	if err := p.env.checkAVD(ctx, *p.device); err != nil {
		return false, err
	}
	return p.bootComplete(ctx)
}

func (p *androidPlayer) waitAVD(ctx context.Context) error {
	d := p.device
	var done <-chan error
	p.log(fmt.Sprintf("等待 AVD %s 和 Android 就绪 · %s", d.avdName, d.address))
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			if err == nil {
				err = errors.New("进程已退出")
			}
			return fmt.Errorf("AVD %s 启动后提前退出，请检查端口占用和实例状态: %w", d.avdName, err)
		default:
		}
		list, err := p.adb(ctx, "devices")
		if err == nil {
			if !list.Success || !strings.Contains(list.Text, "List of devices attached") {
				return errors.New("无法读取 ADB 设备列表")
			}
			entries := parseDevices(list.Text)
			switch deviceStatus(entries, d.address) {
			case "unauthorized", "authorizing":
				return errors.New("请在 AVD 中允许 ADB 调试")
			case "device":
				var ready bool
				ready, err = p.avdReady(ctx)
				if ready && err == nil {
					return p.env.checkAVD(ctx, *d)
				}
			case "":
				if done == nil {
					done, err = p.startMissingAVD(ctx, entries)
				}
			}
		}
		if err != nil && !errors.Is(err, errCommandTimeout) {
			return err
		}
		if err := p.wait(ctx, "AVD 和 Android 就绪"); err != nil {
			return err
		}
	}
}

func (e *env) prepareAVD(ctx context.Context, layers []string, d *deviceConfig, startGame bool, log func(string)) error {
	var pkg string
	if startGame {
		var err error
		pkg, err = resolvePackage(layers, d.client)
		if err != nil {
			return err
		}
	}
	begin := e.now()
	boot, cancel := context.WithTimeout(ctx, e.bootTimeout)
	defer cancel()
	player := &androidPlayer{env: e, device: d, parent: ctx, log: log}
	if err := player.waitAVD(boot); err != nil {
		return fmt.Errorf("AVD %s 未就绪: %w", d.avdName, err)
	}
	log(fmt.Sprintf("AVD %s 已就绪 · %.1f 秒", d.avdName, e.now().Sub(begin).Seconds()))
	if startGame {
		return player.startGame(boot, pkg, false)
	}
	return nil
}
