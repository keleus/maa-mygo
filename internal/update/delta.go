package update

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/keleus/maa-mygo/internal/ghrelease"
	"github.com/keleus/maa-mygo/internal/store"
)

const (
	deltaBlock       = int64(4096)
	maxDeltaManifest = int64(16) << 20
)

func (u *updater) fetchReleaseArchive(current store.Runtime, release githubRelease, destination string) error {
	name := "MAA-" + release.TagName + "-macos-runtime-universal.zip"
	official, err := u.asset(release, name)
	if err != nil {
		return err
	}
	mirror := u.cfg.deltaBase + "/" + deltaRepository + "/releases/download/" + release.TagName
	eligible, eligibilityErr := u.deltaEligible(current, release.TagName)
	if eligibilityErr != nil {
		return eligibilityErr
	}
	if eligible {
		if patched, err := u.preferDelta(current, release.TagName, mirror, name, official, destination); patched || err != nil {
			return err
		}
	}

	mirrored := official
	mirrored.url = mirror + "/" + name
	u.log("正在从镜像下载 MaaCore 完整包 · " + release.TagName)
	if err := u.fetchVerified(mirrored, destination); err == nil {
		return nil
	} else {
		if contextError(u.ctx) != nil {
			return contextError(u.ctx)
		}
		var limit *ghrelease.LimitError
		if errors.As(err, &limit) {
			return err
		}
		u.log("镜像不可用，改从官方发布下载完整包 · " + err.Error())
	}
	return u.fetchVerified(official, destination)
}

// A missing or unusable patch is recoverable. Cancellation must never trigger
// another download, and a successful patch has already passed official.verify.
func (u *updater) preferDelta(current store.Runtime, target, mirror, name string, official releaseAsset, destination string) (bool, error) {
	u.log("正在查找 MaaCore 增量包…")
	patched, err := u.tryDelta(current, target, mirror, name, official, destination)
	if cancelled := contextError(u.ctx); cancelled != nil {
		return false, cancelled
	}
	var limit *ghrelease.LimitError
	if errors.As(err, &limit) {
		return false, err
	}
	if err != nil {
		u.log("增量包不可用，改用完整包 · " + err.Error())
	} else if !patched {
		u.log("未找到匹配的增量包，改用完整包")
	} else {
		u.log("增量还原成功，已核对官方 SHA-256")
	}
	return patched, nil
}

func (u *updater) deltaEligible(current store.Runtime, target string) (bool, error) {
	if current.CIRun != nil || !u.coreReady(current) {
		return false, nil
	}
	installed, err := parseVersion(current.Core)
	if err != nil {
		return false, err
	}
	next, err := parseVersion(target)
	if err != nil {
		return false, err
	}
	return compareVersions(installed, next) < 0, nil
}

type deltaIndex struct {
	Format   int          `json:"format"`
	Tag      string       `json:"tag"`
	Upstream string       `json:"upstream"`
	Full     deltaFull    `json:"full"`
	Patches  []deltaPatch `json:"patches"`
}

