package device

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

func avdPaths(home, adb string) (sdk, devices string) {
	sdk = sdkRootFromADB(adb)
	if sdk == "" {
		sdk = os.Getenv("ANDROID_HOME")
	}
	if sdk == "" {
		sdk = os.Getenv("ANDROID_SDK_ROOT")
	}
	if sdk == "" {
		sdk = filepath.Join(home, "Library", "Android", "sdk")
	}
	devices = os.Getenv("ANDROID_AVD_HOME")
	if devices == "" {
		user := os.Getenv("ANDROID_USER_HOME")
		if user == "" {
			user = filepath.Join(home, ".android")
		}
		devices = filepath.Join(user, "avd")
	}
	return sdk, devices
}

// LocalAVDs lists the emulator's registration files without starting ADB or
// executing an SDK binary. The emulator rechecks availability at launch.
func LocalAVDs() ([]string, error) {
	_, root := avdPaths(defaultUserHome(), "")
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".ini")
		if ok && entry.Type().IsRegular() && model.ValidAVDName(name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// The owner marker lets a retry reuse a partial setup without taking over
// an unrelated user-created device that happens to have the same name.
func createAVD(root, name, owner string, googlePlay bool, mode string) error {
	panel, ok := avdPanels[mode]
	if !ok {
		return errors.New("显示模式无效")
	}
	if !model.ValidAVDName(name) {
		return errors.New("AVD 名称无效")
	}
	if !filepath.IsAbs(root) || strings.ContainsAny(root, "\n\r") {
		return errors.New("AVD 目录必须是绝对路径")
	}
	image, tag, label, play := systemImage, "default", "Default Android System Image", "no"
	if googlePlay {
		image, tag, label, play = googlePlayImage, "google_apis_playstore", "Google Play", "yes"
	}
	dir := filepath.Join(root, name+".avd")
	index := filepath.Join(root, name+".ini")
	entry := "avd.ini.encoding=UTF-8\npath=" + dir + "\ntarget=android-35\n"
	if _, err := os.Lstat(index); err == nil {
		data, err := readBoundedFile(index, 8192)
		id, ownerErr := readBoundedFile(filepath.Join(dir, ".maamygo-profile"), 100)
		if err != nil || ownerErr != nil || string(id) != owner || string(data) != entry {
			return fmt.Errorf("已存在同名虚拟机 %s，未覆盖，请手动绑定", name)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(root, ".maamygo-avd-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	// Publish the index last so the emulator never sees a partial configuration.
	stagedIndex := filepath.Join(stage, "device.ini")
	if err := os.WriteFile(stagedIndex, []byte(entry), 0600); err != nil {
		return err
	}
	if id, err := readBoundedFile(filepath.Join(dir, ".maamygo-profile"), 100); err == nil && string(id) == owner {
		// A previous attempt may have completed the directory before interruption.
		old, err := readBoundedFile(filepath.Join(dir, "config.ini"), avdConfigLimit)
		if err != nil {
			return err
		}
		if img := avdProperties(old)["image.sysdir.1"]; img != "" && strings.TrimRight(img, "/") != image {
			return errors.New("未完成的 AVD 使用了其他系统镜像，请更换名称")
		}
		return os.Link(stagedIndex, index)
	}
	stagedDevice := filepath.Join(stage, "device.avd")
	if err := os.Mkdir(stagedDevice, 0700); err != nil {
		return err
	}
	config := fmt.Sprintf(`avd.ini.encoding=UTF-8
avd.id=%s
avd.name=%s
abi.type=arm64-v8a
tag.id=%s
tag.display=%s
image.sysdir.1=%s/
PlayStore.enabled=%s
hw.cpu.arch=arm64
hw.cpu.ncore=4
hw.ramSize=4096
hw.gpu.enabled=yes
hw.gpu.mode=host
hw.lcd.width=%d
hw.lcd.height=%d
hw.lcd.density=%d
hw.initialOrientation=%s
hw.lcd.vsync=30
hw.audioInput=no
hw.camera.back=none
hw.camera.front=none
hw.keyboard=yes
hw.device.frame=no
showDeviceFrame=no
hw.sensors.orientation=yes
disk.dataPartition.size=32G
vm.heapSize=512
fastboot.forceColdBoot=yes
`, name, name, tag, label, image, play, panel.width, panel.height, panel.density, panel.orientation)
	if err := os.WriteFile(filepath.Join(stagedDevice, "config.ini"), []byte(config), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stagedDevice, ".maamygo-profile"), []byte(owner), 0600); err != nil {
		return err
	}
	if err := publishNewDirectory(stagedDevice, dir); err != nil {
		return fmt.Errorf("无法创建 AVD，未覆盖已有目录: %w", err)
	}
	return os.Link(stagedIndex, index)
}

func availablePair(port int) bool {
	first, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	defer first.Close()
	second, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port+1))
	if err != nil {
		return false
	}
	second.Close()
	return true
}

func (e *env) chooseSerial(ctx context.Context, adb, name string, profiles []model.Profile, fallback string) (string, error) {
	r, err := e.run(ctx, e.adbTimeout, adb, "devices")
	if err != nil {
		return "", err
	}
	if !r.Success || !strings.Contains(r.Text, "List of devices attached") {
		return "", errors.New("无法读取 ADB 设备列表")
	}
	used := map[string]bool{}
	preferred := ""
	for _, p := range profiles {
		addr, _ := p.Device["address"].(string)
		used[addr] = true
		if _, ok := model.AVDPort(addr); ok && p.Device["avd_name"] == name && preferred == "" {
			preferred = addr
		}
	}
	for _, item := range parseDevices(r.Text) {
		if _, ok := model.AVDPort(item.serial); !ok {
			continue
		}
		used[item.serial] = true
		if item.serial == preferred {
			preferred = ""
		}
		if n, _ := e.avdName(ctx, adb, item.serial); n == name {
			return item.serial, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if raw, ok := model.AVDPort(preferred); ok {
		port, _ := strconv.Atoi(raw)
		if availablePair(port) {
			return preferred, nil
		}
	}
	if raw, ok := model.AVDPort(fallback); ok && !used[fallback] {
		port, _ := strconv.Atoi(raw)
		if availablePair(port) {
			return fallback, nil
		}
	}
	for port := 5554; port <= 5682; port += 2 {
		serial := "emulator-" + strconv.Itoa(port)
		if !used[serial] && availablePair(port) {
			return serial, nil
		}
	}
	return "", errors.New("没有可用的 Android Emulator 端口")
}

func validateAPK(path string) error {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".apk") {
		return errors.New("请选择本地单文件 APK")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("无法读取所选 APK，请重新选择本地文件")
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return errors.New("无法打开 APK，请检查文件是否完整")
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name == "AndroidManifest.xml" && f.Mode().IsRegular() && f.UncompressedSize64 > 0 {
			return nil
		}
	}
	return errors.New("未找到 AndroidManifest.xml，请选择单文件 APK")
}

func (e *env) preflightAPK(ctx context.Context, path, client string) error {
	wantPkg := androidGames[client]
	if wantPkg == "" {
		return errors.New("无法确认当前区服的游戏包名")
	}
	dir, err := os.MkdirTemp("", "mygo-apk-")
	if err != nil {
		return errors.New("无法创建 APK 检查目录")
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "preflight.apk")
	if _, err := snapshotAPK(ctx, path, file); err != nil {
		return err
	}
	next, err := e.readAPKManifest(file)
	if err != nil {
		return err
	}
	if next.pkg != wantPkg {
		return errors.New("APK 包名与当前区服不一致，请检查安装包")
	}
	_, err = e.verifyAPK(ctx, file, 35)
	return err
}

func (e *env) installAPK(ctx context.Context, d deviceConfig, apk string, log func(string)) error {
	wantPkg := androidGames[d.client]
	if wantPkg == "" {
		return errors.New("无法确认当前区服的游戏包名")
	}
	dir, err := os.MkdirTemp("", "mygo-apk-")
	if err != nil {
		return errors.New("无法创建 APK 暂存目录")
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "install.apk")
	log("正在检查所选 APK")
	if _, err := snapshotAPK(ctx, apk, file); err != nil {
		return err
	}
	next, err := e.readAPKManifest(file)
	if err != nil {
		return err
	}
	if next.pkg != wantPkg {
		return errors.New("APK 包名与当前区服不一致，请检查安装包")
	}
	if err := e.checkAVD(ctx, d); err != nil {
		return err
	}
	player := &androidPlayer{env: e, device: &d, parent: ctx, log: log}
	sdkReply, err := player.shell(ctx, "getprop", "ro.build.version.sdk")
	if err != nil {
		return err
	}
	api, err := strconv.ParseInt(strings.TrimSpace(sdkReply.Text), 10, 32)
	if err != nil || !sdkReply.Success || api < 28 {
		return errors.New("无法确认 AVD 的 Android 版本，安装需要 Android 9 或更高版本")
	}
	log("正在核对 APK 签名")
	if _, err := e.verifyAPK(ctx, file, int32(api)); err != nil {
		return err
	}
	if err := e.checkAVD(ctx, d); err != nil {
		return err
	}
	log("正在安装所选 APK · " + d.avdName)
	// PackageManager's -R forbids replacement and --pkg pins the target package.
	// Never grant permissions, downgrade a package, or uninstall an existing game.
	r, err := e.run(ctx, 10*time.Minute, d.adb, "-s", d.address, "install", "--no-incremental", "-R", "--pkg", next.pkg, file)
	if err != nil {
		return fmt.Errorf("安装 APK 失败: %w", err)
	}
	if err := installResult(r); err != nil {
		return err
	}
	now, err := player.installedGame(ctx, next.pkg)
	if err != nil || now.code != next.code {
		return errors.New("安装结束，但未能确认游戏版本，请检查 AVD")
	}
	log("所选 APK 已安装 · " + next.version() + " · " + d.avdName)
	return nil
}

func installResult(r reply) error {
	if !r.Success || !hasLinePrefix(r.Text, "Success") {
		for code, hint := range map[string]string{
			"INSTALL_FAILED_UPDATE_INCOMPATIBLE":    "APK 签名与已安装应用不一致，无法更新",
			"INSTALL_FAILED_VERSION_DOWNGRADE":      "所选 APK 版本过低，无法降级",
			"INSTALL_FAILED_ALREADY_EXISTS":         "同包名应用已存在，未覆盖",
			"INSTALL_FAILED_INSUFFICIENT_STORAGE":   "虚拟机存储空间不足",
			"INSTALL_FAILED_NO_MATCHING_ABIS":       "请选择支持 ARM64 的 APK",
			"INSTALL_FAILED_OLDER_SDK":              "该 APK 需要更高版本的 Android，请选择与当前系统兼容的版本",
			"INSTALL_FAILED_DEPRECATED_SDK_VERSION": "该 APK 面向的 Android 版本过低，请选择较新的安装包",
			"INSTALL_FAILED_MISSING_SPLIT":          "请使用完整的单文件 APK",
		} {
			if strings.Contains(r.Text, code) {
				return errors.New(hint)
			}
		}
		return errors.New("安装 APK 失败，请确认安装包完整且兼容")
	}
	return nil
}

type AVDSetup struct {
	Name, APK, Mode          string
	Bind, Hidden, GooglePlay bool
}

// SetupAVD is called only by the explicit SDK consent dialog. It prepares a
// detached profile, leaving the caller to commit the binding after success.
func SetupAVD(ctx context.Context, cfg *model.Settings, setup AVDSetup, log func(string)) (map[string]any, error) {
	e := defaultEnv()
	if e.testMode() || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return nil, errors.New("当前环境禁止安装 Android 模拟器")
	}
	return e.setupAVD(ctx, cfg, setup, log)
}

func (e *env) setupAVD(ctx context.Context, cfg *model.Settings, setup AVDSetup, log func(string)) (map[string]any, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	p := cfg.Profiles[cfg.Selected].Clone()
	if setup.Bind && p.Device["touch"] == "MacPlayTools" {
		return nil, errors.New("当前配置不适用新建 AVD")
	}
	name, apk := setup.Name, setup.APK
	if setup.Mode == "" {
		setup.Mode = AVDTablet
	}
	if _, ok := avdPanels[setup.Mode]; !ok {
		return nil, errors.New("显示模式无效")
	}
	if !model.ValidAVDName(name) {
		return nil, errors.New("请填写有效的 AVD 名称")
	}
	existingADB, _ := p.Device["adb"].(string)
	sdk, root := avdPaths(e.userHome(), existingADB)
	if _, err := os.Lstat(filepath.Join(root, name+".ini")); !os.IsNotExist(err) {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("已存在 AVD %s，请选择其他名称", name)
	}
	if apk != "" {
		client, _ := p.Device["client"].(string)
		if client == "" {
			client = "Official"
		}
		if err := e.preflightAPK(ctx, apk, client); err != nil {
			return nil, err
		}
	}
	if err := e.prepareSDK(ctx, sdk, setup.GooglePlay, log); err != nil {
		return nil, err
	}
	adb := filepath.Join(sdk, "platform-tools", "adb")
	serial, err := e.chooseSerial(ctx, adb, name, cfg.Profiles, "")
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := createAVD(root, name, p.ID, setup.GooglePlay, setup.Mode); err != nil {
		return nil, err
	}
	log("准备虚拟机 · " + name + " · " + serial)
	p.Device["avd_name"], p.Device["address"], p.Device["adb"] = name, serial, adb
	p.Device["launch"], p.Device["bluestacks_fullscreen"] = "", false
	p.Device["launch_hidden"] = setup.Hidden
	if !setup.Bind && p.Device["touch"] == "MacPlayTools" {
		p.Device["touch"] = "adb"
	}
	if err := e.readyForInstall(ctx, p, apk, true, log); err != nil {
		log("已保留 " + name + "，可在「AVD 管理」中选择它继续。当前设备绑定未更改。")
		return nil, err
	}
	return p.Device, nil
}

// InstallAPK targets only the named AVD already bound to the profile.
func InstallAPK(ctx context.Context, p model.Profile, apk string, log func(string)) error {
	e := defaultEnv()
	if e.testMode() {
		return errors.New("测试模式禁止安装 APK")
	}
	if err := validateAPK(apk); err != nil {
		return err
	}
	return e.readyForInstall(ctx, p, apk, false, log)
}

func (e *env) readyForInstall(ctx context.Context, p model.Profile, apk string, viewer bool, log func(string)) error {
	d, err := e.prepareInstallTarget(ctx, p, viewer, log)
	if err != nil {
		return err
	}
	if apk != "" {
		return e.installAPK(ctx, d, apk, log)
	}
	return ctx.Err()
}

func (e *env) prepareInstallDevice(ctx context.Context, p model.Profile, log func(string)) (deviceConfig, error) {
	return e.prepareInstallTarget(ctx, p, false, log)
}

func (e *env) prepareInstallTarget(ctx context.Context, p model.Profile, viewer bool, log func(string)) (deviceConfig, error) {
	d, err := parseDevice(p.Device, false)
	d.viewerWindow = viewer
	if err != nil {
		return d, err
	}
	if d.avdName == "" {
		return d, errors.New("请先绑定 AVD")
	}
	if err := e.checkADBFile(d.adb); err != nil {
		return d, err
	}
	err = e.prepareAVD(ctx, nil, &d, false, log)
	return d, err
}
