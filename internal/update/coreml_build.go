package update

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

// The builder is an audited snapshot, never a mutable branch or a URL from the
// downloaded game resources. Both archives are rechecked on every cache hit.
const builderCommit = "35bc6e2195abc0de7255666f82d7bf9b22f6dafa"

var builderAsset = releaseAsset{
	url:  "https://codeload.github.com/" + deltaRepository + "/zip/" + builderCommit,
	size: 84234, digest: "sha256:dd6a7fc467a318049183ef99fbc6b946980449f840c88eda175cd51b969b8481",
}
var uvAsset = releaseAsset{
	url:  "https://github.com/astral-sh/uv/releases/download/0.14.0/uv-aarch64-apple-darwin.tar.gz",
	size: 14761448, digest: "sha256:9f29a3f22aff771cb5695eb5e3f77e359177e6d09ea0278b0aa3928ec6b63fb1",
}

var localBuildFiles = [...]string{"run.py", "downloads.py", "wheels.txt", "Placement.swift", "builder.patch", "ocr.patch", "MacOcr.h"}

//go:embed localbuilder/*.py localbuilder/wheels.txt localbuilder/*.swift localbuilder/*.patch localbuilder/*.h
var localScripts embed.FS

func (u *updater) reportBuild(message string, done, total int) {
	if u.compileProgress != nil {
		u.compileProgress(message, done, total)
	}
	u.log(message)
}

func (u *updater) cachedTool(stage, cache, name string, asset releaseAsset) (string, error) {
	path := filepath.Join(cache, name)
	if err := asset.verify(u.ctx, path); err == nil {
		return path, nil
	}
	if err := contextError(u.ctx); err != nil {
		return "", err
	}
	if store.TestMode() {
		return "", fmt.Errorf("离线测试缺少已校验的 %s", name)
	}
	temp := filepath.Join(stage, name)
	if err := u.download(asset.url, temp, asset.size, &asset.size); err != nil {
		return "", err
	}
	if err := asset.verify(u.ctx, temp); err != nil {
		return "", err
	}
	if err := os.Rename(temp, path); err != nil {
		return "", err
	}
	return path, nil
}

func (u *updater) compileLocal(stage string, job localBuild) error {
	if u.cfg.localBuilder != nil {
		return u.cfg.localBuilder(u.ctx, stage, job)
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("本机编译需要 Apple Silicon Mac")
	}
	if strings.ContainsAny(stage, ":;\n\r") {
		return errors.New("构建目录不能包含冒号、分号或换行")
	}
	ctx, cancel := context.WithTimeout(u.ctx, 45*time.Minute)
	defer cancel()
	download := *u
	download.ctx = ctx
	user, tmp, venv := filepath.Join(stage, "user"), filepath.Join(stage, "tmp"), filepath.Join(stage, "venv")
	for _, dir := range []string{user, tmp, job.Cache} {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		if !regularDirectory(dir) {
			return errors.New("本机编译目录无效或含符号链接")
		}
	}
	for _, name := range []string{"uv", "python", "wheels", "downloads", "models", "objects", "fixtures", "source", "swift"} {
		path := filepath.Join(job.Cache, name)
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		if !regularDirectory(path) {
			return errors.New("本机编译缓存目录无效或含符号链接")
		}
	}
	env := []string{
		"HOME=" + user, "CFFIXED_USER_HOME=" + user, "TMPDIR=" + tmp, "MAA_MAC_HOME=" + tmp,
		"PATH=" + filepath.Join(venv, "bin") + ":/usr/bin:/bin:/usr/sbin:/sbin", "LANG=en_US.UTF-8",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"UV_NO_CONFIG=1", "UV_NO_PROGRESS=1", "UV_CACHE_DIR=" + filepath.Join(job.Cache, "uv"),
		"UV_HTTP_TIMEOUT=900", "UV_HTTP_RETRIES=5",
		"UV_PYTHON_INSTALL_DIR=" + filepath.Join(job.Cache, "python"),
		"CLANG_MODULE_CACHE_PATH=" + filepath.Join(job.Cache, "swift"),
	}
	if store.TestMode() {
		env = append(env, "MAA_MAC_TEST=1", "UV_OFFLINE=1", "GIT_ALLOW_PROTOCOL=file")
	}
	run := func(program string, args ...string) error {
		return runCompiler(ctx, stage, env, u.reportBuild, program, args...)
	}
	// Check before invoking the developer tool shims, which could otherwise
	// prompt to install software in the middle of a background resource update.
	if err := run("/usr/bin/xcode-select", "-p"); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("需要安装 Xcode 命令行工具，可在终端执行 xcode-select --install")
	}
	u.reportBuild("2/7 · 准备独立的 Python 环境与已校验的构建工具…", 0, 0)
	builder, err := download.cachedTool(stage, job.Cache, "builder-"+builderCommit+".zip", builderAsset)
	if err != nil {
		return fmt.Errorf("准备编译脚本失败: %w", err)
	}
	if err := unpackArchive(ctx, builder, filepath.Join(stage, "builder"), builderPackage); err != nil {
		return err
	}
	archive, err := download.cachedTool(stage, job.Cache, "uv-0.14.0.tar.gz", uvAsset)
	if err != nil {
		return fmt.Errorf("准备 uv 失败: %w", err)
	}
	if err := run("/usr/bin/tar", "-xzf", archive, "--strip-components=1", "uv-aarch64-apple-darwin/uv"); err != nil {
		return err
	}
	uv := filepath.Join(stage, "uv")
	u.reportBuild("2/7 · 准备独立的 Python 3.13.18 运行环境…", 0, 0)
	if err := run(uv, "venv", "--no-project", "--managed-python", "--python", "3.13.18", venv); err != nil {
		return fmt.Errorf("准备 Python 运行环境失败: %w", err)
	}
	python := filepath.Join(venv, "bin", "python")
	for _, file := range localBuildFiles {
		data, err := localScripts.ReadFile("localbuilder/" + file)
		if err != nil {
			return err
		}
		dest := filepath.Join(stage, file)
		if file == "downloads.py" {
			dest = filepath.Join(stage, "builder", "coreml", file)
		}
		if err := os.WriteFile(dest, data, 0600); err != nil {
			return err
		}
	}
	// Extend only the checked, disposable builder copy. The cached ZIP stays immutable.
	if err := run("/usr/bin/patch", "-f", "-F", "0", "-d", "builder/coreml", "-p1", "-i", filepath.Join(stage, "builder.patch")); err != nil {
		return fmt.Errorf("应用本机 OCR 扩展失败: %w", err)
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "job.json"), payload, 0600); err != nil {
		return err
	}
	// Check and cache the pinned source before fetching the large Python wheels.
	if err := run(python, "-IBu", "run.py", "--source"); err != nil {
		return fmt.Errorf("准备 MaaCore 源码失败: %w", err)
	}
	u.reportBuild("3/7 · 安装已锁定版本和校验值的模型转换工具…", 0, 0)
	// Older installations may already have every wheel in uv's index cache.
	// On a miss, use resumable downloads and keep installation fully offline.
	pip := []string{"pip", "install", "--offline", "--python", python, "--require-hashes", "--only-binary=:all:", "-r", "builder/coreml/requirements.txt"}
	if err := run(uv, pip...); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := run(python, "-IBu", "run.py", "--wheels"); err != nil {
			return fmt.Errorf("准备模型转换工具失败: %w", err)
		}
		if err := run(uv, append(pip, "--no-index", "--find-links", filepath.Join(job.Cache, "wheels"))...); err != nil {
			return fmt.Errorf("安装模型转换工具失败: %w", err)
		}
	}
	return run(python, "-IBu", "run.py")
}

