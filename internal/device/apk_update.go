package device

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/avast/apkverifier"
	"github.com/keleus/maa-mygo/internal/model"
)

type installedGame struct {
	base string
	code uint64
}

// pm's filter is a substring, and both the directory and APK delimiter
// can contain '='. Match the whole package at the end of the first field.
func installedVersion(text, pkg string) (installedGame, error) {
	for line := range strings.SplitSeq(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || !strings.HasPrefix(fields[0], "package:/data/app/") || !strings.HasSuffix(fields[0], "/base.apk="+pkg) {
			continue
		}
		base := strings.TrimSuffix(strings.TrimPrefix(fields[0], "package:"), "="+pkg)
		code, err := strconv.ParseUint(strings.TrimPrefix(fields[1], "versionCode:"), 10, 64)
		if err == nil && code > 0 && strings.HasPrefix(fields[1], "versionCode:") {
			return installedGame{base, code}, nil
		}
	}
	return installedGame{}, errors.New("未找到当前区服已安装的游戏，请核对区服或先安装游戏 APK")
}

func (p *androidPlayer) installedGame(ctx context.Context, pkg string) (installedGame, error) {
	r, err := p.shell(ctx, "pm", "list", "packages", "-f", "--show-versioncode", pkg)
	if err != nil {
		return installedGame{}, err
	}
	if !r.Success {
		return installedGame{}, errors.New("读取已安装游戏版本失败")
	}
	return installedVersion(r.Text, pkg)
}

func appLinkSigner(text, pkg string) string {
	if !strings.HasPrefix(strings.TrimSpace(text), pkg+":\n") {
		return ""
	}
	for line := range strings.SplitSeq(text, "\n") {
		s, ok := strings.CutPrefix(strings.TrimSpace(line), "Signatures: [")
		if !ok || !strings.HasSuffix(s, "]") {
			continue
		}
		digest := strings.ReplaceAll(strings.TrimSuffix(s, "]"), ":", "")
		if b, err := hex.DecodeString(digest); err == nil && len(b) == 32 {
			return strings.ToUpper(digest)
		}
	}
	return ""
}

func (p *androidPlayer) installedSigner(ctx context.Context, pkg string, app installedGame, dir string) (string, error) {
	r, err := p.shell(ctx, "pm", "get-app-links", pkg)
	if err != nil {
		return "", err
	}
	if digest := appLinkSigner(r.Text, pkg); r.Success && digest != "" {
		return digest, nil
	}
	// Apps without domain associations have no get-app-links entry.
	p.log("正在从 AVD 读取已安装游戏的签名")
	dest := filepath.Join(dir, "installed.apk")
	d := p.device
	r, err = p.env.run(ctx, 5*time.Minute, d.adb, "-s", d.address, "pull", app.base, dest)
	if err != nil {
		return "", err
	}
	if r.Success {
		certs, err := apkverifier.ExtractCerts(dest, nil)
		if err == nil {
			return signerDigest(certs)
		}
	}
	return "", errors.New("无法核对已安装游戏的签名，已停止更新")
}

type APKUpdate struct {
	device       deviceConfig
	previous     installedGame
	next         apkManifest
	path, digest string
	previousName string
}

func (u APKUpdate) Summary() string {
	old := apkManifest{code: u.previous.code, name: u.previousName}
	return fmt.Sprintf("%s · %s\n%s → %s\n签名一致。更新会保留应用数据，游戏可能会关闭，请先结束作战。", u.device.avdName, u.next.pkg, old.version(), u.next.version())
}

