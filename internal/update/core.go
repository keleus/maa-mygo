package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

func (u *updater) updateCore(next *store.Runtime, automatic bool, tx *transaction) error {
	if err := contextError(u.ctx); err != nil {
		return err
	}
	u.log("正在查询 MaaCore " + channelLabel(u.channel) + "…")
	candidate, err := u.resolveCandidate(*next)
	if err != nil {
		return err
	}
	if automatic && candidate.backup {
		return errors.New("GitHub 实时查询暂不可用，已跳过自动更新；可手动安装已核验的备用构建")
	}
	if u.coreReady(*next) {
		applicable, err := candidate.applicable(*next, u.channel)
		if err != nil {
			return err
		}
		if !applicable {
			u.log("核心已是最新 · " + candidate.description())
			return nil
		}
	}

	stage, err := u.stage("runtime", tx)
	if err != nil {
		return err
	}
	u.log("正在下载" + channelLabel(u.channel) + " · " + candidate.description())
	version, run, archive, err := u.fetchCandidate(candidate, *next, stage)
	if err != nil {
		return err
	}
	if err := contextError(u.ctx); err != nil {
		return err
	}
	u.log("SHA-256 校验通过，正在解压…")
	content := filepath.Join(stage, "content")
	if err := unpackArchive(u.ctx, archive, content, corePackage); err != nil {
		return err
	}
	if !regularFile(filepath.Join(content, "libMaaCore.dylib")) {
		return errors.New("运行库缺少 libMaaCore.dylib")
	}
	base, err := localResourceVersion(content)
	if err != nil {
		return fmt.Errorf("运行库内置资源版本无效: %w", err)
	}
	candidateRuntime := cloneRuntime(*next)
	candidateRuntime.Core = version
	candidateRuntime.CIRun = run
	candidateRuntime.CICommit = ""
	candidateRuntime.CIArtifact = 0
	if candidate.build != nil {
		candidateRuntime.CICommit = candidate.build.commit
		candidateRuntime.CIArtifact = candidate.build.id
	}
	candidateRuntime.Base = base
	if candidateRuntime.Resource <= candidateRuntime.Base {
		candidateRuntime.Resource = ""
	}
	if err := candidateRuntime.Validate(); err != nil {
		return err
	}
	undo, err := u.publishCore(content, candidateRuntime, next.Core == candidateRuntime.Core)
	if err != nil {
		return err
	}
	tx.add(undo)
	*next = candidateRuntime
	return nil
}

func (u *updater) publishCore(content string, next store.Runtime, wasActive bool) (func() error, error) {
	root, err := u.layerRoot("runtime")
	if err != nil {
		return nil, err
	}
	destination := filepath.Join(root, next.Core)
	if err := markManaged(content); err != nil {
		return nil, err
	}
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
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("核心版本目录无效或为符号链接")
	}
	if regularFile(filepath.Join(destination, "libMaaCore.dylib")) {
		actual, versionErr := localResourceVersion(destination)
		equal, compareErr := u.treesEqual(content, destination)
		if compareErr != nil && (managed(destination) || wasActive) {
			return nil, compareErr
		}
		if versionErr == nil && actual == next.Base && equal && (managed(destination) || wasActive) {
			// A prior interrupted run may already have published these exact
			// immutable bytes.  The later process probe still verifies the layer.
			return nil, nil
		}
	}
	empty, emptyErr := directoryEmpty(destination)
	if emptyErr != nil {
		return nil, emptyErr
	}
	if !managed(destination) && !empty {
		return nil, errors.New("已有非 MaaMac 管理的核心目录，未覆盖")
	}
	if err := exchangeDirectories(content, destination); err != nil {
		return nil, fmt.Errorf("无法原子替换不完整的核心目录: %w", err)
	}
	return func() error { return exchangeDirectories(content, destination) }, nil
}

func localResourceVersion(root string) (string, error) {
	data, err := readBoundedRegular(filepath.Join(root, "resource", "version.json"), 1<<20)
	if err != nil {
		return "", err
	}
	var document struct {
		LastUpdated string `json:"last_updated"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return "", err
	}
	parsed, err := time.Parse("2006-01-02 15:04:05", document.LastUpdated)
	if err != nil {
		return "", errors.New("缺少有效的资源更新时间")
	}
	return parsed.Format("2006-01-02 15:04:05"), nil
}
