package client

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

// A downloaded artifact is verified once on the mounted volume and again
// after copying. Neither path is derived from a remote filename.
type Prepared struct {
	Tag            string
	current, stage string
}

func (p *Prepared) Close() {
	if p != nil && p.stage != "" {
		_ = os.RemoveAll(p.stage)
		p.stage = ""
	}
}

func bundle() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if filepath.Ext(app) != ".app" || filepath.Join(app, "Contents/MacOS", AppName) != exe ||
		strings.HasPrefix(app, "/Volumes/") || strings.Contains(app, "/AppTranslocation/") {
		return "", errors.New("请先将 MaaMyGO 拖到「应用程序」后再打开")
	}
	return app, nil
}

func verify(ctx context.Context, app, version string) error {
	return verifyWith(ctx, app, version,
		func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		},
		func(ctx context.Context, name string, args ...string) error {
			return exec.CommandContext(ctx, name, args...).Run()
		},
	)
}

func verifyWith(
	ctx context.Context,
	app, version string,
	output func(context.Context, string, ...string) ([]byte, error),
	run func(context.Context, string, ...string) error,
) error {
	for _, part := range []string{"", "Contents", "Contents/MacOS"} {
		if st, err := os.Lstat(filepath.Join(app, part)); err != nil || !st.IsDir() {
			return errors.New("应用包目录无效")
		}
	}
	for key, want := range map[string]string{"CFBundleIdentifier": Bundle, "CFBundleShortVersionString": version, "CFBundleExecutable": AppName} {
		b, err := output(ctx, "/usr/bin/plutil", "-extract", key, "raw", "-o", "-", filepath.Join(app, "Contents/Info.plist"))
		if err != nil || strings.TrimSpace(string(b)) != want {
			return errors.New("应用标识、程序或版本不符")
		}
	}
	path := filepath.Join(app, "Contents/MacOS", AppName)
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		return errors.New("主程序无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	var header [8]byte
	_, err = io.ReadFull(f, header[:])
	f.Close()
	if err != nil || binary.LittleEndian.Uint32(header[:4]) != 0xfeedfacf || binary.LittleEndian.Uint32(header[4:]) != 0x0100000c {
		return errors.New("需要 Apple Silicon 客户端")
	}
	if err := run(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", app); err != nil {
		return errors.New("客户端签名校验失败")
	}
	return nil
}

// The pinned public certificate also gives an ad hoc CI build a trustworthy
// path to the first signed release. Subsequent signed upgrades must preserve
// the current designated requirement in addition to the certificate.
const releaseCertificate = "85a375decdde368eda640496d91a00c33e72cf475f66d56277824c163452b78d"

func certificate(ctx context.Context, app string) (string, error) {
	tmp, err := os.MkdirTemp("", "maamygo-cert-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	prefix := filepath.Join(tmp, "leaf-")
	if err = exec.CommandContext(ctx, "/usr/bin/codesign", "-d", "--extract-certificates="+prefix, app).Run(); err != nil {
		return "", errors.New("无法读取客户端签名")
	}
	der, err := os.ReadFile(prefix + "0")
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:]), nil
}

func requirement(ctx context.Context, app string) (string, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-d", "-r-", app).CombinedOutput()
	if err == nil {
		for line := range strings.SplitSeq(string(out), "\n") {
			if s, ok := strings.CutPrefix(line, "designated => "); ok && s != "" {
				return s, nil
			}
		}
	}
	return "", errors.New("无法读取应用签名要求")
}

func continuity(ctx context.Context, old, next string) error {
	return continuityWith(ctx, old, next, certificate, requirement, func(ctx context.Context, rule, app string) error {
		return exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "-R="+rule, app).Run()
	})
}

func continuityWith(
	ctx context.Context,
	old, next string,
	readCertificate func(context.Context, string) (string, error),
	readRequirement func(context.Context, string) (string, error),
	verifyRequirement func(context.Context, string, string) error,
) error {
	candidate, err := readCertificate(ctx, next)
	if err != nil {
		return err
	}
	if candidate == "" {
		return errors.New("自动安装需要有签名身份的发行版")
	}
	current, err := readCertificate(ctx, old)
	if err != nil {
		return err
	}
	if current == "" && candidate == releaseCertificate {
		return nil
	}
	if current != candidate {
		return errors.New("新版未沿用现有签名身份，请手动安装")
	}
	oldDR, err := readRequirement(ctx, old)
	if err != nil {
		return err
	}
	newDR, err := readRequirement(ctx, next)
	if err != nil {
		return err
	}
	if oldDR != newDR || verifyRequirement(ctx, oldDR, next) != nil {
		return errors.New("新版签名规则已变化，请手动安装")
	}
	return nil
}

