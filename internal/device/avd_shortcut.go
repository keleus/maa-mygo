package device

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"

	"github.com/keleus/maa-mygo/assets"
)

type AVDShortcut struct {
	Target         AVDTarget
	Package, Title string
}

// CreateAVDLauncher saves a shortcut to the whole instance. An empty package
// leaves any foreground Android activity alone when reopening a live device.
func CreateAVDLauncher(target AVDTarget, dest string, icon []byte) error {
	if _, err := target.config(); err != nil {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if len(icon) == 0 {
		icon = assets.AppIcon
	}
	title := strings.TrimSuffix(filepath.Base(dest), filepath.Ext(dest))
	return (AVDShortcut{Target: target, Title: title}).writeBundle(dest, bin, icon)
}

func CreateAVDShortcut(ctx context.Context, target AVDTarget, pkg, dest string, log func(string)) error {
	e := defaultEnv()
	if e.testMode() {
		return errors.New("测试模式禁止连接 AVD 创建快捷方式")
	}
	d, err := target.config()
	if err != nil {
		return err
	}
	if err := e.checkADBFile(d.adb); err != nil {
		return err
	}
	if err := e.checkLauncher(ctx, d, pkg); err != nil {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	log("正在提取应用图标 · " + pkg)
	icon, err := e.appIcon(ctx, d, pkg)
	if err != nil {
		log("无法提取应用图标，将使用 MaaMyGO 图标")
		icon = assets.AppIcon
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	title := strings.TrimSuffix(filepath.Base(dest), filepath.Ext(dest))
	spec := AVDShortcut{target, pkg, title}
	if err := spec.writeBundle(dest, bin, icon); err != nil {
		return err
	}
	log("已创建快捷方式 · " + dest)
	return nil
}

func shortcutIcon(raw []byte) ([]byte, error) {
	img, err := decodeBoundedImage(raw)
	if err != nil {
		return nil, err
	}
	dst := image.NewNRGBA(image.Rect(0, 0, 256, 256))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	// ic08 is a 256 × 256 PNG layer in an ICNS container.
	header := []byte("icns....ic08....")
	binary.BigEndian.PutUint32(header[4:8], uint32(buf.Len()+16))
	binary.BigEndian.PutUint32(header[12:16], uint32(buf.Len()+8))
	return append(header, buf.Bytes()...), nil
}

func (s AVDShortcut) writeBundle(dest, bin string, raw []byte) error {
	if !filepath.IsAbs(dest) || !strings.EqualFold(filepath.Ext(dest), ".app") || strings.TrimSpace(s.Title) == "" || !filepath.IsAbs(bin) {
		return errors.New("请选择有效的 .app 保存位置")
	}
	spec, err := json.Marshal(s)
	if err != nil {
		return err
	}
	icon, err := shortcutIcon(raw)
	if err != nil {
		return err
	}
	var title bytes.Buffer
	if err := xml.EscapeText(&title, []byte(s.Title)); err != nil {
		return err
	}
	id := sha256.Sum256([]byte(s.Target.Name + "/" + s.Package))
	info := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.maamygo.avd.%x</string>
<key>CFBundleName</key><string>%s</string>
<key>CFBundleVersion</key><string>1</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleExecutable</key><string>Launcher</string>
<key>CFBundleIconFile</key><string>App.icns</string>
</dict></plist>
`, id[:12], title.String())
	// Keep guest data entirely out of the launcher. Finder does not inherit
	// Android Studio's environment or the terminal's SDK overrides.
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
	launcher := "#!/bin/sh\n"
	for _, key := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT", "ANDROID_AVD_HOME", "ANDROID_USER_HOME"} {
		if v := os.Getenv(key); v != "" {
			launcher += "export " + key + "=" + quote(v) + "\n"
		}
	}
	launcher += "exec " + quote(bin) + ` --avd-app "$(dirname "$0")/../Resources"
`
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".maamygo-shortcut-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	contents := filepath.Join(stage, "Contents")
	for _, dir := range []string{"MacOS", "Resources"} {
		if err := os.MkdirAll(filepath.Join(contents, dir), 0700); err != nil {
			return err
		}
	}
	for path, data := range map[string][]byte{
		"Info.plist": []byte(info), "Resources/target.json": spec, "Resources/App.icns": icon,
	} {
		if err := os.WriteFile(filepath.Join(contents, path), data, 0600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(contents, "MacOS", "Launcher"), []byte(launcher), 0700); err != nil {
		return err
	}
	if err := publishNewDirectory(stage, dest); err != nil {
		return fmt.Errorf("快捷方式未保存，请使用未占用的文件名 · %w", err)
	}
	return nil
}

// RunAVDShortcut runs before the desktop instance lock, without loading or
// modifying the user's task configuration.
func RunAVDShortcut(ctx context.Context, resources string) (AVDShortcut, []byte, error) {
	var s AVDShortcut
	e := defaultEnv()
	if e.testMode() {
		return s, nil, errors.New("测试模式禁止运行 AVD 快捷方式")
	}
	return e.runAVDShortcut(ctx, resources)
}

func (e *env) runAVDShortcut(ctx context.Context, resources string) (AVDShortcut, []byte, error) {
	var s AVDShortcut
	data, err := readBoundedFile(filepath.Join(resources, "target.json"), 16384)
	if err != nil {
		return s, nil, err
	}
	if err := json.Unmarshal(data, &s); err != nil || s.Package != "" && !packageName.MatchString(s.Package) {
		return s, nil, errors.New("快捷方式配置无效")
	}
	d, err := s.Target.config()
	if err != nil {
		return s, nil, err
	}
	if err := e.checkADBFile(d.adb); err != nil {
		return s, nil, err
	}
	if s.Package == "" {
		d.viewerWindow = true
		d.launchHidden = false
	}
	d.address, err = e.chooseSerial(ctx, d.adb, d.avdName, nil, d.address)
	if err != nil {
		return s, nil, err
	}
	if err := e.prepareAVD(ctx, nil, &d, false, func(string) {}); err != nil {
		return s, nil, err
	}
	if s.Package != "" {
		if err := e.launchAVDApp(ctx, d, s.Package); err != nil {
			return s, nil, err
		}
	}
	s.Target.Address = d.address
	icon, _ := readBoundedFile(filepath.Join(resources, "App.icns"), maxIconFileBytes)
	if len(icon) > 16 && string(icon[8:12]) == "ic08" {
		return s, icon[16:], nil
	}
	return s, nil, nil
}
