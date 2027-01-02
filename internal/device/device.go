// Package device handles ADB device discovery, pre-connection checks,
// explicit app/emulator launching, and Android readiness.
package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/model"
)

// BlueStacksApp is the default macOS bundle path for BlueStacks Desktop.
const BlueStacksApp = "/Applications/BlueStacks Desktop.app"

// Report is the structured outcome of an ADB device inspection.
type Report struct {
	Text   string
	Online []string
	Bad    bool
}

type reply struct {
	Success bool
	Text    string
}

type env struct {
	run               func(ctx context.Context, timeout time.Duration, prog string, args ...string) (reply, error)
	startAVD          func(string, ...string) (<-chan error, error)
	openApp           func(ctx context.Context, args []string) (reply, error)
	sleep             func(ctx context.Context, d time.Duration) error
	now               func() time.Time
	userHome          func() string
	instanceDir       func() string
	testMode          func() bool
	testHome          func() string
	isDir             func(string) bool
	checkADBFile      func(string) error
	readAPKManifest   func(string) (apkManifest, error)
	verifyAPK         func(context.Context, string, int32) (string, error)
	detectTimeout     time.Duration
	detectRetryDelay  time.Duration
	bootTimeout       time.Duration
	directGrace       time.Duration
	adbTimeout        time.Duration
	fullscreenTimeout time.Duration
	pollInterval      time.Duration
}

func defaultEnv() *env {
	e := &env{
		startAVD:          startAVD,
		sleep:             sleepContext,
		now:               time.Now,
		userHome:          defaultUserHome,
		testMode:          defaultTestMode,
		testHome:          func() string { return os.Getenv("MAA_MAC_HOME") },
		isDir:             defaultIsDir,
		readAPKManifest:   readAPKManifest,
		verifyAPK:         verifyAPK,
		detectTimeout:     12 * time.Second,
		detectRetryDelay:  150 * time.Millisecond,
		bootTimeout:       90 * time.Second,
		directGrace:       8 * time.Second,
		adbTimeout:        6 * time.Second,
		fullscreenTimeout: 15 * time.Second,
		pollInterval:      500 * time.Millisecond,
	}
	e.instanceDir = func() string {
		home := e.userHome()
		if home == "" {
			return ""
		}
		return filepath.Join(home, "Library", "Application Support", "BlueStacks_polar", "instances")
	}
	e.checkADBFile = func(path string) error {
		return validateExecutableADB(e, path)
	}
	e.run = func(ctx context.Context, timeout time.Duration, prog string, args ...string) (reply, error) {
		return execCommand(ctx, timeout, prog, args...)
	}
	e.openApp = func(ctx context.Context, args []string) (reply, error) {
		return openMacApp(ctx, e, args)
	}
	return e
}

func defaultTestMode() bool {
	if _, ok := os.LookupEnv("MAA_MAC_TEST"); ok {
		return true
	}
	if _, ok := os.LookupEnv("MAA_MAC_SMOKE"); ok {
		return true
	}
	return false
}

func defaultUserHome() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func defaultIsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type deviceConfig struct {
	client               string
	touch                string
	address              string
	adb                  string
	capture              string
	lite                 bool
	launch               string
	avdName              string
	launchHidden         bool
	viewerWindow         bool // use MaaMyGO for display, keep emulator audio
	bluestacksFullscreen bool
	waitSeconds          int
}

func (d deviceConfig) play() bool {
	return d.touch == "MacPlayTools"
}

func (d deviceConfig) hiddenLaunch() bool {
	return d.launchHidden && !d.play() && d.launch != ""
}

func (d deviceConfig) bluestacks() bool {
	return !d.play() && isBlueStacksApp(d.launch)
}

func isBlueStacksApp(path string) bool {
	return filepath.Base(path) == filepath.Base(BlueStacksApp)
}

// IsBlueStacksTarget also recognizes an already running instance without an
// auto-launch app. Never infer BlueStacks from a hard-coded port alone.
func IsBlueStacksTarget(launch, address string) bool {
	if launch != "" {
		return isBlueStacksApp(launch)
	}
	if !strings.HasPrefix(address, "127.0.0.1:") && !strings.HasPrefix(address, "localhost:") {
		return false
	}
	_, err := defaultEnv().bluestacksInstance(address)
	return err == nil
}