func extract(ctx context.Context, file, candidate, version string) (err error) {
	mount, err := os.MkdirTemp("", "maamygo-mount-")
	if err != nil {
		return err
	}
	// Never recursively remove a mount point, even on a failed detach.
	defer os.Remove(mount)
	if err = exec.CommandContext(ctx, "/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, file).Run(); err != nil {
		return errors.New("无法挂载客户端镜像")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if e := exec.CommandContext(cleanup, "/usr/bin/hdiutil", "detach", mount).Run(); e != nil {
			err = errors.Join(err, errors.New("无法卸载客户端镜像，请手动推出"))
		}
	}()
	source := filepath.Join(mount, AppName+".app")
	if err = verify(ctx, source, version); err != nil {
		return err
	}
	if err = exec.CommandContext(ctx, "/usr/bin/ditto", source, candidate).Run(); err != nil {
		return errors.New("复制新版客户端失败")
	}
	return verify(ctx, candidate, version)
}

func Prepare(ctx context.Context, home string, chosen Release, log func(string)) (result *Prepared, err error) {
	if store.TestMode() {
		return nil, errors.New("测试环境禁止下载客户端")
	}
	if log == nil {
		log = func(string) {}
	}
	current, err := bundle()
	if err != nil {
		return nil, err
	}
	if err = verify(ctx, current, Version); err != nil {
		return nil, err
	}
	release, err := Check(ctx)
	if err != nil {
		return nil, err
	}
	if !release.Downloadable() || chosen.Tag != release.Tag || chosen.Digest != release.Digest {
		return nil, errors.New("客户端发布内容已变化，请重新检查")
	}
	root := filepath.Join(home, "updates")
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	if st, e := os.Lstat(root); e != nil || !st.IsDir() {
		return nil, errors.New("客户端更新目录无效")
	}
	stage, err := os.MkdirTemp(root, "client-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if result == nil {
			os.RemoveAll(stage)
		}
	}()
	file := filepath.Join(stage, "update.dmg")
	log("正在下载客户端 " + release.Tag)
	resp, err := get(ctx, release.URL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("客户端附件下载失败 · HTTP %d", resp.StatusCode)
	}
	if err = saveImage(resp.Body, file, release); err != nil {
		return nil, err
	}
	log("正在校验客户端版本和签名")
	candidate := filepath.Join(stage, AppName+".app")
	if err = extract(ctx, file, candidate, release.Tag[1:]); err != nil {
		return nil, err
	}
	if err = continuity(ctx, current, candidate); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	os.Remove(file)
	return &Prepared{Tag: release.Tag, current: current, stage: stage}, nil
}

func (p *Prepared) Install(ctx context.Context, selected Release) error {
	if store.TestMode() {
		return errors.New("测试环境禁止替换应用")
	}
	current, err := bundle()
	if err != nil {
		return err
	}
	if p == nil || p.stage == "" || p.current != current || p.Tag != selected.Tag || !selected.Downloadable() {
		return errors.New("请重新检查并下载更新")
	}
	candidate := filepath.Join(p.stage, AppName+".app")
	if err = verify(ctx, current, Version); err != nil {
		return err
	}
	if err = verify(ctx, candidate, p.Tag[1:]); err != nil {
		return err
	}
	if err = continuity(ctx, current, candidate); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return p.replace(candidate, exchange, func() error {
		if err := verify(ctx, current, p.Tag[1:]); err != nil {
			return err
		}
		// The new process must not race the old process for instance.lock.
		cmd := exec.Command("/bin/sh", "-c", `while kill -0 "$1" 2>/dev/null; do /bin/sleep 0.2; done; exec /usr/bin/open "$2"`, "maamygo-relaunch", fmt.Sprint(os.Getpid()), current)
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	})
}

func (p *Prepared) replace(candidate string, swap func(string, string) error, relaunch func() error) error {
	if err := swap(p.current, candidate); err != nil {
		return fmt.Errorf("无法原子替换客户端，请手动安装 · %w", err)
	}
	if err := relaunch(); err != nil {
		if restore := swap(p.current, candidate); restore != nil {
			p.stage = ""
			return fmt.Errorf("安装失败且未能自动回退，原应用保留在 %s · %w", candidate, errors.Join(err, restore))
		}
		return fmt.Errorf("未能安排重启，已恢复原应用 · %w", err)
	}
	return nil
}
