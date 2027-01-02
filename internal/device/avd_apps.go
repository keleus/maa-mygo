package device

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

// AVDTarget is detached from the task profile. A shortcut must continue to
// open the same virtual device after the user switches profiles or ports.
type AVDTarget struct {
	Name, Address, ADB string
}

func (t AVDTarget) config() (deviceConfig, error) {
	if !model.ValidAVDName(t.Name) {
		return deviceConfig{}, errors.New("AVD 名称无效")
	}
	return parseDevice(map[string]any{
		"avd_name": t.Name, "address": t.Address, "adb": t.ADB, "launch_hidden": true,
	}, false)
}

type AVDApps struct {
	Target   AVDTarget
	Packages []string
}

// ResolveAVD only inspects ADB and local ports. Selecting a connection must
// never start the emulator or wait for Android to boot.
func ResolveAVD(ctx context.Context, cfg *model.Settings, name, adb string) (AVDTarget, error) {
	return defaultEnv().resolveAVD(ctx, cfg, name, adb)
}

func (e *env) resolveAVD(ctx context.Context, cfg *model.Settings, name, adb string) (AVDTarget, error) {
	if !model.ValidAVDName(name) {
		return AVDTarget{}, errors.New("AVD 名称无效")
	}
	adb, err := e.avdADB(adb)
	if err != nil {
		return AVDTarget{}, err
	}
	serial, err := e.chooseSerial(ctx, adb, name, cfg.Profiles, "")
	if err != nil {
		return AVDTarget{}, err
	}
	return AVDTarget{name, serial, adb}, nil
}

func (e *env) avdADB(adb string) (string, error) {
	sdk, _ := avdPaths(e.userHome(), adb)
	if candidate := filepath.Join(sdk, "platform-tools", "adb"); e.checkADBFile(candidate) == nil {
		adb = candidate
	}
	if err := e.checkADBFile(adb); err != nil {
		return "", err
	}
	return adb, nil
}

// StartManagedAVD boots only the requested instance, without launching an
// Android application, reading packages or changing the selected profile.
func StartManagedAVD(ctx context.Context, cfg *model.Settings, name, adb string, hidden bool, log func(string)) (AVDTarget, error) {
	d, err := defaultEnv().readyManagedAVD(ctx, cfg, name, adb, hidden, log)
	return AVDTarget{d.avdName, d.address, d.adb}, err
}

func (e *env) readyManagedAVD(ctx context.Context, cfg *model.Settings, name, adb string, hidden bool, log func(string)) (deviceConfig, error) {
	if e.testMode() {
		return deviceConfig{}, errors.New("测试模式禁止启动 AVD")
	}
	t, err := e.resolveAVD(ctx, cfg, name, adb)
	if err != nil {
		return deviceConfig{}, err
	}
	d, err := t.config()
	if err != nil {
		return deviceConfig{}, err
	}
	d.launchHidden = hidden
	d.viewerWindow = !hidden
	err = e.prepareAVD(ctx, nil, &d, false, log)
	return d, err
}

func ListAVDApps(ctx context.Context, cfg *model.Settings, name, adb string, log func(string)) (AVDApps, error) {
	e := defaultEnv()
	d, err := e.readyManagedAVD(ctx, cfg, name, adb, true, log)
	if err != nil {
		return AVDApps{}, err
	}
	t := AVDTarget{d.avdName, d.address, d.adb}
	apps, err := e.launchers(ctx, d)
	return AVDApps{t, apps}, err
}

// adb shell forwards its arguments to the guest shell. Pass only validated
// package names and never interpolate labels or output from the device.
var packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)*$`)

func (e *env) launchers(ctx context.Context, d deviceConfig) ([]string, error) {
	if err := e.checkAVD(ctx, d); err != nil {
		return nil, err
	}
	p := androidPlayer{env: e, device: &d, parent: ctx}
	r, err := p.shell(ctx, "cmd", "package", "query-activities", "--components", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER")
	if err != nil {
		return nil, err
	}
	if !r.Success {
		return nil, errors.New("无法读取 AVD 应用列表")
	}
	var packages []string
	for line := range strings.SplitSeq(r.Text, "\n") {
		pkg, activity, ok := strings.Cut(strings.TrimSpace(line), "/")
		if ok && activity != "" && packageName.MatchString(pkg) {
			packages = append(packages, pkg)
		}
	}
	slices.Sort(packages)
	return slices.Compact(packages), nil
}

func (e *env) checkLauncher(ctx context.Context, d deviceConfig, pkg string) error {
	if !packageName.MatchString(pkg) {
		return errors.New("应用包名无效")
	}
	apps, err := e.launchers(ctx, d)
	if err != nil {
		return err
	}
	if !slices.Contains(apps, pkg) {
		return fmt.Errorf("%s 中未找到可启动的应用 %s", d.avdName, pkg)
	}
	return nil
}

func (e *env) launchAVDApp(ctx context.Context, d deviceConfig, pkg string) error {
	if err := e.checkLauncher(ctx, d, pkg); err != nil {
		return err
	}
	if err := e.checkAVD(ctx, d); err != nil {
		return err
	}
	p := androidPlayer{env: e, device: &d, parent: ctx}
	r, err := p.shell(ctx, "am", "start", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER", "-p", pkg)
	if err != nil {
		return err
	}
	if !r.Success || strings.Contains(r.Text, "Error:") || strings.Contains(r.Text, "Exception") {
		return fmt.Errorf("无法在 %s 中启动 %s", d.avdName, pkg)
	}
	return nil
}

func (e *env) appIcon(ctx context.Context, d deviceConfig, pkg string) ([]byte, error) {
	p := androidPlayer{env: e, device: &d, parent: ctx}
	r, err := p.shell(ctx, "pm", "path", pkg)
	if err != nil {
		return nil, err
	}
	var base string
	for line := range strings.SplitSeq(r.Text, "\n") {
		path, ok := strings.CutPrefix(strings.TrimSpace(line), "package:")
		if ok && filepath.IsAbs(path) && filepath.Clean(path) == path && strings.HasSuffix(path, ".apk") {
			base = path
			break
		}
	}
	if !r.Success || base == "" {
		return nil, errors.New("无法定位应用安装包")
	}
	dir, err := os.MkdirTemp("", "mygo-shortcut-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "base.apk")
	r, err = e.run(ctx, 5*time.Minute, d.adb, "-s", d.address, "pull", base, file)
	if err != nil {
		return nil, err
	}
	if !r.Success {
		return nil, errors.New("无法提取应用安装包")
	}
	return ExtractAPKIcon(file)
}