func parseDevice(values map[string]any, allowEmptyAddress bool) (deviceConfig, error) {
	d := deviceConfig{
		client:      "Official",
		touch:       "maatouch",
		address:     "127.0.0.1:5555",
		adb:         model.DefaultADB,
		capture:     "MacSCK",
		waitSeconds: 10,
	}
	for key, field := range map[string]*string{
		"client":   &d.client,
		"touch":    &d.touch,
		"address":  &d.address,
		"adb":      &d.adb,
		"capture":  &d.capture,
		"launch":   &d.launch,
		"avd_name": &d.avdName,
	} {
		if v, present := values[key]; present {
			s, ok := v.(string)
			if !ok || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
				return d, fmt.Errorf("设备选项 %s 无效", key)
			}
			*field = s
		}
	}
	for key, field := range map[string]*bool{
		"lite":                  &d.lite,
		"launch_hidden":         &d.launchHidden,
		"bluestacks_fullscreen": &d.bluestacksFullscreen,
	} {
		if v, present := values[key]; present {
			b, ok := v.(bool)
			if !ok {
				return d, fmt.Errorf("设备选项 %s 无效", key)
			}
			*field = b
		}
	}
	if v, present := values["wait_seconds"]; present {
		n, ok := parseIntRange(v, 0, 600)
		if !ok {
			return d, errors.New("等待时间应为 0 至 600 秒")
		}
		d.waitSeconds = n
	}
	if !slices.Contains([]string{"Official", "Bilibili", "txwy", "YoStarEN", "YoStarJP", "YoStarKR"}, d.client) {
		return d, errors.New("未知区服")
	}
	if !slices.Contains([]string{"MacPlayTools", "maatouch", "minitouch", "adb", "MaaFwAdb"}, d.touch) {
		return d, errors.New("未知触控方式")
	}
	if !slices.Contains([]string{"MacSCK", "MacBGR", "CompatMac"}, d.capture) {
		return d, errors.New("未知截图方式")
	}
	if d.address == "" {
		if !allowEmptyAddress {
			return d, errors.New("请输入有效设备序列号或 IP:端口")
		}
	} else if !validAddress(d.address) {
		return d, errors.New("请输入有效设备序列号或 IP:端口")
	}
	if err := model.ValidateAVD(d.avdName, d.address, d.launch, d.touch); err != nil {
		return d, err
	}
	if d.launch != "" {
		if err := validateLaunchPath(d.launch); err != nil {
			return d, err
		}
	}
	if !d.play() {
		if err := validateADBPath(d.adb); err != nil {
			return d, err
		}
	}
	return d, nil
}

func validAddress(addr string) bool {
	if addr == "" || addr[0] == '-' {
		return false
	}
	return strings.IndexFunc(addr, func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.ContainsRune("_:.-[]", c))
	}) < 0
}

func validateADBPath(adb string) error {
	if !filepath.IsAbs(adb) || strings.HasPrefix(adb, "-") || strings.ContainsRune(adb, 0) ||
		strings.ContainsAny(adb, "\"'`$\n\r;&|<>") {
		return errors.New("请填写有效的 ADB 绝对路径")
	}
	return nil
}

func validateLaunchPath(launch string) error {
	if !filepath.IsAbs(launch) || strings.HasPrefix(launch, "-") || !strings.HasSuffix(launch, ".app") ||
		strings.ContainsAny(launch, "\x00\n\r") {
		return errors.New("启动路径应指向 .app")
	}
	return nil
}

func parseIntRange(v any, min, max int64) (int, bool) {
	var n int64
	switch value := v.(type) {
	case json.Number:
		i, err := value.Int64()
		if err != nil || value == "-0" || strconv.FormatInt(i, 10) != string(value) {
			return 0, false
		}
		n = i
	case int:
		n = int64(value)
	case int32:
		n = int64(value)
	case int64:
		n = value
	case uint32:
		n = int64(value)
	case uint64:
		if value > math.MaxInt64 {
			return 0, false
		}
		n = int64(value)
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value {
			return 0, false
		}
		if value < float64(min) || value > float64(max) {
			return 0, false
		}
		n = int64(value)
	default:
		return 0, false
	}
	if n < min || n > max {
		return 0, false
	}
	return int(n), true
}

// Detect inspects ADB devices for device map d and returns a human-readable
// status and online device list. If the target cannot be reached or an attached
// device is offline/unauthorized, it returns both the readable message and a
// non-nil error.
func Detect(ctx context.Context, d map[string]any) (string, error) {
	return defaultEnv().detect(ctx, d)
}

// Inspect runs ADB detection and returns the structured Report.
func Inspect(ctx context.Context, d map[string]any) (Report, error) {
	return defaultEnv().inspect(ctx, d)
}

