package device

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const googlePlayImage = "system-images/android-35/google_apis_playstore/arm64-v8a"
const systemImage = "system-images/android-35/default/arm64-v8a"

// Stable darwin/arm64 packages from Google's repository2-3.xml and
// sys-img/android/sys-img2-3.xml. Pin the archives, not a mutable "latest".
type sdkPackage struct {
	label, dir, file, digest string
	size                     int64
	required                 []string
}

var sdkPackages = []sdkPackage{
	{"ADB", "platform-tools", "platform-tools_r37.0.3-darwin.zip",
		"df21339b9371fef9b19264404338dc686f59a88a1dce634b963da344909001d6", 16597626,
		[]string{"adb"}},
	{"Android Emulator", "emulator", "emulator-darwin_aarch64-16970787.zip",
		"9824ef77c4319fe123e6446d9a8b88e49c51eea458ef85986f7fc309499ee3ac", 420629851,
		[]string{"emulator", "qemu/darwin-aarch64/qemu-system-aarch64", "qemu/darwin-aarch64/qemu-system-aarch64-headless"}},
	{"Android 15 ARM64", systemImage, "sys-img/android/arm64-v8a-35_r02.zip",
		"1e6ae4fca6449c07278a333311f0ef29c5101d1e3e18ba48fbe9bd2dc5006926", 769099654, []string{"system.img", "ramdisk.img", "vendor.img", "kernel-ranchu"}},
}

// Stable API 35 r09 from sys-img/google_apis_playstore/sys-img2-3.xml.
// Verified against Google's published size and archive checksum.
var googlePlayPackage = sdkPackage{
	"Android 15 Google Play ARM64", googlePlayImage, "sys-img/google_apis_playstore/arm64-v8a-35_r09.zip",
	"97cbd9b347a92ce6cfeb9817504cca162d9a0f230ee38cd216e21920ae91fea8", 1789211399,
	[]string{"system.img", "ramdisk.img", "vendor.img", "kernel-ranchu"},
}

func (pkg sdkPackage) valid(dir string) bool {
	for _, name := range pkg.required {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || pkg.dir != systemImage && pkg.dir != googlePlayImage && !isExecutableFile(info) {
			return false
		}
	}
	return true
}

func (pkg sdkPackage) download(ctx context.Context, client *http.Client, path string, log func(string)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://dl.google.com/android/repository/"+pkg.file, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Google 下载返回 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != pkg.size {
		return errors.New("下载文件大小与发行记录不符")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = pkg.writeArchive(f, resp.Body, log)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (pkg sdkPackage) writeArchive(dst io.Writer, body io.Reader, log func(string)) error {
	h := sha256.New()
	w := io.MultiWriter(dst, h)
	r := io.LimitReader(body, pkg.size+1)
	var n int64
	for n < pkg.size {
		copied, err := io.CopyN(w, r, min(32<<20, pkg.size-n))
		if err != nil {
			return fmt.Errorf("下载中断: %w", err)
		}
		n += copied
		log(fmt.Sprintf("下载 %s · %d%%", pkg.label, n*100/pkg.size))
	}
	if extra, err := io.Copy(io.Discard, r); err != nil || extra != 0 || fmt.Sprintf("%x", h.Sum(nil)) != pkg.digest {
		return errors.New("下载文件 SHA-256 校验失败")
	}
	return nil
}

func (e *env) installSDKPackage(ctx context.Context, root string, pkg sdkPackage, client *http.Client, log func(string)) error {
	dest := filepath.Join(root, pkg.dir)
	if _, err := os.Lstat(dest); err == nil {
		if !pkg.valid(dest) {
			return fmt.Errorf("已有组件不完整，请先修复 %s", dest)
		}
		log("复用 " + pkg.label)
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".maamygo-sdk-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "package.zip")
	log("正在下载 " + pkg.label)
	if err := pkg.download(ctx, client, archive, log); err != nil {
		return err
	}
	// ditto restores the executable bits and framework links from the
	// verified Mac archives. Only the expected component directory is moved.
	log("正在解压 " + pkg.label)
	r, err := e.run(ctx, 5*time.Minute, "/usr/bin/ditto", "-x", "-k", archive, stage)
	if err != nil {
		return err
	}
	src := filepath.Join(stage, filepath.Base(dest))
	if !r.Success || !pkg.valid(src) {
		return errors.New("组件解压失败，请检查可用磁盘空间")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishNewDirectory(src, dest)
}

func (e *env) prepareSDK(ctx context.Context, root string, googlePlay bool, log func(string)) error {
	if !filepath.IsAbs(root) || strings.ContainsAny(root, "\r\n") {
		return errors.New("Android SDK 路径无效")
	}
	if err := validateADBPath(filepath.Join(root, "platform-tools", "adb")); err != nil {
		return err
	}
	client := &http.Client{Timeout: 45 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.User != nil || len(via) >= 8 {
			return errors.New("Google 下载重定向无效")
		}
		return nil
	}}
	for _, pkg := range sdkPackages {
		if googlePlay && pkg.dir == systemImage {
			pkg = googlePlayPackage
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.installSDKPackage(ctx, root, pkg, client, log); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("安装 %s 失败: %w", pkg.label, err)
		}
	}
	return nil
}
