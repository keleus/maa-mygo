package device

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/avast/apkparser"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/keleus/maa-mygo/internal/model"
)

const (
	maxIconFileBytes  = 16 << 20
	maxIconEntryBytes = 16 << 20
	maxIconArscBytes  = 64 << 20
	maxIconDim        = 4096
	iconTargetSize    = 256
)

func validProfileIconID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '-' || b == '_') {
			return false
		}
	}
	return true
}

// ProfileIconPath returns the private cached PNG icon path for an AVD profile.
func ProfileIconPath(home, profileID string) (string, error) {
	if !filepath.IsAbs(home) || !validProfileIconID(profileID) {
		return "", errors.New("无效的配置图标路径")
	}
	return filepath.Join(home, "avd-icons", profileID+".png"), nil
}

// HasProfileIcon reports whether a valid cached icon exists for profileID.
func HasProfileIcon(home, profileID string) bool {
	path, err := ProfileIconPath(home, profileID)
	if err != nil {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= maxIconFileBytes
}

// ReadProfileIcon loads the cached PNG icon bytes for profileID.
func ReadProfileIcon(home, profileID string) ([]byte, error) {
	path, err := ProfileIconPath(home, profileID)
	if err != nil {
		return nil, err
	}
	return readBoundedFile(path, maxIconFileBytes)
}

// ClearProfileIcon deletes any cached custom icon for profileID.
func ClearProfileIcon(home, profileID string) error {
	path, err := ProfileIconPath(home, profileID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func writeProfileIcon(home, profileID string, pngData []byte) error {
	path, err := ProfileIconPath(home, profileID)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.New("图标缓存目录无效")
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return errors.New("图标缓存文件无效")
	}
	f, err := os.CreateTemp(dir, ".icon-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(pngData); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SaveProfileIconFromFile decodes a user-selected PNG/JPEG/WebP/ICNS file and
// stores a normalized PNG icon for the profile.
func SaveProfileIconFromFile(home, profileID, srcPath string) error {
	if !filepath.IsAbs(srcPath) {
		return errors.New("请选择本地图标文件")
	}
	raw, err := readBoundedFile(srcPath, maxIconFileBytes)
	if err != nil {
		return fmt.Errorf("无法读取图标文件: %w", err)
	}
	var img image.Image
	if strings.EqualFold(filepath.Ext(srcPath), ".icns") || bytes.HasPrefix(raw, []byte("icns")) {
		img, err = decodeICNS(raw)
	} else {
		img, err = decodeBoundedImage(raw)
	}
	if err != nil {
		return fmt.Errorf("无法解析图标文件，请选择 PNG、JPG、WebP 或 ICNS: %w", err)
	}
	pngData, err := normalizeIconPNG(img)
	if err != nil {
		return err
	}
	return writeProfileIcon(home, profileID, pngData)
}

// CacheProfileIconFromAPK extracts the launcher icon from apkPath and caches it
// for profileID.
func CacheProfileIconFromAPK(home, profileID, apkPath string) error {
	pngData, err := ExtractAPKIcon(apkPath)
	if err != nil {
		return err
	}
	return writeProfileIcon(home, profileID, pngData)
}

// ExtractInstalledAVDIcon pulls the installed game's base.apk from the bound
// AVD into a private temporary directory, extracts its launcher icon, and
// caches the resulting PNG under home/avd-icons.
func ExtractInstalledAVDIcon(ctx context.Context, home string, p model.Profile, log func(string)) error {
	e := defaultEnv()
	if e.testMode() {
		return errors.New("测试模式禁止连接 AVD 提取图标")
	}
	if log == nil {
		log = func(string) {}
	}
	d, err := e.prepareInstallDevice(ctx, p, log)
	if err != nil {
		return err
	}
	pkg := androidGames[d.client]
	if pkg == "" {
		return errors.New("无法确认当前区服的游戏包名")
	}
	player := &androidPlayer{env: e, device: &d, parent: ctx, log: log}
	app, err := player.installedGame(ctx, pkg)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "mygo-icon-")
	if err != nil {
		return errors.New("无法创建图标提取临时目录")
	}
	defer os.RemoveAll(dir)
	dest := filepath.Join(dir, "base.apk")
	log("正在从 AVD 提取游戏图标…")
	r, err := e.run(ctx, 5*time.Minute, d.adb, "-s", d.address, "pull", app.base, dest)
	if err != nil || !r.Success {
		return errors.New("无法从 AVD 读取游戏安装包")
	}
	if err := CacheProfileIconFromAPK(home, p.ID, dest); err != nil {
		return err
	}
	log("已从已安装游戏提取图标 · " + d.avdName)
	return nil
}

// ExtractAPKIcon extracts the Android launcher icon from a single-file APK and
// returns normalized PNG bytes.
func ExtractAPKIcon(apkPath string) ([]byte, error) {
	if err := validateAPK(apkPath); err != nil {
		return nil, err
	}
	z, err := zip.OpenReader(apkPath)
	if err != nil {
		return nil, errors.New("无法打开游戏 APK")
	}
	defer z.Close()

	entries := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		entries[f.Name] = f
	}

	var table *apkparser.ResourceTable
	if arsc, ok := entries["resources.arsc"]; ok && arsc.UncompressedSize64 > 0 && arsc.UncompressedSize64 <= maxIconArscBytes {
		if rc, err := arsc.Open(); err == nil {
			table, _ = apkparser.ParseResourceTable(io.LimitReader(rc, maxIconArscBytes))
			rc.Close()
		}
	}

	var candidates []string
	if mf, ok := entries["AndroidManifest.xml"]; ok && mf.UncompressedSize64 > 0 && mf.UncompressedSize64 <= 8<<20 {
		if rc, err := mf.Open(); err == nil {
			var enc manifestIconEncoder
			_ = apkparser.ParseXml(io.LimitReader(rc, 8<<20), &enc, nil)
			rc.Close()
			candidates = enc.candidates()
		}
	}

	for _, ref := range candidates {
		if img, err := resolveIconRef(ref, entries, table, 0); err == nil && img != nil {
			return normalizeIconPNG(img)
		}
	}
	if img, err := fallbackIconFromZip(entries); err == nil && img != nil {
		return normalizeIconPNG(img)
	}
	return nil, errors.New("未能从 APK 中解析出游戏图标")
}

func resolveIconRef(ref string, entries map[string]*zip.File, table *apkparser.ResourceTable, depth int) (image.Image, error) {
	if depth > 4 || ref == "" {
		return nil, errors.New("图标资源引用无效")
	}
	if f, ok := entries[ref]; ok {
		return decodeZipIconEntry(f, entries, table, depth)
	}
	if id, ok := parseResID(ref); ok && table != nil {
		if entry, err := table.GetIconPng(id); err == nil && entry != nil {
			if val := entry.GetValue(); val != nil {
				if s, err := val.String(); err == nil {
					if f, ok := entries[s]; ok {
						if img, err := decodeZipIconEntry(f, entries, table, depth+1); err == nil {
							return img, nil
						}
					}
				}
			}
		}
		if entry, err := table.GetResourceEntry(id); err == nil && entry != nil {
			if val := entry.GetValue(); val != nil {
				if s, err := val.String(); err == nil && s != "" && s != ref {
					if img, err := resolveIconRef(s, entries, table, depth+1); err == nil {
						return img, nil
					}
				}
			}
		}
	}
	return nil, errors.New("未找到图标资源")
}

func decodeZipIconEntry(f *zip.File, entries map[string]*zip.File, table *apkparser.ResourceTable, depth int) (image.Image, error) {
	if f.UncompressedSize64 == 0 || f.UncompressedSize64 > maxIconEntryBytes {
		return nil, errors.New("图标资源大小无效")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(rc, maxIconEntryBytes+1))
	rc.Close()
	if err != nil || int64(len(data)) > maxIconEntryBytes {
		return nil, errors.New("读取图标资源失败")
	}
	if strings.HasSuffix(strings.ToLower(f.Name), ".xml") {
		return decodeAdaptiveIconXML(data, entries, table, depth+1)
	}
	return decodeBoundedImage(data)
}

func decodeAdaptiveIconXML(data []byte, entries map[string]*zip.File, table *apkparser.ResourceTable, depth int) (image.Image, error) {
	if depth > 4 {
		return nil, errors.New("Adaptive Icon 嵌套过深")
	}
	var enc adaptiveIconEncoder
	if err := apkparser.ParseXml(bytes.NewReader(data), &enc, nil); err != nil {
		return nil, err
	}
	if enc.foreground == "" && enc.background == "" {
		return nil, errors.New("非 Adaptive Icon")
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, iconTargetSize, iconTargetSize))
	hasLayer := false
	if enc.background != "" {
		if bgColor, ok := parseHexColor(enc.background); ok {
			draw.Draw(canvas, canvas.Bounds(), image.NewUniform(bgColor), image.Point{}, draw.Src)
			hasLayer = true
		} else if bgImg, err := resolveIconRef(enc.background, entries, table, depth+1); err == nil && bgImg != nil {
			xdraw.CatmullRom.Scale(canvas, canvas.Bounds(), bgImg, bgImg.Bounds(), xdraw.Over, nil)
			hasLayer = true
		}
	}
	if enc.foreground != "" {
		if fgImg, err := resolveIconRef(enc.foreground, entries, table, depth+1); err == nil && fgImg != nil {
			xdraw.CatmullRom.Scale(canvas, canvas.Bounds(), fgImg, fgImg.Bounds(), xdraw.Over, nil)
			hasLayer = true
		}
	}
	if !hasLayer {
		return nil, errors.New("无法解析 Adaptive Icon 图层")
	}
	return canvas, nil
}

func fallbackIconFromZip(entries map[string]*zip.File) (image.Image, error) {
	var best *zip.File
	bestScore := -1
	for name, f := range entries {
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".png") && !strings.HasSuffix(lower, ".webp") {
			continue
		}
		if !strings.Contains(lower, "ic_launcher") && !strings.Contains(lower, "app_icon") {
			continue
		}
		if strings.Contains(lower, "monochrome") || strings.Contains(lower, "background") {
			continue
		}
		score := int(f.UncompressedSize64)
		if strings.Contains(lower, "xxxhdpi") {
			score += 500000
		} else if strings.Contains(lower, "xxhdpi") {
			score += 400000
		} else if strings.Contains(lower, "xhdpi") {
			score += 300000
		}
		if strings.Contains(lower, "foreground") {
			score -= 200000
		}
		if score > bestScore {
			bestScore = score
			best = f
		}
	}
	if best == nil {
		return nil, errors.New("未找到内置启动图标")
	}
	return decodeZipIconEntry(best, entries, nil, 0)
}

