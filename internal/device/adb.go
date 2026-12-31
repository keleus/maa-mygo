package device

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// TCPAddress reports whether address is a host:port or [ipv6]:port ADB TCP endpoint.
func TCPAddress(address string) bool {
	idx := strings.LastIndexByte(address, ':')
	if idx < 0 {
		return false
	}
	host, portStr := address[:idx], address[idx+1:]
	if len(portStr) == 0 {
		return false
	}
	for i := 0; i < len(portStr); i++ {
		if portStr[i] < '0' || portStr[i] > '9' {
			return false
		}
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || port == 0 {
		return false
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		inner := host[1 : len(host)-1]
		addr, err := netip.ParseAddr(inner)
		return err == nil && addr.Is6() && addr.Zone() == ""
	}
	if host == "" {
		return false
	}
	for part := range strings.SplitSeq(host, ".") {
		if part == "" || strings.HasPrefix(part, "-") || strings.HasSuffix(part, "-") {
			return false
		}
		for i := 0; i < len(part); i++ {
			b := part[i]
			if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '-') {
				return false
			}
		}
	}
	return true
}

type adbEntry struct {
	serial string
	state  string
}

func parseDevices(output string) []adbEntry {
	var out []adbEntry
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		state := fields[1]
		switch state {
		case "device", "unauthorized", "offline", "authorizing":
			out = append(out, adbEntry{serial: fields[0], state: state})
		}
	}
	return out
}

func deviceStatus(entries []adbEntry, target string) string {
	for _, entry := range entries {
		if entry.serial == target {
			return entry.state
		}
	}
	return ""
}

func deviceState(output, target string) string {
	return deviceStatus(parseDevices(output), target)
}

func hasLinePrefix(text, prefix string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(strings.TrimSuffix(line, "\r"), prefix) {
			return true
		}
	}
	return false
}

func checkADB(ctx context.Context, target string, run func(ctx context.Context, args ...string) (reply, error), sleep func(context.Context, int) error) (Report, error) {
	listing, err := run(ctx, "devices")
	if err != nil {
		return Report{}, err
	}
	if !listing.Success {
		return Report{Text: "无法读取设备列表，请检查 ADB 路径和服务状态。", Bad: true}, nil
	}

	tcp := TCPAddress(target)
	hint := ""
	st := deviceStatus(parseDevices(listing.Text), target)
	if tcp && (st == "" || st == "offline") {
		// adb connect can return exit code 0 even for "failed to connect".
		res, err := run(ctx, "connect", target)
		if err != nil {
			return Report{}, err
		}
		hint = strings.ToLower(res.Text)
		connectedHint := hasLinePrefix(hint, "connected to ") || hasLinePrefix(hint, "already connected to ")
		for attempt := 0; attempt <= 3; attempt++ {
			if attempt > 0 {
				if err := sleep(ctx, attempt); err != nil {
					return Report{}, err
				}
			}
			listing, err = run(ctx, "devices")
			if err != nil {
				return Report{}, err
			}
			if !listing.Success {
				return Report{Text: "连接后无法读取设备列表，请重新检测。", Bad: true}, nil
			}
			cur := deviceStatus(parseDevices(listing.Text), target)
			// An emulator may register briefly as offline during the ADB handshake.
			if !connectedHint || (cur != "" && cur != "offline") {
				break
			}
		}
	}

	entries := parseDevices(listing.Text)
	var online []string
	for _, entry := range entries {
		if entry.state == "device" {
			online = append(online, entry.serial)
		}
	}
	report := Report{Online: online}
	current := deviceStatus(entries, target)

	var notes []string
	if current == "device" {
		notes = append(notes, fmt.Sprintf("已连接 %s。", target))
	} else if current == "" && tcp {
		report.Bad = true
		var why string
		switch {
		case strings.Contains(hint, "refused"):
			why = "连接被拒绝。请打开模拟器的 Android 调试，核对端口并按提示重启模拟器。"
		case strings.Contains(hint, "timed out") || strings.Contains(hint, "timeout"):
			why = "连接超时，请检查模拟器状态及端口。"
		case strings.Contains(hint, "authenticate") || strings.Contains(hint, "unauthorized"):
			why = "等待授权，请在设备上允许调试后重试。"
		default:
			why = "尚未连接。请核对模拟器中显示的 ADB 地址和调试开关。"
		}
		notes = append(notes, fmt.Sprintf("%s %s", target, why))
	}

	for _, entry := range entries {
		if entry.state == "device" || (current == "device" && entry.serial != target) {
			continue
		}
		report.Bad = true
		if entry.state == "offline" {
			notes = append(notes, fmt.Sprintf("%s 已离线，请检查模拟器状态后重试。", entry.serial))
		} else {
			notes = append(notes, fmt.Sprintf("%s 未授权，请解锁设备并允许 USB 调试后重试。", entry.serial))
		}
	}

	if len(report.Online) > 0 && (current != "device" || len(report.Online) > 1) {
		notes = append(notes, fmt.Sprintf("发现 %d 台在线设备：%s。", len(report.Online), strings.Join(report.Online, "、")))
	}
	if len(notes) == 0 {
		notes = append(notes, "未发现在线设备。请启用 ADB 调试，也可手动填写地址后重试。")
	}
	report.Text = strings.Join(notes, " ")
	return report, nil
}

