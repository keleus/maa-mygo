package device

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const maxCommandOutput = 4 << 20

var errCommandTimeout = errors.New("command timed out")

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func validateExecutableADB(e *env, adbPath string) error {
	if err := validateADBPath(adbPath); err != nil {
		return err
	}
	if e.testMode() {
		return validateTestFakeADB(e.testHome(), adbPath)
	}
	info, err := os.Stat(adbPath)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("找不到 ADB，请检查设备设置")
	}
	if !isExecutableFile(info) {
		return errors.New("无法运行 ADB，请确认已选择可执行的 ADB 文件")
	}
	return nil
}

// In MAA_MAC_TEST/MAA_MAC_SMOKE mode, ADB must be the regular executable
// fake-adb inside MAA_MAC_HOME. Real system ADB binaries and symlinks are forbidden.
func validateTestFakeADB(home, adbPath string) error {
	if !filepath.IsAbs(home) {
		return errors.New("测试模式下缺少有效的 MAA_MAC_HOME")
	}
	homeInfo, err := os.Lstat(home)
	if err != nil || !homeInfo.IsDir() {
		return errors.New("测试目录无效，禁止运行外部 ADB")
	}
	clean := filepath.Clean(adbPath)
	if filepath.Base(clean) != "fake-adb" {
		return errors.New("测试模式下仅允许使用 MAA_MAC_HOME 下的 fake-adb")
	}
	parentInfo, err := os.Stat(filepath.Dir(clean))
	if err != nil {
		return errors.New("测试模式下仅允许使用 MAA_MAC_HOME 下的 fake-adb")
	}
	homeStat, err := os.Stat(home)
	if err != nil || !os.SameFile(homeStat, parentInfo) {
		return errors.New("测试模式下仅允许使用 MAA_MAC_HOME 下的 fake-adb")
	}
	info, err := os.Lstat(clean)
	if err != nil || !info.Mode().IsRegular() || !isExecutableFile(info) {
		return errors.New("测试目录下找不到可执行的 fake-adb")
	}
	return nil
}

func openMacApp(ctx context.Context, e *env, args []string) (reply, error) {
	if e.testMode() {
		return reply{}, errors.New("测试模式下禁止启动外部应用")
	}
	if runtime.GOOS != "darwin" {
		return reply{}, errors.New("当前系统不支持启动 macOS 应用")
	}
	return e.run(ctx, 0, "/usr/bin/open", args...)
}

// execCommand runs program directly without invoking any shell.
func execCommand(ctx context.Context, timeout time.Duration, program string, args ...string) (reply, error) {
	return execCommandInput(ctx, timeout, nil, program, args...)
}

func execCommandInput(ctx context.Context, timeout time.Duration, input io.Reader, program string, args ...string) (reply, error) {
	if err := ctx.Err(); err != nil {
		return reply{}, err
	}
	cmdCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		cmdCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(cmdCtx, program, args...)
	cmd.Stdin = input
	var stdout, stderr limitedBuffer
	stdout.max = maxCommandOutput
	stderr.max = maxCommandOutput
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 500 * time.Millisecond
	configureCommand(cmd)

	err := cmd.Run()
	text := stdout.buf.String() + "\n" + stderr.buf.String()

	if ctx.Err() != nil {
		return reply{}, ctx.Err()
	}
	if cmdCtx.Err() != nil {
		return reply{}, fmt.Errorf("%w: %w", errCommandTimeout, cmdCtx.Err())
	}
	if err == nil {
		return reply{Success: true, Text: text}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return reply{Success: false, Text: text}, nil
	}
	return reply{}, err
}

func readBoundedFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("文件类型或大小无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("文件超出大小限制")
	}
	return data, nil
}
