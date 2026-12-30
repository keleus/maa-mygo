package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxArchiveFiles = 100_000
	maxExpanded     = int64(2) << 30
	maxResourceZip  = int64(512) << 20
)

type packageKind uint8

const (
	corePackage packageKind = iota
	resourcePackage
	builderPackage
)

func safeArchiveName(name string) bool {
	if name == "" || !utf8.ValidString(name) || strings.ContainsAny(name, "\\\x00\r\n") || strings.HasPrefix(name, "/") {
		return false
	}
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" || path.Clean(trimmed) != trimmed {
		return false
	}
	for _, part := range strings.Split(trimmed, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

var libraryVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)

// Official macOS runtimes include unversioned aliases. The loader uses the
// versioned libraries directly, so never create or follow the links.
func libraryAliasTarget(item *zip.File, name string) (string, error) {
	const maxName = 255
	if (name != "libopencv_world4.dylib" && name != "libonnxruntime.dylib") || item.UncompressedSize64 > maxName {
		return "", fmt.Errorf("运行库包含不允许的符号链接: %q", item.Name)
	}
	r, err := item.Open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxName+1))
	if err != nil {
		return "", err
	}
	target := string(data)
	version, prefixOK := strings.CutPrefix(target, strings.TrimSuffix(name, ".dylib")+".")
	version, suffixOK := strings.CutSuffix(version, ".dylib")
	if uint64(len(data)) != item.UncompressedSize64 || !prefixOK || !suffixOK || !libraryVersion.MatchString(version) {
		return "", fmt.Errorf("运行库别名目标无效: %q", item.Name)
	}
	return target, nil
}

func unpackArchive(ctx context.Context, archivePath, destination string, kind packageKind) error {
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("无法打开 ZIP: %w", err)
	}
	defer archive.Close()
	if len(archive.File) > maxArchiveFiles {
		return errors.New("归档文件数量超出限制")
	}
	if err := os.Mkdir(destination, 0700); err != nil {
		return err
	}
	remaining := maxExpanded
	seen := make(map[string]*zip.File)
	var aliasTargets []string
	var coreRoot string
	for _, item := range archive.File {
		if err := contextError(ctx); err != nil {
			return err
		}
		if !safeArchiveName(item.Name) {
			return fmt.Errorf("归档路径无效: %q", item.Name)
		}
		root, relative, nested := strings.Cut(item.Name, "/")
		mode := item.Mode().Type()
		alias := mode == os.ModeSymlink && kind == corePackage && nested
		if mode != 0 && mode != os.ModeDir && !alias {
			return errors.New("归档包含不允许的符号链接或特殊文件")
		}
		if item.UncompressedSize64 > uint64(maxExpanded) || int64(item.UncompressedSize64) > remaining {
			return errors.New("归档解压后超过 2 GiB")
		}
		remaining -= int64(item.UncompressedSize64)
		if mode == os.ModeDir || !nested {
			continue
		}
		if alias {
			target, err := libraryAliasTarget(item, relative)
			if err != nil {
				return err
			}
			aliasTargets = append(aliasTargets, target)
		}
		selected := false
		switch kind {
		case builderPackage:
			selected = strings.HasPrefix(relative, "coreml/") || relative == "scripts/test_support.py" ||
				relative == "alpha.py" || relative == "publish.py" || relative == "delta.py"
		case resourcePackage:
			selected = strings.HasPrefix(relative, "resource/")
		case corePackage:
			selected = strings.HasPrefix(relative, "resource/") || (!strings.Contains(relative, "/") && path.Ext(relative) == ".dylib")
			if selected {
				if coreRoot != "" && root != coreRoot {
					return errors.New("运行库文件来自多个根目录")
				}
				coreRoot = root
			}
		}
		if !selected {
			continue
		}
		if _, exists := seen[relative]; exists {
			return errors.New("归档包含重复文件路径")
		}
		seen[relative] = item
		if alias {
			continue
		}
		out := filepath.Join(destination, filepath.FromSlash(relative))
		if rel, err := filepath.Rel(destination, out); err != nil || !filepath.IsLocal(rel) {
			return errors.New("归档路径越过暂存目录")
		}
		if err := os.MkdirAll(filepath.Dir(out), 0700); err != nil {
			return err
		}
		reader, err := item.Open()
		if err != nil {
			return err
		}
		file, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			reader.Close()
			return err
		}
		written, copyErr := copyContext(ctx, file, io.LimitReader(reader, int64(item.UncompressedSize64)+1))
		closeErr := file.Close()
		readerErr := reader.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if readerErr != nil {
			return readerErr
		}
		if written != int64(item.UncompressedSize64) {
			return errors.New("归档文件内容不完整")
		}
		if err := os.Chmod(out, 0644); err != nil {
			return err
		}
	}
	// ZIP entries may precede or follow their aliases.
	for _, target := range aliasTargets {
		if item := seen[target]; item == nil || !item.Mode().IsRegular() {
			return fmt.Errorf("运行库缺少别名对应的普通文件: %q", target)
		}
	}
	return nil
}

