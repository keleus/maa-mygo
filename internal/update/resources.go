package update

import (
	"context"
	"crypto/sha1" // Git tree object IDs use SHA-1 by protocol.
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

func (u *updater) updateResources(next *store.Runtime, tx *transaction) error {
	if !u.coreReady(*next) {
		return errors.New("请先安装 MaaCore")
	}
	u.log("正在检查 MaaResource…")
	latest, err := u.latestResourceVersion()
	if err != nil {
		return err
	}
	if latest > runtimeResourceVersion(*next) {
		u.log("正在下载游戏资源 · " + latest)
		content, actual, err := u.fetchResource(latest, tx)
		if err != nil {
			return err
		}
		undo, err := u.publishResource(content, actual)
		if err != nil {
			return err
		}
		tx.add(undo)
		next.Resource = actual
	} else {
		u.log("游戏资源已是最新 · " + runtimeResourceVersion(*next))
	}
	if err := contextError(u.ctx); err != nil {
		return err
	}
	u.log("正在同步活动关卡与各区服导航…")
	id, content, err := u.fetchOTA(tx)
	if err != nil {
		return err
	}
	undo, err := u.publishOTA(content, id)
	if err != nil {
		return err
	}
	tx.add(undo)
	next.OTA = id
	return nil
}

func (u *updater) latestResourceVersion() (string, error) {
	var document struct {
		LastUpdated string `json:"last_updated"`
	}
	if err := u.getJSON(u.cfg.resourceVersionURL, maxMetadata, false, &document); err != nil {
		if u.ctx.Err() != nil || u.cfg.resourceVersionCDN == "" {
			return "", fmt.Errorf("无法查询 MaaResource: %w", err)
		}
		// The CDN is a version hint only. Never install unverified relay bytes.
		u.log("官方资源版本查询失败，尝试 jsDelivr 缓存（可能滞后）")
		document.LastUpdated = ""
		if fallback := u.getJSON(u.cfg.resourceVersionCDN, maxMetadata, false, &document); fallback != nil {
			return "", fmt.Errorf("无法查询 MaaResource: %w", errors.Join(err, fallback))
		}
	}
	return normalizeResourceTime(document.LastUpdated)
}

func normalizeResourceTime(value string) (string, error) {
	// Go accepts an optional fractional second immediately after seconds even
	// when the layout omits it, matching chrono's Rust parser used by v1.
	parsed, err := timeParseResource(value)
	if err != nil {
		return "", errors.New("资源版本时间无效")
	}
	return parsed, nil
}

func timeParseResource(value string) (string, error) {
	parsed, err := time.Parse("2006-01-02 15:04:05", value)
	if err != nil {
		return "", err
	}
	return parsed.Format("2006-01-02 15:04:05"), nil
}

func (u *updater) fetchResource(latest string, tx *transaction) (string, string, error) {
	// The official archive needs no REST tree lookup. A relay still
	// requires an independent, complete GitHub tree before activation.
	content, actual, err := u.fetchResourceAttempt(u.cfg.resourceArchiveURL, latest, nil, tx)
	if err == nil || u.cfg.proxyPrefix == "" || u.ctx.Err() != nil || errors.Is(err, errNoRelay) {
		return content, actual, err
	}
	u.log("GitHub 资源下载失败，尝试核验 CDN 备用包 · " + err.Error())
	var tree gitTree
	if treeErr := u.getJSON(u.cfg.resourceTreeURL, maxMetadata, true, &tree); treeErr != nil {
		return "", "", errors.Join(err, treeErr)
	}
	return u.fetchResourceAttempt(u.cfg.proxyPrefix+u.cfg.resourceRelayURL, latest, &tree, tx)
}

func (u *updater) fetchResourceAttempt(raw, latest string, tree *gitTree, tx *transaction) (string, string, error) {
	stage, err := u.stage("resources", tx)
	if err != nil {
		return "", "", err
	}
	archive := filepath.Join(stage, "resource.zip")
	if err := u.download(raw, archive, maxResourceZip, nil); err != nil {
		return "", "", err
	}
	u.log("正在解压游戏资源…")
	content := filepath.Join(stage, "content")
	if err := unpackArchive(u.ctx, archive, content, resourcePackage); err != nil {
		return "", "", err
	}
	if tree != nil {
		u.log("正在核对 GitHub 资源文件清单…")
		if err := u.verifyGitTree(content, *tree); err != nil {
			return "", "", err
		}
	}
	actual, err := localResourceVersion(content)
	if err != nil {
		return "", "", err
	}
	if actual < latest || !regularFile(filepath.Join(content, "resource", "item_index.json")) || !regularDirectory(filepath.Join(content, "resource", "tasks")) {
		return "", "", errors.New("资源包不完整或版本落后")
	}
	return content, actual, nil
}

func (u *updater) publishResource(content, version string) (func() error, error) {
	root, err := u.layerRoot("resources")
	if err != nil {
		return nil, err
	}
	if err := markManaged(content); err != nil {
		return nil, err
	}
	destination := filepath.Join(root, version)
	info, err := os.Lstat(destination)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(content, destination); err != nil {
			return nil, err
		}
		return func() error { return os.Rename(destination, content) }, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !managed(destination) {
		return nil, errors.New("同版本资源目录已存在但不是 MaaMac 管理的完整层")
	}
	actual, versionErr := localResourceVersion(destination)
	if versionErr != nil || actual != version || !regularFile(filepath.Join(destination, "resource", "item_index.json")) || !regularDirectory(filepath.Join(destination, "resource", "tasks")) {
		return nil, errors.New("同版本资源层已存在但内容不完整，未覆盖")
	}
	equal, err := u.treesEqual(content, destination)
	if err != nil {
		return nil, err
	}
	if !equal {
		return nil, errors.New("同版本资源层内容与新下载的官方资源不一致，未覆盖")
	}
	return nil, nil
}

type gitTree struct {
	Truncated *bool         `json:"truncated"`
	Items     []gitTreeItem `json:"tree"`
}

type gitTreeItem struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

func (u *updater) verifyGitTree(root string, tree gitTree) error {
	if tree.Truncated == nil || *tree.Truncated {
		return errors.New("GitHub 资源清单不完整")
	}
	expected := make(map[string]string)
	for _, item := range tree.Items {
		if !strings.HasPrefix(item.Path, "resource/") || item.Type == "tree" {
			continue
		}
		if !safeArchiveName(item.Path) || item.Type != "blob" || item.Mode != "100644" || len(item.SHA) != sha1.Size*2 || !isHex(item.SHA) {
			return errors.New("GitHub 资源清单包含异常文件")
		}
		if _, duplicate := expected[item.Path]; duplicate {
			return errors.New("GitHub 资源清单包含重复路径")
		}
		expected[item.Path] = strings.ToLower(item.SHA)
	}
	if len(expected) == 0 {
		return errors.New("GitHub 资源清单为空")
	}
	resourceRoot := filepath.Join(root, "resource")
	if !regularDirectory(resourceRoot) {
		return errors.New("资源包缺少 resource 目录")
	}
	err := filepath.WalkDir(resourceRoot, func(file string, entry fs.DirEntry, walkErr error) error {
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
			return errors.New("资源包包含符号链接")
		}
		if entry.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("资源包包含特殊文件")
		}
		relative, err := filepath.Rel(root, file)
		if err != nil || !filepath.IsLocal(relative) {
			return errors.New("资源文件路径无效")
		}
		key := filepath.ToSlash(relative)
		digest, ok := expected[key]
		if !ok {
			return errors.New("资源包包含清单外文件")
		}
		delete(expected, key)
		actual, err := gitBlobSHA1(u.ctx, file, info.Size())
		if err != nil {
			return err
		}
		if actual != digest {
			return errors.New("资源文件 Git 摘要不符")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(expected) != 0 {
		return errors.New("资源包缺少 GitHub 清单中的文件")
	}
	return nil
}

func gitBlobSHA1(ctx context.Context, path string, size int64) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha1.New()
	_, _ = fmt.Fprintf(hash, "blob %d%c", size, byte(0))
	if _, err := copyContext(ctx, hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

var otaFiles = []struct {
	remote string
	local  string
}{
	{"resource/tasks.json", "resource/tasks/tasks.json"},
	{"resource/global/YoStarEN/resource/tasks.json", "resource/global/YoStarEN/resource/tasks/tasks.json"},
	{"resource/global/YoStarJP/resource/tasks.json", "resource/global/YoStarJP/resource/tasks/tasks.json"},
	{"resource/global/YoStarKR/resource/tasks.json", "resource/global/YoStarKR/resource/tasks/tasks.json"},
	{"resource/global/txwy/resource/tasks.json", "resource/global/txwy/resource/tasks/tasks.json"},
	{"gui/StageActivityV2.json", "gui/StageActivityV2.json"},
}

func (u *updater) fetchOTA(tx *transaction) (string, string, error) {
	stage, err := u.stage("ota", tx)
	if err != nil {
		return "", "", err
	}
	content := filepath.Join(stage, "content")
	hash := sha256.New()
	for _, item := range otaFiles {
		if err := contextError(u.ctx); err != nil {
			return "", "", err
		}
		out := filepath.Join(content, filepath.FromSlash(item.local))
		if err := os.MkdirAll(filepath.Dir(out), 0700); err != nil {
			return "", "", err
		}
		if err := u.download(u.cfg.otaAPI+"/"+item.remote, out, 16<<20, nil); err != nil {
			return "", "", err
		}
		data, err := readBoundedRegularContext(u.ctx, out, 16<<20)
		if err != nil {
			return "", "", err
		}
		if decodeJSONObject(data) != nil {
			return "", "", errors.New("活动数据格式错误")
		}
		_, _ = hash.Write(data)
	}
	sum := hash.Sum(nil)
	id := strconv.FormatUint(binary.BigEndian.Uint64(sum[:8]), 10)
	return id, content, nil
}

func (u *updater) publishOTA(content, id string) (func() error, error) {
	root, err := u.layerRoot("ota")
	if err != nil {
		return nil, err
	}
	if err := markManaged(content); err != nil {
		return nil, err
	}
	destination := filepath.Join(root, id)
	info, err := os.Lstat(destination)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(content, destination); err != nil {
			return nil, err
		}
		return func() error { return os.Rename(destination, content) }, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !managed(destination) {
		return nil, errors.New("同摘要活动层已存在但不受 MaaMac 管理")
	}
	actual, err := otaID(u.ctx, destination)
	if err != nil || actual != id {
		return nil, errors.New("同摘要活动层已存在但内容不完整")
	}
	return nil, nil
}

func otaID(ctx context.Context, root string) (string, error) {
	hash := sha256.New()
	expected := make(map[string]bool, len(otaFiles))
	for _, item := range otaFiles {
		if err := contextError(ctx); err != nil {
			return "", err
		}
		expected[item.local] = true
		data, err := readBoundedRegularContext(ctx, filepath.Join(root, filepath.FromSlash(item.local)), 16<<20)
		if err != nil {
			return "", err
		}
		if decodeJSONObject(data) != nil {
			return "", errors.New("活动层内容无效")
		}
		_, _ = hash.Write(data)
	}
	if err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("活动层包含符号链接")
		}
		if entry.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("活动层包含特殊文件")
		}
		relative, err := filepath.Rel(root, file)
		if err != nil || !filepath.IsLocal(relative) {
			return errors.New("活动层路径无效")
		}
		relative = filepath.ToSlash(relative)
		if relative != ".maa-managed" && !expected[relative] {
			return errors.New("活动层包含清单外文件")
		}
		return nil
	}); err != nil {
		return "", err
	}
	sum := hash.Sum(nil)
	return strconv.FormatUint(binary.BigEndian.Uint64(sum[:8]), 10), nil
}