func parseResID(s string) (uint32, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@")
	s = strings.TrimPrefix(s, "0x")
	s = strings.TrimPrefix(s, "0X")
	if len(s) == 0 || len(s) > 8 {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil || v == 0 {
		return 0, false
	}
	return uint32(v), true
}

func parseHexColor(s string) (color.NRGBA, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	switch len(s) {
	case 6:
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return color.NRGBA{}, false
		}
		return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}, true
	case 8:
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return color.NRGBA{}, false
		}
		return color.NRGBA{A: uint8(v >> 24), R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v)}, true
	default:
		return color.NRGBA{}, false
	}
}

func decodeBoundedImage(data []byte) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxIconDim || cfg.Height > maxIconDim {
		return nil, errors.New("图标尺寸无效")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

func decodeICNS(data []byte) (image.Image, error) {
	if len(data) < 8 || string(data[:4]) != "icns" {
		return nil, errors.New("无效的 ICNS 文件")
	}
	var best image.Image
	bestArea := 0
	for off := 8; off+8 <= len(data); {
		size := int(binary.BigEndian.Uint32(data[off+4 : off+8]))
		if size < 8 || off+size > len(data) {
			break
		}
		payload := data[off+8 : off+size]
		if bytes.HasPrefix(payload, []byte("\x89PNG\r\n\x1a\n")) {
			if img, err := decodeBoundedImage(payload); err == nil {
				b := img.Bounds()
				if area := b.Dx() * b.Dy(); area > bestArea {
					bestArea = area
					best = img
				}
			}
		}
		off += size
	}
	if best == nil {
		return nil, errors.New("ICNS 中未找到 PNG 图标层")
	}
	return best, nil
}

func normalizeIconPNG(img image.Image) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("图标尺寸无效")
	}
	var out image.Image = img
	if w > 512 || h > 512 {
		scale := min(float64(iconTargetSize)/float64(w), float64(iconTargetSize)/float64(h))
		nw, nh := max(1, int(float64(w)*scale+0.5)), max(1, int(float64(h)*scale+0.5))
		dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
		out = dst
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// manifestIconEncoder walks AndroidManifest.xml to collect launcher activity
// icons first, then application icons.
type manifestIconEncoder struct {
	appIcon, appRound       string
	launcherIcon, lRound    string
	curIcon, curRound       string
	inActivity, inFilter    bool
	hasMain, hasLauncherCat bool
}

func (e *manifestIconEncoder) Flush() error { return nil }

func (e *manifestIconEncoder) EncodeToken(t xml.Token) error {
	switch tok := t.(type) {
	case xml.StartElement:
		switch tok.Name.Local {
		case "application":
			for _, a := range tok.Attr {
				switch a.Name.Local {
				case "icon":
					e.appIcon = a.Value
				case "roundIcon":
					e.appRound = a.Value
				}
			}
		case "activity", "activity-alias":
			e.inActivity = true
			e.curIcon, e.curRound = "", ""
			for _, a := range tok.Attr {
				switch a.Name.Local {
				case "icon":
					e.curIcon = a.Value
				case "roundIcon":
					e.curRound = a.Value
				}
			}
		case "intent-filter":
			if e.inActivity {
				e.inFilter = true
				e.hasMain, e.hasLauncherCat = false, false
			}
		case "action":
			if e.inFilter {
				for _, a := range tok.Attr {
					if a.Name.Local == "name" && a.Value == "android.intent.action.MAIN" {
						e.hasMain = true
					}
				}
			}
		case "category":
			if e.inFilter {
				for _, a := range tok.Attr {
					if a.Name.Local == "name" && a.Value == "android.intent.category.LAUNCHER" {
						e.hasLauncherCat = true
					}
				}
			}
		}
	case xml.EndElement:
		switch tok.Name.Local {
		case "intent-filter":
			if e.inFilter && e.hasMain && e.hasLauncherCat {
				if e.launcherIcon == "" && e.curIcon != "" {
					e.launcherIcon = e.curIcon
				}
				if e.lRound == "" && e.curRound != "" {
					e.lRound = e.curRound
				}
			}
			e.inFilter = false
		case "activity", "activity-alias":
			e.inActivity = false
		}
	}
	return nil
}

func (e *manifestIconEncoder) candidates() []string {
	var out []string
	for _, v := range []string{e.launcherIcon, e.lRound, e.appIcon, e.appRound} {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

type adaptiveIconEncoder struct {
	background, foreground string
}

func (e *adaptiveIconEncoder) Flush() error { return nil }

func (e *adaptiveIconEncoder) EncodeToken(t xml.Token) error {
	start, ok := t.(xml.StartElement)
	if !ok {
		return nil
	}
	switch start.Name.Local {
	case "background":
		for _, a := range start.Attr {
			if a.Name.Local == "drawable" {
				e.background = a.Value
			}
		}
	case "foreground":
		for _, a := range start.Attr {
			if a.Name.Local == "drawable" {
				e.foreground = a.Value
			}
		}
	}
	return nil
}