func (u *updater) stage(layer string, tx *transaction) (string, error) {
	root, err := u.layerRoot(layer)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(root, ".maamac-update-*")
	if err != nil {
		return "", err
	}
	tx.cleanup(func() { _ = os.RemoveAll(dir) })
	return dir, nil
}

func (u *updater) layerRoot(layer string) (string, error) {
	switch layer {
	case "runtime", "resources", "ota":
	default:
		return "", errors.New("未知运行库层")
	}
	root := filepath.Join(u.home, layer)
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err = os.Lstat(root)
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s 层目录无效或为符号链接", layer)
	}
	return root, nil
}

func managed(path string) bool {
	info, err := os.Lstat(filepath.Join(path, ".maa-managed"))
	return err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0
}

func markManaged(path string) error {
	f, err := os.OpenFile(filepath.Join(path, ".maa-managed"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}

func directoryEmpty(path string) (bool, error) {
	dir, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

func regularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0
}

func regularDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

func readBoundedRegular(path string, limit int64) ([]byte, error) {
	return readBoundedRegularContext(context.Background(), path, limit)
}

func readBoundedRegularContext(ctx context.Context, path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > limit {
		return nil, fmt.Errorf("%s 不是有效的普通文件", filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var buffer bytes.Buffer
	written, err := copyContext(ctx, &buffer, io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if written > limit {
		return nil, errors.New("文件读取失败或超出大小限制")
	}
	return buffer.Bytes(), nil
}

func decodeJSONObject(data []byte) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return errors.New("活动数据格式错误")
	}
	return nil
}

type fileIdentity struct {
	size   int64
	digest string
}

func (u *updater) treesEqual(left, right string) (bool, error) {
	a, err := u.treeIdentity(left)
	if err != nil {
		return false, err
	}
	b, err := u.treeIdentity(right)
	if err != nil {
		return false, err
	}
	if len(a) != len(b) {
		return false, nil
	}
	for name, identity := range a {
		if b[name] != identity {
			return false, nil
		}
	}
	return true, nil
}

func (u *updater) treeIdentity(root string) (map[string]fileIdentity, error) {
	if !regularDirectory(root) {
		return nil, errors.New("层目录无效或为符号链接")
	}
	result := make(map[string]fileIdentity)
	remaining := maxExpanded
	err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := contextError(u.ctx); err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("层目录包含符号链接")
		}
		if entry.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("层目录包含特殊文件")
		}
		relative, err := filepath.Rel(root, file)
		if err != nil || !filepath.IsLocal(relative) {
			return errors.New("层文件路径无效")
		}
		relative = filepath.ToSlash(relative)
		if relative == ".maa-managed" {
			return nil
		}
		if len(result) >= maxArchiveFiles || info.Size() < 0 || info.Size() > remaining {
			return errors.New("层文件数量或大小超出限制")
		}
		remaining -= info.Size()
		in, err := os.Open(file)
		if err != nil {
			return err
		}
		hash := sha256.New()
		written, copyErr := copyContext(u.ctx, hash, io.LimitReader(in, info.Size()+1))
		closeErr := in.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if written != info.Size() {
			return errors.New("层文件读取长度变化")
		}
		result[relative] = fileIdentity{size: info.Size(), digest: hex.EncodeToString(hash.Sum(nil))}
		return nil
	})
	return result, err
}
