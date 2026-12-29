package store

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

// TestMode also treats an explicitly empty flag as a request for isolation.
func TestMode() bool {
	_, test := os.LookupEnv("MAA_MAC_TEST")
	_, smoke := os.LookupEnv("MAA_MAC_SMOKE")
	return test || smoke
}

// Home preserves the original Application Support directory across client
// upgrades. Resolving it must not inspect a core or alter either manifest.
func Home() (string, error) {
	if TestMode() {
		return PreviewHome()
	}
	path, override := os.LookupEnv("MAA_MAC_HOME")
	if !override {
		user, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(user, "Library", "Application Support", "MaaMac")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) == "/" {
		return "", errors.New("MAA_MAC_HOME 应为独立的绝对路径")
	}
	path = filepath.Clean(path)
	if err := os.MkdirAll(path, 0700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return "", errors.New("数据目录不存在或为符号链接")
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return validateHome(root)
}

// PreviewHome is the stricter test-only entrance, including subprocesses.
func PreviewHome() (string, error) {
	path := os.Getenv("MAA_MAC_HOME")
	if !filepath.IsAbs(path) {
		return "", errors.New("测试需要独立的绝对路径 MAA_MAC_HOME")
	}
	path = filepath.Clean(path)
	d, err := os.Lstat(path)
	if err != nil || !d.IsDir() {
		return "", errors.New("测试目录不存在或为符号链接")
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", err
	}
	if filepath.Dir(root) != temp || !strings.HasPrefix(filepath.Base(root), "maamac-test-") || !regular(filepath.Join(root, ".maamac-test")) {
		return "", errors.New("请使用 scripts/test_support.py 创建独立的测试目录")
	}
	return validateHome(root)
}

func validateHome(root string) (string, error) {
	for _, name := range []string{"settings.json", "instance.lock", "installation.json", "task-selection.json"} {
		if err := checkFile(filepath.Join(root, name)); err != nil {
			return "", err
		}
	}
	for _, name := range []string{"core-data", "results", "runtime", "resources", "ota", "updates", "copilot"} {
		if info, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) && (err != nil || !info.IsDir()) {
			return "", fmt.Errorf("%s 目录无效", name)
		}
	}
	return root, nil
}

func regular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func checkFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s 应为普通文件，不能为符号链接", filepath.Base(path))
	}
	return nil
}

// Lock uses the same open-file-description lock as fs2 in the Rust app.
// Children receive a duplicate through ExtraFiles. Close, never LOCK_UN, so
// the last surviving worker still excludes a second instance after a crash.
func Lock(home string) (*os.File, error) {
	path := filepath.Join(home, "instance.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	if info, e := f.Stat(); e != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("实例锁文件无效")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("已有实例运行，请先退出其他窗口")
		}
		return nil, fmt.Errorf("无法锁定配置目录 · %w", err)
	}
	return f, nil
}

// ReadDocument reads bounded UTF-8 files, rejecting links and special files.
func ReadDocument(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("%s 格式或大小无效", filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit || !utf8.Valid(data) {
		return nil, fmt.Errorf("%s 内容无效或超出限制", filepath.Base(path))
	}
	return data, nil
}

// ReplaceDocument atomically writes a private file. A failed write leaves the previous inode in place. No operation after
// rename can be reported as an uncommitted edit to the caller.
func ReplaceDocument(path string, data []byte) error {
	if err := checkFile(path); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".maamac-write-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, path)
}