// Prepare readies the target device before MaaCore is loaded and connected.
// Supported modes are Connect, Run, Queue, Scheduled, and LaunchGame.
func Prepare(ctx context.Context, layers []string, p *model.Profile, mode string, log func(string)) error {
	return defaultEnv().prepare(ctx, layers, p, mode, log)
}

// BlueStacksAddresses returns discovered local BlueStacks Desktop ADB endpoints.
func BlueStacksAddresses() []string {
	return defaultEnv().bluestacksAddresses()
}

func (e *env) detect(ctx context.Context, d map[string]any) (string, error) {
	report, err := e.inspect(ctx, d)
	if err != nil {
		return "", err
	}
	if report.Bad {
		return report.Text, errors.New(report.Text)
	}
	return report.Text, nil
}

func (e *env) inspect(ctx context.Context, raw map[string]any) (Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	d, err := parseDevice(raw, true)
	if err != nil {
		return Report{}, err
	}
	if d.play() {
		return Report{Text: "当前为 PlayCover 模式，无需检测 ADB 设备。"}, nil
	}
	if err := e.checkADBFile(d.adb); err != nil {
		return Report{}, err
	}
	report, err := e.detectADB(ctx, d.adb, d.address)
	if _, avd := model.AVDPort(d.address); err == nil && avd && slices.Contains(report.Online, d.address) {
		// ADB discovery stays useful even if this emulator has no console.
		if name, _ := e.avdName(ctx, d.adb, d.address); name != "" {
			report.Text += " AVD 名称为 " + name + "。"
			if d.avdName != "" && name != d.avdName {
				report.Bad = true
				report.Text += " 与配置的 " + d.avdName + " 不符，请核对序列号。"
			}
		}
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
	}
	return report, err
}

func (e *env) prepare(ctx context.Context, layers []string, p *model.Profile, mode string, log func(string)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p == nil {
		return errors.New("缺少配置")
	}
	if log == nil {
		log = func(string) {}
	}
	switch mode {
	case "Connect", "Run", "Queue", "Scheduled", "LaunchGame":
	default:
		return fmt.Errorf("未知设备准备模式: %s", mode)
	}
	d, err := parseDevice(p.Device, false)
	if err != nil {
		return err
	}

	if mode == "Connect" {
		// Connection tests must never launch the emulator or game.
		return e.preConnectADB(ctx, d)
	}
	explicit := mode == "LaunchGame"
	if !explicit && onlyVideoRecognition(p.Tasks) {
		return nil
	}

	if d.bluestacks() || d.avdName != "" {
		if err := e.checkADBFile(d.adb); err != nil {
			return err
		}
		idx := firstEnabledStartupIndex(p.Tasks)
		startGame := explicit || idx >= 0
		if d.avdName != "" {
			err = e.prepareAVD(ctx, layers, &d, startGame, log)
		} else {
			err = e.prepareBlueStacks(ctx, layers, p, &d, startGame, log)
		}
		if err != nil {
			return err
		}
		if !explicit && idx >= 0 {
			disableTaskStartGame(&p.Tasks[idx])
		}
		return ctx.Err()
	}
	if explicit {
		return errors.New("请在「AVD 管理」中绑定虚拟机，或开启蓝叠 Desktop 自动启动")
	}

	if err := e.launchApp(ctx, p, d, log); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return e.preConnectADB(ctx, d)
}

func onlyVideoRecognition(tasks []model.Task) bool {
	enabled := 0
	for _, t := range tasks {
		if !t.Enabled {
			continue
		}
		enabled++
		if t.Kind != "VideoRecognition" {
			return false
		}
	}
	return enabled > 0
}

func firstEnabledStartupIndex(tasks []model.Task) int {
	for i, t := range tasks {
		if !t.Enabled {
			continue
		}
		if t.Kind == "StartUp" && taskStartsGame(t) {
			return i
		}
		return -1
	}
	return -1
}

func anyEnabledStartupLaunches(tasks []model.Task) bool {
	for _, t := range tasks {
		if t.Enabled && t.Kind == "StartUp" && taskStartsGame(t) {
			return true
		}
	}
	return false
}

func taskStartsGame(t model.Task) bool {
	b, _ := t.Params["start_game_enabled"].(bool)
	return b
}

func disableTaskStartGame(t *model.Task) {
	next := make(map[string]any, len(t.Params))
	for k, v := range t.Params {
		next[k] = v
	}
	next["start_game_enabled"] = false
	t.Params = next
}
