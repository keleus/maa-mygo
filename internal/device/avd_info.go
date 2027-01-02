package device

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/model"
)

// DisplayName is for presentation only. The registration ID is still used
// for the console, profile bindings, command line and saved shortcuts.
type AVDInfo struct {
	DisplayName, Android, ABI, Edition, Mode string
	Density                                  int
	API, Cores, RAMMiB, Width, Height        int
	CanRename                                bool
}

const avdDisplayKey = "avd.ini.displayname"
const avdConfigLimit = 256 << 10

func avdProperties(data []byte) map[string]string {
	props := make(map[string]string)
	for line := range strings.SplitSeq(string(data), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			props[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return props
}

func avdConfig(id string) (path string, index map[string]string, data []byte) {
	if !model.ValidAVDName(id) {
		return "", nil, nil
	}
	_, root := avdPaths(defaultUserHome(), "")
	registration, err := readBoundedFile(filepath.Join(root, id+".ini"), 64<<10)
	if err != nil {
		return "", nil, nil
	}
	index = avdProperties(registration)
	dir := index["path"]
	if dir == "" {
		dir = filepath.Join(root, id+".avd")
	}
	if !filepath.IsAbs(dir) || filepath.Ext(dir) != ".avd" {
		return "", index, nil
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return "", index, nil
	}
	path = filepath.Join(dir, "config.ini")
	data, _ = readBoundedFile(path, avdConfigLimit)
	return path, index, data
}

var androidAPI = regexp.MustCompile(`(?:^|/)android-([0-9]{1,3})(?:[-./]|$)`)

var androidVersions = map[int]string{
	16: "4.1", 17: "4.2", 18: "4.3", 19: "4.4", 20: "4.4W", 21: "5.0", 22: "5.1",
	23: "6.0", 24: "7.0", 25: "7.1", 26: "8.0", 27: "8.1", 28: "9", 29: "10",
	30: "11", 31: "12", 32: "12L", 33: "13", 34: "14", 35: "15", 36: "16", 37: "17",
}

func positiveAVDInt(value string) int {
	v, _ := strconv.Atoi(value)
	if v < 1 || v > 1<<20 {
		return 0
	}
	return v
}

// LocalAVDInfo reads registration and hardware settings without starting ADB.
// Incomplete registrations still appear in the manager with partial details.
func LocalAVDInfo(id string) AVDInfo {
	_, index, data := avdConfig(id)
	props := avdProperties(data)
	info := AVDInfo{DisplayName: id}
	for _, key := range []string{avdDisplayKey, "avd.name"} {
		if v := props[key]; v != "" && utf8.ValidString(v) && strings.IndexFunc(v, unicode.IsControl) < 0 {
			info.DisplayName = v
			break
		}
	}
	for _, target := range []string{props["image.sysdir.1"], index["target"]} {
		if m := androidAPI.FindStringSubmatch(target); m != nil {
			info.API = positiveAVDInt(m[1])
			info.Android = androidVersions[info.API]
			break
		}
	}
	switch props["tag.id"] {
	case "google_apis_playstore":
		info.Edition = "Google Play"
	case "google_apis":
		info.Edition = "Google APIs"
	case "default":
		info.Edition = "AOSP"
	}
	info.ABI = props["abi.type"]
	if info.ABI == "" {
		info.ABI = props["hw.cpu.arch"]
	}
	info.Cores = positiveAVDInt(props["hw.cpu.ncore"])
	info.RAMMiB = positiveAVDInt(strings.TrimSuffix(props["hw.ramSize"], "M"))
	info.Width = positiveAVDInt(props["hw.lcd.width"])
	info.Height = positiveAVDInt(props["hw.lcd.height"])
	info.Density = positiveAVDInt(props["hw.lcd.density"])
	for mode, p := range avdPanels {
		if p.width == info.Width && p.height == info.Height && p.density == info.Density && (props["hw.initialOrientation"] == "" || props["hw.initialOrientation"] == p.orientation) {
			info.Mode = mode
		}
	}
	info.CanRename = validAVDConfig(id, props)
	return info
}

func validAVDConfig(id string, props map[string]string) bool {
	for _, key := range []string{"avd.id", "AvdId"} {
		if v := props[key]; v != "" && v != id {
			return false
		}
	}
	return props["image.sysdir.1"] != "" || props["avd.id"] == id || props["AvdId"] == id
}

func ValidateAVDDisplayName(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("请输入显示名称")
	}
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > 64 {
		return errors.New("显示名称最多 64 个字符")
	}
	if strings.ContainsAny(value, "/\\=:") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return errors.New("显示名称不能包含斜杠、反斜杠、等号、冒号或控制字符")
	}
	return nil
}