func CheckAPKUpdate(ctx context.Context, profile model.Profile, path string, log func(string)) (*APKUpdate, error) {
	e := defaultEnv()
	if e.testMode() {
		return nil, errors.New("测试模式禁止连接 AVD 更新 APK")
	}
	dir, err := os.MkdirTemp("", "mygo-apk-")
	if err != nil {
		return nil, errors.New("无法创建 APK 检查目录")
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "update.apk")
	log("正在检查所选 APK")
	digest, err := snapshotAPK(ctx, path, file)
	if err != nil {
		return nil, err
	}
	next, err := readAPKManifest(file)
	if err != nil {
		return nil, err
	}
	d, err := parseDevice(profile.Device, false)
	if err != nil {
		return nil, err
	}
	if next.pkg != androidGames[d.client] {
		return nil, errors.New("APK 包名与当前区服不一致，请检查安装包")
	}
	d, err = e.prepareInstallDevice(ctx, profile, log)
	if err != nil {
		return nil, err
	}
	player := &androidPlayer{env: e, device: &d, parent: ctx, log: log}
	old, err := player.installedGame(ctx, next.pkg)
	if err != nil {
		return nil, err
	}
	if next.code <= old.code {
		return nil, fmt.Errorf("所选版本号 %d 未高于已安装版本号 %d，未更新", next.code, old.code)
	}
	r, err := player.shell(ctx, "getprop", "ro.build.version.sdk")
	if err != nil {
		return nil, err
	}
	api, err := strconv.ParseInt(strings.TrimSpace(r.Text), 10, 32)
	if err != nil || !r.Success || api < 28 {
		return nil, errors.New("无法确认 AVD 的 Android 版本，更新需要 Android 9 或更高版本")
	}
	log("正在核对 APK 签名")
	signer, err := verifyAPK(ctx, file, int32(api))
	if err != nil {
		return nil, err
	}
	current, err := player.installedSigner(ctx, next.pkg, old, dir)
	if err != nil {
		return nil, err
	}
	if signer != current {
		return nil, errors.New("APK 签名与已安装游戏不一致，未更新")
	}
	// versionName is optional display text. Only the numeric code decides eligibility.
	var previousName string
	if info, err := player.shell(ctx, "dumpsys", "package", next.pkg); err == nil && info.Success {
		for line := range strings.SplitSeq(info.Text, "\n") {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "versionName="); ok {
				previousName = name
				break
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &APKUpdate{device: d, previous: old, previousName: previousName, next: next, path: path, digest: digest}, nil
}

func (u *APKUpdate) Apply(ctx context.Context, log func(string)) error {
	return u.apply(ctx, defaultEnv(), log)
}

func (u *APKUpdate) apply(ctx context.Context, e *env, log func(string)) error {
	if e.testMode() {
		return errors.New("测试模式禁止更新 APK")
	}
	d := u.device
	if err := e.checkADBFile(d.adb); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "mygo-apk-")
	if err != nil {
		return errors.New("无法创建 APK 暂存目录")
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "update.apk")
	log("正在复核待安装的 APK")
	digest, err := snapshotAPK(ctx, u.path, file)
	if err != nil {
		return err
	}
	if digest != u.digest {
		return errors.New("所选 APK 已变化，请重新检查")
	}
	if err := e.checkAVD(ctx, d); err != nil {
		return err
	}
	player := &androidPlayer{env: e, device: &d, parent: ctx, log: log}
	old, err := player.installedGame(ctx, u.next.pkg)
	if err != nil {
		return err
	}
	// PackageManager changes the code path on replacement, even for a reinstall.
	if old != u.previous {
		return errors.New("已安装的游戏发生变化，请重新检查")
	}
	log("正在更新游戏 · " + d.avdName)
	r, err := e.run(ctx, 10*time.Minute, d.adb, "-s", d.address, "install", "--no-incremental", "-r", "--pkg", u.next.pkg, file)
	if err != nil {
		return err
	}
	if err := installResult(r); err != nil {
		return err
	}
	now, err := player.installedGame(ctx, u.next.pkg)
	if err != nil || now.code != u.next.code {
		return errors.New("安装结束，但未能确认新版本，请检查 AVD")
	}
	log("已更新游戏 · " + u.next.version())
	return nil
}

func OpenGameUpdateSettings(ctx context.Context, profile model.Profile, log func(string)) error {
	e := defaultEnv()
	if e.testMode() {
		return errors.New("测试模式禁止打开 Android 设置")
	}
	d, err := e.prepareInstallDevice(ctx, profile, log)
	if err != nil {
		return err
	}
	pkg := androidGames[d.client]
	if pkg == "" {
		return errors.New("无法确认当前区服的游戏包名")
	}
	player := &androidPlayer{env: e, device: &d, parent: ctx, log: log}
	if _, err := player.installedGame(ctx, pkg); err != nil {
		return err
	}
	r, err := player.shell(ctx, "am", "start", "-a", "android.settings.MANAGE_UNKNOWN_APP_SOURCES", "-d", "package:"+pkg)
	if err != nil {
		return err
	}
	if !r.Success || strings.Contains(r.Text, "Error") || strings.Contains(r.Text, "Exception") {
		return errors.New("无法打开 Android 安装权限设置，请在模拟器内手动设置")
	}
	log("请在 AVD 中自行确认权限，返回游戏后继续更新")
	return nil
}
