package update

import (
	"archive/zip"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/keleus/maa-mygo/internal/store"
)

const adapterResource = "resource/mygo-r3/"

var officialLibraries = [...]string{"libMaaCore.dylib", "libMaaUtils.dylib", "libfastdeploy_ppocr.dylib", store.CoreMLAdapter}

func adapterFiles() []string {
	files := []string{store.CoreMLAdapter, "coreml-ort.dylib"}
	for _, name := range []string{"LICENSE", "SOURCE.md", "ORT-LICENSE", "ORT-ThirdPartyNotices.txt"} {
		files = append(files, adapterResource+name)
	}
	for _, spec := range modelWeights {
		files = append(files, adapterResource+spec.key+".onnx")
	}
	return files
}

type coreMLManifest struct {
	Format   int
	Kind     string
	Core     string
	Official string `json:"official_version"`
	Target   struct {
		Release, Commit string
		Upstream        struct {
			Tag, Commit string
			Artifact    uint64
		}
	}
	Builder                   struct{ Commit string }
	Full                      deltaFull
	Libraries, Weights, Files map[string]string
}

// Older installation manifests didn't store the artifact ID. Resolve it from
// the installed commit and run number, never from the newest release.
func (u *updater) installedArtifact(rt store.Runtime, commit string) (uint64, error) {
	if rt.CIArtifact != 0 {
		return rt.CIArtifact, nil
	}
	base := u.cfg.githubAPI + "/repos/" + upstreamRepository + "/actions"
	var runs workflowRuns
	if err := u.getJSON(base+"/workflows/ci.yml/runs?branch="+alphaBranch+"&event=push&status=success&head_sha="+commit, maxMetadata, true, &runs); err != nil {
		return 0, err
	}
	for _, run := range runs.Runs {
		if !trustedRun(run) || run.RunNumber != *rt.CIRun || run.HeadSHA != commit {
			continue
		}
		var artifacts artifactsResponse
		if err := u.getJSON(fmt.Sprintf("%s/runs/%d/artifacts", base, run.ID), maxMetadata, true, &artifacts); err != nil {
			return 0, err
		}
		b, err := u.parseBuild(run, artifacts, false)
		return b.id, err
	}
	return 0, errors.New("无法核对当前 Alpha 的官方附件，请更新 Alpha")
}

func (u *updater) coreMLAssets(tag, name string) (releaseAsset, releaseAsset, string, error) {
	var r githubRelease
	raw := u.cfg.githubAPI + "/repos/" + deltaRepository + "/releases/tags/" + tag
	if err := u.getJSON(raw, 1<<20, false, &r); err != nil {
		return releaseAsset{}, releaseAsset{}, "", fmt.Errorf("当前 Alpha 暂无可用的加速包或查询失败 · %w", err)
	}
	base := u.cfg.deltaBase + "/" + deltaRepository + "/releases/"
	if r.TagName != tag || r.HTMLURL != base+"tag/"+tag || r.Draft || !r.Prerelease || r.Author.Login != "github-actions[bot]" ||
		len(r.TargetCommit) != 40 || !isHex(r.TargetCommit) || len(r.Assets) != 2 {
		return releaseAsset{}, releaseAsset{}, "", errors.New("Core ML 发布来源不符")
	}
	assets := make(map[string]releaseAsset)
	for _, a := range r.Assets {
		url := base + "download/" + tag + "/" + a.Name
		if a.State != "uploaded" || a.BrowserDownloadURL != url || validateDigest(a.Digest) != nil || a.Size <= 0 || a.Size >= maxReleaseArchive {
			return releaseAsset{}, releaseAsset{}, "", errors.New("Core ML 发布附件无效")
		}
		assets[a.Name] = releaseAsset{url: url, size: a.Size, digest: a.Digest}
	}
	note, archive := assets["manifest.json"], assets[name]
	if note.size == 0 || note.size > 256<<10 || archive.size == 0 {
		return releaseAsset{}, releaseAsset{}, "", errors.New("Core ML 加速包或清单缺失")
	}
	return note, archive, r.TargetCommit, nil
}