// Change just the SDK display-name property. Never move the data directory,
// rewrite the registration file or touch the emulator's stable identity.
func RenameAVD(id, display string) error {
	if !model.ValidAVDName(id) {
		return errors.New("AVD 标识无效")
	}
	if err := ValidateAVDDisplayName(display); err != nil {
		return err
	}
	display = strings.TrimSpace(display)
	names, err := LocalAVDs()
	if err != nil {
		return err
	}
	for _, other := range names {
		if other != id && (strings.EqualFold(other, display) || strings.EqualFold(LocalAVDInfo(other).DisplayName, display)) {
			return fmt.Errorf("名称「%s」已被其他 AVD 使用", display)
		}
	}
	return updateAVDConfig(id, map[string]string{avdDisplayKey: display}, nil)
}

func updateAVDConfig(id string, changes map[string]string, beforeCommit func(string) error) error {
	path, _, original := avdConfig(id)
	if !validAVDConfig(id, avdProperties(original)) {
		return errors.New("无法确认 AVD 配置，请刷新列表后重试")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return errors.New("无法读取 AVD 配置")
	}
	eol := "\n"
	if bytes.Contains(original, []byte("\r\n")) {
		eol = "\r\n"
	}
	var out strings.Builder
	for line := range strings.SplitAfterSeq(string(original), "\n") {
		key, _, ok := strings.Cut(line, "=")
		if _, replace := changes[strings.TrimSpace(key)]; !ok || !replace {
			out.WriteString(line)
		}
	}
	if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
		out.WriteString(eol)
	}
	for _, key := range slices.Sorted(maps.Keys(changes)) {
		out.WriteString(key + "=" + changes[key] + eol)
	}
	if out.Len() > avdConfigLimit {
		return errors.New("AVD 配置过大")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".maamygo-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(st.Mode().Perm()); err == nil {
		_, err = file.WriteString(out.String())
	}
	if closeErr := file.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	current, _, latest := avdConfig(id)
	if current != path || !bytes.Equal(latest, original) {
		return errors.New("AVD 配置已变化，请刷新列表后重试")
	}
	if beforeCommit != nil {
		if err := beforeCommit(path); err != nil {
			return err
		}
	}
	return os.Rename(file.Name(), path)
}

// RunningAVDInfo is a fallback for an externally launched emulator for which
// this process cannot find a local image. It never starts an emulator.
func RunningAVDInfo(ctx context.Context, t AVDTarget) AVDInfo {
	return defaultEnv().runningAVDInfo(ctx, t)
}

func (e *env) runningAVDInfo(ctx context.Context, t AVDTarget) AVDInfo {
	d, err := t.config()
	if err != nil || e.testMode() || e.checkADBFile(d.adb) != nil || e.checkAVD(ctx, d) != nil {
		return AVDInfo{}
	}
	p := androidPlayer{env: e, device: &d, parent: ctx}
	property := func(key string) string {
		r, err := p.shell(ctx, "getprop", key)
		value := strings.TrimSpace(r.Text)
		if err != nil || !r.Success || len(value) > 32 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return ""
		}
		return value
	}
	return AVDInfo{Android: property("ro.build.version.release"), API: positiveAVDInt(property("ro.build.version.sdk")), ABI: property("ro.product.cpu.abi")}
}