func (e *env) detectADB(ctx context.Context, adbPath, target string) (Report, error) {
	detectCtx, cancel := context.WithTimeout(ctx, e.detectTimeout)
	defer cancel()

	report, err := checkADB(
		detectCtx,
		target,
		func(c context.Context, args ...string) (reply, error) {
			return e.run(c, 0, adbPath, args...)
		},
		func(c context.Context, _ int) error {
			return e.sleep(c, e.detectRetryDelay)
		},
	)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return Report{}, err
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errCommandTimeout) {
			if target != "" {
				return Report{}, fmt.Errorf("连接 %s 超时，请检查设备状态与端口后重试: %w", target, context.DeadlineExceeded)
			}
			return Report{}, fmt.Errorf("检测 ADB 设备超时，请检查设备状态后重试: %w", context.DeadlineExceeded)
		}
		return Report{}, fmt.Errorf("无法运行 ADB，请确认已选择可执行的 ADB 文件: %w", err)
	}
	return report, nil
}

func (e *env) preConnectADB(ctx context.Context, d deviceConfig) error {
	if d.play() {
		return nil
	}
	if err := e.checkADBFile(d.adb); err != nil {
		return err
	}
	if d.avdName != "" {
		return e.checkAVD(ctx, d)
	}
	if !d.lite && TCPAddress(d.address) {
		report, err := e.detectADB(ctx, d.adb, d.address)
		if err != nil {
			return err
		}
		// Some ADB versions canonicalize hostnames in the device list. Pass those
		// on to MaaCore even when their literal name isn't in the list.
		if report.Bad && isNumericSocketAddr(d.address) {
			return errors.New(report.Text)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func isNumericSocketAddr(address string) bool {
	_, err := netip.ParseAddrPort(address)
	return err == nil
}

type bsInstance struct {
	name        string
	port        uint16
	adbDisabled bool
	matchesFile bool
}

// BlueStacks Android Desktop stores the effective port separately for each instance.
// Only read its port settings; never probe or enumerate unrelated ports.
func instancePort(conf string) (string, uint16, bool) {
	var fallbackName string
	var fallbackPort uint16
	var hasFallback bool

	for line := range strings.SplitSeq(conf, "\n") {
		line = strings.TrimSuffix(line, "\r")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if !strings.HasPrefix(key, "bst.instance.") || !strings.HasSuffix(key, ".adb_port") {
			continue
		}
		mid := strings.TrimSuffix(strings.TrimPrefix(key, "bst.instance."), ".adb_port")
		rawPort := strings.Trim(strings.TrimSpace(value), "\"")
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || port == 0 {
			continue
		}
		if name, ok := strings.CutSuffix(mid, ".status"); ok {
			return name, uint16(port), true
		}
		fallbackName = mid
		fallbackPort = uint16(port)
		hasFallback = true
	}
	return fallbackName, fallbackPort, hasFallback
}

func validInstanceName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func listInstances(dir string) []bsInstance {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var found []bsInstance
	for _, entry := range entries {
		name := entry.Name()
		if filepath.Ext(name) != ".conf" || !entry.Type().IsRegular() {
			continue
		}
		stem := strings.TrimSuffix(name, ".conf")
		if !validInstanceName(stem) {
			continue
		}
		data, err := readBoundedFile(filepath.Join(dir, name), (1<<20)-1)
		if err != nil {
			continue
		}
		conf := string(data)
		owner, port, ok := instancePort(conf)
		if !ok {
			continue
		}
		disableKey := "bst.instance." + stem + ".enable_adb_access"
		adbDisabled := false
		for line := range strings.SplitSeq(conf, "\n") {
			line = strings.TrimSuffix(line, "\r")
			if k, v, ok := strings.Cut(line, "="); ok && k == disableKey && strings.Trim(strings.TrimSpace(v), "\"") == "0" {
				adbDisabled = true
				break
			}
		}
		found = append(found, bsInstance{
			name:        stem,
			port:        port,
			adbDisabled: adbDisabled,
			matchesFile: stem == owner,
		})
	}
	return found
}

func instanceAddresses(dir string) []string {
	instances := listInstances(dir)
	if len(instances) == 0 {
		return nil
	}
	found := make([]string, 0, len(instances))
	for _, inst := range instances {
		found = append(found, fmt.Sprintf("127.0.0.1:%d", inst.port))
	}
	slices.Sort(found)
	return slices.Compact(found)
}

func (e *env) bluestacksAddresses() []string {
	return instanceAddresses(e.instanceDir())
}

func (e *env) bluestacksInstance(address string) (bsInstance, error) {
	dir := e.instanceDir()
	if dir == "" {
		return bsInstance{}, errors.New("无法定位蓝叠实例目录")
	}
	return selectInstance(dir, address)
}

func selectInstance(dir, address string) (bsInstance, error) {
	var matching []bsInstance
	for _, inst := range listInstances(dir) {
		if address == fmt.Sprintf("127.0.0.1:%d", inst.port) || address == fmt.Sprintf("localhost:%d", inst.port) {
			matching = append(matching, inst)
		}
	}
	if len(matching) == 0 {
		return bsInstance{}, fmt.Errorf("地址 %s 未匹配蓝叠 Desktop 实例，请在设备连接页重新选择蓝叠端口", address)
	}
	if len(matching) > 1 {
		return bsInstance{}, fmt.Errorf("多个蓝叠实例使用 %s，请核对实例端口", address)
	}
	inst := matching[0]
	if !inst.matchesFile {
		return bsInstance{}, errors.New("蓝叠实例名称与配置文件不匹配，请核对实例")
	}
	if inst.adbDisabled {
		return bsInstance{}, errors.New("请先在蓝叠「设置 → 高级」打开 Android 调试")
	}
	return inst, nil
}

// PresetAddress fills a single discovered BlueStacks port when the current
// address is empty or still at the default 127.0.0.1:5555 placeholder.
func PresetAddress(current string, ports []string) string {
	if (current == "" || current == "127.0.0.1:5555") && len(ports) == 1 {
		return ports[0]
	}
	return current
}