func (u *updater) installCoreML(next *store.Runtime, tx *transaction) error {
	if os.Getenv("MAA_MYGO_DISABLE_COREML") == "1" {
		return errors.New("环境变量已禁用 Core ML，未安装加速包")
	}
	official := cloneRuntime(*next)
	official.Core = next.OfficialCore()
	if official.CIRun == nil || strings.Contains(official.Core, "+") || !u.runtimeReady(official) {
		return errors.New("请先安装官方 Alpha 内测版")
	}
	u.log(fmt.Sprintf("正在查询 Alpha #%d 的五模型 Core ML 加速包…", *official.CIRun))
	commit := official.CICommit
	// An Alpha built at an exact upstream tag may have no git-describe suffix.
	if commit == "" || strings.Contains(official.Core, "-g") {
		var err error
		commit, err = u.sourceCommit(official)
		if err != nil {
			return err
		}
	}
	id, err := u.installedArtifact(official, commit)
	if err != nil {
		return err
	}
	upstream := fmt.Sprintf("alpha-%d-%d", *official.CIRun, id)
	tag := "coreml-r3-" + upstream
	name := "MaaCore-" + tag + "-macos-arm64.zip"
	note, archive, builder, err := u.coreMLAssets(tag, name)
	if err != nil {
		return err
	}
	stage, err := u.stage("runtime", tx)
	if err != nil {
		return err
	}
	path := filepath.Join(stage, "manifest.json")
	if err = u.fetchVerified(note, path); err != nil {
		return err
	}
	data, err := readBoundedRegularContext(u.ctx, path, 256<<10)
	if err != nil {
		return err
	}
	var m coreMLManifest
	if err = decodeMetadata(data, &m); err != nil {
		return err
	}
	candidate := official
	candidate.Core += store.PrebuiltCoreMLSuffix
	candidate.CICommit, candidate.CIArtifact = commit, id
	if m.Format != 3 || m.Kind != "macos-arm64-ort-coreml" || m.Core != candidate.Core || m.Official != official.Core ||
		m.Target.Commit != commit || m.Target.Release != tag || m.Target.Upstream.Tag != upstream || m.Target.Upstream.Artifact != id ||
		m.Target.Upstream.Commit != commit || m.Builder.Commit != builder || len(m.Weights) != len(modelWeights) || len(m.Libraries) != len(officialLibraries) ||
		m.Full != (deltaFull{Name: name, Size: archive.size, Digest: archive.digest}) {
		return errors.New("Core ML 清单与官方 Alpha 或发布附件不匹配")
	}
	source := filepath.Join(u.home, "runtime", official.Core)
	if version, err := localResourceVersion(source); err != nil || version != official.Base {
		return errors.New("官方底包资源版本不符")
	}
	for _, name := range officialLibraries {
		if err := u.checkAdapterFile(source, name, m.Libraries[name]); err != nil {
			return err
		}
	}
	base := official
	base.Resource, base.OTA = "", ""
	weights, err := u.effectiveWeights(base)
	if err != nil {
		return err
	}
	for _, spec := range modelWeights {
		if weights[spec.key].Digest != m.Weights[spec.key] {
			return fmt.Errorf("%s模型与官方底包不符", spec.label)
		}
	}
	u.log(fmt.Sprintf("正在下载 Core ML 加速包（%.1f MiB）…", float64(archive.size)/(1<<20)))
	archivePath := filepath.Join(stage, "coreml.zip")
	if err = u.fetchVerified(archive, archivePath); err != nil {
		return err
	}
	content := filepath.Join(stage, "content")
	if err = u.stageAdapter(archivePath, source, content, m); err != nil {
		return err
	}
	active, err := u.effectiveWeights(official)
	if err != nil {
		return err
	}
	if changed := changedWeights(weights, active); len(changed) > 0 {
		u.log("资源层已覆盖" + strings.Join(changed, "、") + "，对应模型继续使用 ONNX")
	}
	u.log("正在验证五个 Core ML 模型，首次运行将由 macOS 编译并缓存…")
	undo, err := u.publishCore(content, candidate, next.Core == candidate.Core)
	if err != nil {
		return err
	}
	tx.add(undo)
	*next = candidate
	return nil
}

func (u *updater) checkAdapterFile(root, name, digest string) error {
	path := filepath.Join(root, name)
	if !regularFile(path) || len(digest) != 64 {
		return fmt.Errorf("Core ML 文件或摘要缺失 · %s", name)
	}
	got, err := fileSHA256(u.ctx, path)
	if err != nil {
		return err
	}
	if got != "sha256:"+digest {
		return fmt.Errorf("Core ML 文件校验失败 · %s", name)
	}
	return nil
}

// The release is an add-on. Only the two named libraries and the five graphs
// with their notices can enter the copy of the installed universal runtime.
func (u *updater) stageAdapter(archive, source, content string, m coreMLManifest) error {
	files := adapterFiles()
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) != len(files) || len(m.Files) != len(files) {
		return errors.New("Core ML 组件数量不符")
	}
	allowed := make(map[string]bool, len(files))
	for _, name := range files {
		allowed[m.Core+"/"+name] = true
	}
	for _, item := range z.File {
		if !allowed[item.Name] || !item.Mode().IsRegular() || item.UncompressedSize64 == 0 || item.UncompressedSize64 > 128<<20 {
			return fmt.Errorf("Core ML 组件条目无效 · %q", item.Name)
		}
		delete(allowed, item.Name)
	}
	addon := filepath.Join(filepath.Dir(content), "addon")
	if err := unpackArchive(u.ctx, archive, addon, corePackage); err != nil {
		return err
	}
	for _, name := range files {
		if err := u.checkAdapterFile(addon, name, m.Files[name]); err != nil {
			return err
		}
	}

	// APFS can clone the directory in one operation. Never hard-link writable
	// data or follow a symlink back into the official installation.
	if !cloneRuntimeTree(source, content) {
		if err := os.CopyFS(content, os.DirFS(source)); err != nil {
			return err
		}
	}
	if err := filepath.WalkDir(content, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return errors.New("官方核心副本包含符号链接或特殊文件")
		}
		if filepath.Dir(path) == content && strings.HasPrefix(d.Name(), "mygo-cache-") {
			return errors.New("官方核心目录包含加速缓存")
		}
		return contextError(u.ctx)
	}); err != nil {
		return err
	}
	if managed(content) {
		if err := os.Remove(filepath.Join(content, ".maa-managed")); err != nil {
			return err
		}
	}
	for _, name := range []string{"stock-ort.dylib", "coreml-ort.dylib", adapterResource} {
		if _, err := os.Lstat(filepath.Join(content, name)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("官方核心目录存在冲突文件 · %s", name)
		}
	}
	if err := os.Rename(filepath.Join(content, store.CoreMLAdapter), filepath.Join(content, "stock-ort.dylib")); err != nil {
		return err
	}
	for _, name := range []string{store.CoreMLAdapter, "coreml-ort.dylib", adapterResource} {
		if err := os.Rename(filepath.Join(addon, name), filepath.Join(content, name)); err != nil {
			return err
		}
	}
	return nil
}