var ninjaProgress = regexp.MustCompile(`^\[([0-9]+)/([0-9]+)\] `)
var buildStats = regexp.MustCompile(`^MaaCore build: ([0-9.]+)s, ccache ([0-9]+)/([0-9]+) hits, ([0-9]+) misses$`)

func runCompiler(ctx context.Context, stage string, env []string, report func(string, int, int), program string, args ...string) error {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir, cmd.Env = stage, env
	cancelProcessGroup(cmd)
	cmd.WaitDelay = 3 * time.Second
	output := &compileLog{report: report}
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	output.flush()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(output.reason)
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s · %s", filepath.Base(program), msg)
	}
	return nil
}

// Combined command output is framed incrementally. Avoid posting hundreds of
// Ninja lines to the UI and do not retain a complete toolchain transcript.
type compileLog struct {
	partial  []byte
	reason   string
	progress int
	report   func(string, int, int)
}

func (w *compileLog) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 {
		line, rest, ok := bytes.Cut(data, []byte{'\n'})
		if left := 4096 - len(w.partial); left > 0 {
			w.partial = append(w.partial, line[:min(len(line), left)]...)
		}
		if ok {
			w.flush()
		}
		data = rest
	}
	return n, nil
}

func (w *compileLog) flush() {
	line := strings.TrimSpace(strings.ToValidUTF8(string(w.partial), ""))
	w.partial = w.partial[:0]
	if line == "" {
		return
	}
	for _, spec := range modelWeights {
		if strings.HasPrefix(line, spec.key+": reused ") {
			w.report("4/7 · "+spec.label+"模型已复用缓存", 0, 0)
			return
		}
		if strings.HasPrefix(line, spec.key+": converted ") {
			w.report("4/7 · "+spec.label+"模型已重新转换", 0, 0)
			return
		}
	}
	if text, ok := strings.CutPrefix(line, "MYGO "); ok {
		w.report(text, 0, 0)
	} else if match := ninjaProgress.FindStringSubmatch(line); match != nil {
		done, _ := strconv.Atoi(match[1])
		total, _ := strconv.Atoi(match[2])
		if total > 0 && done > 0 && done <= total && (done == total || done*20/total > w.progress) {
			w.progress = done * 20 / total
			w.report(fmt.Sprintf("5/7 · 编译 MaaCore · %d/%d", done, total), done, total)
		}
	} else if stats := buildStats.FindStringSubmatch(line); stats != nil {
		if stats[3] == "0" {
			w.report("编译与链接用时 "+stats[1]+" 秒 · 未启用对象缓存", 0, 0)
		} else {
			w.report(fmt.Sprintf("编译与链接用时 %s 秒 · 缓存命中 %s/%s，重编 %s 个文件", stats[1], stats[2], stats[3], stats[4]), 0, 0)
		}
	} else if !strings.Contains(line, "CalledProcessError") && (w.reason == "" || strings.Contains(strings.ToLower(line), "error") || strings.HasPrefix(line, "fatal:") || strings.HasPrefix(line, "curl:")) {
		runes := []rune(line)
		w.reason = string(runes[:min(360, len(runes))])
	}
}
