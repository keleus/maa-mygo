package update

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/keleus/maa-mygo/internal/store"
)

var coreMLReplayTag = regexp.MustCompile(`^coreml-r2-alpha-[1-9][0-9]*-[1-9][0-9]*$`)

// Only r2 carries the five verified models. Never substitute a different
// upstream run, an older three-model build or source compilation.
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
	Builder struct{ Commit string }
	Full    deltaFull
	Models  map[string]struct {
		ONNX  string
		Files map[string]string
	}
	Checks       replayChecks
	ReplayFrom   string `json:"replay_from"`
	NativeInputs string `json:"native_inputs"`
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
		return releaseAsset{}, releaseAsset{}, "", fmt.Errorf("当前 Alpha 暂无可用的预编译包或查询失败 · %w", err)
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
		return releaseAsset{}, releaseAsset{}, "", errors.New("Core ML 预编译包或清单缺失")
	}
	return note, archive, r.TargetCommit, nil
}

func (u *updater) installCoreML(next *store.Runtime, tx *transaction) error {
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
	tag := "coreml-r2-" + upstream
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
	if m.Format != 1 || m.Kind != "macos-arm64-coreml" || m.Core != candidate.Core || m.Official != official.Core ||
		m.Target.Commit != commit || m.Target.Release != tag || m.Target.Upstream.Tag != upstream || m.Target.Upstream.Artifact != id ||
		m.Target.Upstream.Commit != commit || m.Builder.Commit != builder || len(m.Models) != len(modelWeights) ||
		m.Full != (deltaFull{Name: name, Size: archive.size, Digest: archive.digest}) {
		return errors.New("Core ML 清单与官方 Alpha 或发布附件不匹配")
	}
	if !coreMLReplayTag.MatchString(m.ReplayFrom) || len(m.NativeInputs) != 64 || !isHex(m.NativeInputs) {
		return errors.New("Core ML 原生回放来源或输入摘要无效")
	}
	if err = m.Checks.verify(); err != nil {
		return err
	}
	if m.ReplayFrom != tag {
		u.log("本次由 Ubuntu 更新资源，原生组件与回放来自 " + m.ReplayFrom)
	}
	base := official
	base.Resource, base.OTA = "", ""
	weights, err := u.effectiveWeights(base)
	if err != nil {
		return err
	}
	for _, spec := range modelWeights {
		model := m.Models[spec.key]
		if weights[spec.key].Digest != model.ONNX || model.Files["coremldata.bin"] == "" {
			return fmt.Errorf("%s模型与官方底包不符", spec.label)
		}
	}
	u.log(fmt.Sprintf("正在下载预编译 Core ML 加速包（%.1f MiB）…", float64(archive.size)/(1<<20)))
	zip := filepath.Join(stage, "coreml.zip")
	if err = u.fetchVerified(archive, zip); err != nil {
		return err
	}
	content := filepath.Join(stage, "content")
	if err = unpackArchive(u.ctx, zip, content, corePackage); err != nil {
		return err
	}
	if val, err := localResourceVersion(content); err != nil || val != official.Base || !regularFile(filepath.Join(content, "libMaaCore.dylib")) {
		return errors.New("预编译核心或底包资源版本不符")
	}
	for _, spec := range modelWeights {
		model := m.Models[spec.key]
		file := filepath.Join(content, "resource", spec.file)
		digest, err := fileSHA256(u.ctx, file)
		if err != nil {
			return err
		}
		if digest != "sha256:"+model.ONNX {
			return fmt.Errorf("预编译包缺少匹配的%s原始权重", spec.label)
		}
		for part, want := range model.Files {
			if !safeArchiveName(part) {
				return errors.New("编译模型文件路径无效")
			}
			path := filepath.Join(content, "resource", "mygo-coreml", spec.key+".mlmodelc", part)
			got, err := fileSHA256(u.ctx, path)
			if err != nil {
				return err
			}
			if got != "sha256:"+want {
				return fmt.Errorf("%s编译模型校验失败", spec.label)
			}
		}
	}
	active, err := u.effectiveWeights(official)
	if err != nil {
		return err
	}
	if changed := changedWeights(weights, active); len(changed) > 0 {
		u.log("资源层已覆盖" + strings.Join(changed, "、") + "，对应模型继续使用 ONNX")
	}
	undo, err := u.publishCore(content, candidate, next.Core == candidate.Core)
	if err != nil {
		return err
	}
	tx.add(undo)
	*next = candidate
	return nil
}