type deltaFull struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type deltaPatch struct {
	From   string `json:"from"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func (u *updater) tryDelta(current store.Runtime, target, mirror, fullName string, official releaseAsset, destination string) (bool, error) {
	var index deltaIndex
	if err := u.getJSON(mirror+"/manifest.json", maxDeltaManifest, false, &index); err != nil {
		return false, err
	}
	if index.Format != 1 || index.Tag != target || index.Upstream != official.url || index.Full.Name != fullName || index.Full.Size != official.size || !strings.EqualFold(index.Full.Digest, official.digest) {
		return false, errors.New("增量清单与官方发布不一致")
	}
	name := "MaaCore-" + current.Core + "-to-" + target + "-macos-universal.delta.zip"
	var selected *deltaPatch
	for i := range index.Patches {
		if index.Patches[i].From == current.Core && index.Patches[i].Name == name {
			selected = &index.Patches[i]
			break
		}
	}
	if selected == nil {
		return false, nil
	}
	if selected.Size <= 0 || selected.Size >= official.size {
		return false, errors.New("增量包大小异常")
	}
	if err := validateDigest(selected.Digest); err != nil {
		return false, err
	}
	u.log(fmt.Sprintf("正在下载 MaaCore 增量包 · %s → %s", current.Core, target))
	patchPath := destination + ".delta.zip"
	_ = os.Remove(patchPath)
	patchAsset := releaseAsset{url: mirror + "/" + name, size: selected.Size, digest: selected.Digest}
	if err := u.fetchVerified(patchAsset, patchPath); err != nil {
		return false, err
	}
	defer os.Remove(patchPath)
	if err := contextError(u.ctx); err != nil {
		return false, err
	}
	u.log("正在用本地文件还原官方运行库…")
	if err := u.rebuildDelta(patchPath, destination, current, target, official); err != nil {
		_ = os.Remove(destination)
		return false, err
	}
	return true, nil
}

type deltaManifest struct {
	Format int           `json:"format"`
	From   string        `json:"from"`
	To     string        `json:"to"`
	Size   int64         `json:"size"`
	Digest string        `json:"digest"`
	Files  []deltaMember `json:"files"`
}

type deltaMember struct {
	Path       string
	Offset     int64
	Compressed int64
	Size       int64
	Edits      []int64
}

func (m *deltaMember) UnmarshalJSON(data []byte) error {
	var fields []json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || len(fields) != 5 {
		return errors.New("增量文件清单格式错误")
	}
	var next deltaMember
	for i, target := range []any{&next.Path, &next.Offset, &next.Compressed, &next.Size, &next.Edits} {
		if err := json.Unmarshal(fields[i], target); err != nil {
			return errors.New("增量文件清单字段无效")
		}
	}
	if next.Edits == nil {
		next.Edits = []int64{}
	}
	*m = next
	return nil
}

func (m deltaManifest) validate(from, target string, official releaseAsset) (int64, int64, error) {
	if m.Format != 1 || m.From != from || m.To != target || m.Size != official.size || !strings.EqualFold(m.Digest, official.digest) {
		return 0, 0, errors.New("增量包与版本或官方摘要不符")
	}
	if len(m.Files) == 0 || len(m.Files) > maxArchiveFiles {
		return 0, 0, errors.New("增量文件数量异常")
	}
	seen := make(map[string]struct{})
	remaining := maxExpanded
	cursor := int64(0)
	literals := m.Size
	blocks := int64(0)
	for _, file := range m.Files {
		validPayload := strings.HasPrefix(file.Path, "resource/") || (!strings.Contains(file.Path, "/") && path.Ext(file.Path) == ".dylib")
		if !safeArchiveName(file.Path) || !validPayload {
			return 0, 0, errors.New("增量文件路径无效")
		}
		if _, duplicate := seen[file.Path]; duplicate {
			return 0, 0, errors.New("增量文件路径重复")
		}
		seen[file.Path] = struct{}{}
		if file.Size <= 0 || file.Size > 128<<20 || file.Size > remaining {
			return 0, 0, errors.New("增量文件大小异常或总量超限")
		}
		remaining -= file.Size
		if file.Offset < cursor || file.Offset > m.Size || file.Compressed <= 0 || file.Compressed > m.Size-file.Offset {
			return 0, 0, errors.New("增量数据段越界或重叠")
		}
		cursor = file.Offset + file.Compressed
		if file.Compressed > literals {
			return 0, 0, errors.New("增量字面量长度下溢")
		}
		literals -= file.Compressed
		last := int64(-1)
		count := (file.Size + deltaBlock - 1) / deltaBlock
		for _, edit := range file.Edits {
			if edit < 0 || edit >= count || edit <= last {
				return 0, 0, errors.New("增量块越界、重复或乱序")
			}
			length := deltaBlock
			if remain := file.Size - edit*deltaBlock; remain < length {
				length = remain
			}
			if blocks > maxExpanded-length {
				return 0, 0, errors.New("增量块总量超限")
			}
			blocks += length
			last = edit
		}
	}
	return literals, blocks, nil
}

func (u *updater) rebuildDelta(patch, destination string, current store.Runtime, target string, official releaseAsset) error {
	if err := contextError(u.ctx); err != nil {
		return err
	}
	archive, err := zip.OpenReader(patch)
	if err != nil {
		return err
	}
	defer archive.Close()
	if len(archive.File) != 3 {
		return errors.New("增量包结构不符")
	}
	entries := make(map[string]*zip.File)
	for _, item := range archive.File {
		if !safeArchiveName(item.Name) || strings.Contains(item.Name, "/") || item.FileInfo().Mode()&os.ModeType != 0 {
			return errors.New("增量包包含异常文件")
		}
		if item.Name != "manifest.json" && item.Name != "literals" && item.Name != "blocks" {
			return errors.New("增量包包含未知文件")
		}
		if entries[item.Name] != nil {
			return errors.New("增量包包含重复文件")
		}
		entries[item.Name] = item
	}
	for _, name := range []string{"manifest.json", "literals", "blocks"} {
		if entries[name] == nil {
			return errors.New("增量包缺少必要文件")
		}
	}
	manifestBytes, err := readZipEntry(entries["manifest.json"], maxDeltaManifest)
	if err != nil {
		return err
	}
	var manifest deltaManifest
	decoder := json.NewDecoder(strings.NewReader(string(manifestBytes)))
	if err := decoder.Decode(&manifest); err != nil {
		return fmt.Errorf("增量清单格式错误: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("增量清单末尾有多余内容")
	}
	literalSize, blockSize, err := manifest.validate(current.Core, target, official)
	if err != nil {
		return err
	}
	if int64(entries["literals"].UncompressedSize64) != literalSize || int64(entries["blocks"].UncompressedSize64) != blockSize {
		return errors.New("增量数据长度不符")
	}
	work, err := os.MkdirTemp(filepath.Dir(destination), ".maamac-delta-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	blocks, err := entries["blocks"].Open()
	if err != nil {
		return err
	}
	if err := u.prepareDeltaFiles(manifest.Files, filepath.Join(u.home, "runtime", current.Core), work, blocks); err != nil {
		blocks.Close()
		return err
	}
	if err := blocks.Close(); err != nil {
		return err
	}
	if err := u.recompressDelta(work); err != nil {
		return err
	}
	if err := u.assembleDelta(entries["literals"], manifest.Files, work, official, destination); err != nil {
		_ = os.Remove(destination)
		return err
	}
	return nil
}

func readZipEntry(item *zip.File, limit int64) ([]byte, error) {
	if int64(item.UncompressedSize64) > limit {
		return nil, errors.New("ZIP 条目超出大小限制")
	}
	reader, err := item.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(data)) > limit || int64(len(data)) != int64(item.UncompressedSize64) {
		return nil, errors.New("ZIP 条目不完整或超出限制")
	}
	return data, nil
}

func (u *updater) prepareDeltaFiles(files []deltaMember, root, work string, blocks io.Reader) error {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("本地核心目录无效")
	}
	list, err := os.OpenFile(filepath.Join(work, "files"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	writer := bufio.NewWriter(list)
	defer list.Close()
	for index, member := range files {
		if err := contextError(u.ctx); err != nil {
			return err
		}
		source, err := openLocalPayload(root, member.Path, member.Size)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(filepath.Join(work, strconv.Itoa(index)), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			source.Close()
			return err
		}
		if err := copyExactContext(u.ctx, out, source, member.Size); err != nil {
			source.Close()
			out.Close()
			return err
		}
		if err := source.Close(); err != nil {
			out.Close()
			return err
		}
		for _, edit := range member.Edits {
			offset := edit * deltaBlock
			if _, err := out.Seek(offset, io.SeekStart); err != nil {
				out.Close()
				return err
			}
			length := deltaBlock
			if member.Size-offset < length {
				length = member.Size - offset
			}
			if err := copyExactContext(u.ctx, out, blocks, length); err != nil {
				out.Close()
				return err
			}
		}
		if err := out.Close(); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(writer, index); err != nil {
			return err
		}
	}
	var extra [1]byte
	if n, err := blocks.Read(extra[:]); n != 0 || (err != nil && !errors.Is(err, io.EOF)) {
		return errors.New("增量块数据多余")
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	return list.Sync()
}

func openLocalPayload(root, slashPath string, expected int64) (*os.File, error) {
	current := root
	parts := strings.Split(slashPath, "/")
	for index, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("本地核心文件缺失或经过符号链接")
		}
		if index < len(parts)-1 && !info.IsDir() {
			return nil, errors.New("本地核心路径包含非目录组件")
		}
		if index == len(parts)-1 && (!info.Mode().IsRegular() || info.Size() != expected) {
			return nil, errors.New("本地核心文件与增量基线不符")
		}
	}
	return os.Open(current)
}

func copyExactContext(ctx context.Context, destination io.Writer, source io.Reader, length int64) error {
	if length < 0 {
		return errors.New("复制长度无效")
	}
	written, err := copyContext(ctx, destination, io.LimitReader(source, length))
	if err != nil {
		return err
	}
	if written != length {
		return errors.New("增量包数据不完整")
	}
	return nil
}

func (u *updater) recompressDelta(work string) error {
	if err := contextError(u.ctx); err != nil {
		return err
	}
	input, err := os.Open(filepath.Join(work, "files"))
	if err != nil {
		return err
	}
	defer input.Close()
	command := exec.CommandContext(u.ctx, "/usr/bin/zip", "-q", "-9", "-X", "-nw", "reuse.zip", "-@")
	command.Dir = work
	command.Env = removeEnvironment(os.Environ(), "ZIP", "ZIPOPT")
	command.Stdin = input
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		if contextError(u.ctx) != nil {
			return contextError(u.ctx)
		}
		return errors.New("无法重压本地核心文件")
	}
	return nil
}

func removeEnvironment(environment []string, names ...string) []string {
	blocked := make(map[string]bool, len(names))
	for _, name := range names {
		blocked[name] = true
	}
	result := environment[:0]
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if !blocked[key] {
			result = append(result, entry)
		}
	}
	return result
}

func (u *updater) assembleDelta(literalEntry *zip.File, files []deltaMember, work string, official releaseAsset, destination string) error {
	reused, err := zip.OpenReader(filepath.Join(work, "reuse.zip"))
	if err != nil {
		return err
	}
	defer reused.Close()
	if len(reused.File) != len(files) {
		return errors.New("重压文件数量不符")
	}
	literals, err := literalEntry.Open()
	if err != nil {
		return err
	}
	defer literals.Close()
	result := filepath.Join(work, "result.zip")
	out, err := os.OpenFile(result, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	buffered := bufio.NewWriter(out)
	cursor := int64(0)
	for index, member := range files {
		if err := contextError(u.ctx); err != nil {
			out.Close()
			return err
		}
		if err := copyExactContext(u.ctx, buffered, literals, member.Offset-cursor); err != nil {
			out.Close()
			return err
		}
		item := reused.File[index]
		if item.Name != strconv.Itoa(index) || int64(item.CompressedSize64) != member.Compressed {
			out.Close()
			return errors.New("本地文件重压结果与上游不符")
		}
		raw, err := item.OpenRaw()
		if err != nil {
			out.Close()
			return err
		}
		if err := copyExactContext(u.ctx, buffered, raw, member.Compressed); err != nil {
			out.Close()
			return err
		}
		cursor = member.Offset + member.Compressed
	}
	if err := copyExactContext(u.ctx, buffered, literals, official.size-cursor); err != nil {
		out.Close()
		return err
	}
	var extra [1]byte
	if n, err := literals.Read(extra[:]); n != 0 || (err != nil && !errors.Is(err, io.EOF)) {
		out.Close()
		return errors.New("增量字面量数据多余")
	}
	if err := buffered.Flush(); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := contextError(u.ctx); err != nil {
		return err
	}
	if err := official.verify(u.ctx, result); err != nil {
		return err
	}
	_ = os.Remove(destination)
	return os.Rename(result, destination)
}
