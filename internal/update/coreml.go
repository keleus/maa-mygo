package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/keleus/maa-mygo/internal/store"
)

// The same five inputs, in the same order, as MaaCore's ResourceLoader and
// the pinned model converter. Later resource layers take precedence per file.
var modelWeights = [...]struct{ key, file, label string }{
	{"skill", "onnx/skill_ready_cls.onnx", "技能"},
	{"direction", "onnx/deploy_direction_cls.onnx", "朝向"},
	{"bars", "onnx/operators_det.onnx", "血条"},
	{"det", "PaddleOCR/det/inference.onnx", "文字检测"},
	{"rec", "PaddleOCR/rec/inference.onnx", "文字识别"},
}

type weight struct {
	Path   string `json:"path"`
	Digest string `json:"sha256"`
}

type localBuild struct {
	Commit   string            `json:"commit"`
	Version  string            `json:"version"`
	Official string            `json:"official"`
	Cache    string            `json:"cache"`
	Weights  map[string]weight `json:"weights"`
}

func (u *updater) effectiveWeights(rt store.Runtime) (map[string]weight, error) {
	layers, err := rt.Layers(u.home)
	if err != nil {
		return nil, err
	}
	weights := make(map[string]weight)
	for _, spec := range modelWeights {
	lookup:
		for i := len(layers) - 1; i >= 0; i-- {
			dir := filepath.Join(layers[i], "resource")
			for _, part := range strings.Split(filepath.Dir(spec.file), string(filepath.Separator)) {
				dir = filepath.Join(dir, part)
				if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
					continue lookup
				}
				if !regularDirectory(dir) {
					return nil, fmt.Errorf("%s模型目录无效", spec.label)
				}
			}
			path := filepath.Join(dir, filepath.Base(spec.file))
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 128<<20 {
				return nil, fmt.Errorf("%s模型权重无效", spec.label)
			}
			digest, err := fileSHA256(u.ctx, path)
			if err != nil {
				return nil, err
			}
			weights[spec.key] = weight{path, strings.TrimPrefix(digest, "sha256:")}
			break
		}
		if _, ok := weights[spec.key]; !ok {
			return nil, fmt.Errorf("缺少%s模型权重", spec.label)
		}
	}
	return weights, nil
}

func changedWeights(before, after map[string]weight) []string {
	var changed []string
	for _, spec := range modelWeights {
		if before[spec.key].Digest != after[spec.key].Digest {
			changed = append(changed, spec.label)
		}
	}
	return changed
}

func (u *updater) optimizeChangedWeights(before, after store.Runtime) error {
	// The installation is already committed. A timer can preempt the parent
	// update here, but a subsequent no-op refresh won't see this change again.
	reader := *u
	if u.queueCoreML != nil {
		reader.ctx = context.WithoutCancel(u.ctx)
	}
	var old map[string]weight
	if before.Core != "" && u.runtimeReady(before) {
		var err error
		old, err = reader.effectiveWeights(before)
		if err != nil {
			u.log("旧权重无法核对，跳过本机优化 · " + err.Error())
			return contextError(u.ctx)
		}
	}
	weights, err := reader.effectiveWeights(after)
	if err == nil {
		changed := changedWeights(old, weights)
		if len(changed) == 0 {
			u.log("模型权重未变化，跳过本机编译")
			return contextError(u.ctx)
		}
		if before.Core == "" {
			u.log("首次编译，尝试在本机优化…")
		} else {
			u.log("已更新" + strings.Join(changed, "、") + "权重，尝试在本机优化…")
		}
		if u.queueCoreML != nil {
			u.queueCoreML()
			return contextError(u.ctx)
		}
		err = u.run(actionBuildCoreML)
	}
	if err != nil {
		u.log("本机优化未完成，保留已验证的更新，未匹配的模型使用 ONNX · " + err.Error())
	}
	return contextError(u.ctx)
}

// Old installation manifests predate ci_commit. Resolve the installed run only,
// without silently moving the user to a different Alpha, branch or artifact.
func (u *updater) sourceCommit(rt store.Runtime) (string, error) {
	version := rt.OfficialCore()
	_, prefix, ok := cutLast(version, "-g")
	if !ok || len(prefix) < 7 || len(prefix) > 40 || !isHex(prefix) {
		return "", errors.New("当前 Alpha 缺少可核对的源码版本，请先更新官方核心")
	}
	if rt.CICommit != "" {
		if !strings.HasPrefix(rt.CICommit, prefix) {
			return "", errors.New("核心版本与内测源码提交不一致")
		}
		return rt.CICommit, nil
	}
	// Legacy installations predate ci_commit. Pin the exact successful
	// upstream push for the pre-migration Alpha, even when the API is down.
	// https://github.com/MaaAssistantArknights/MaaAssistantArknights/actions/runs/52319530823
	const legacyCommit = "1b82605302a9c041ea080f3e3093623d59b06de6"
	if rt.CIRun != nil && *rt.CIRun == 19806 && prefix == legacyCommit[:10] {
		return legacyCommit, nil
	}
	base := u.cfg.githubAPI + "/repos/" + upstreamRepository
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := u.getJSON(base+"/commits/"+prefix, maxMetadata, true, &commit); err != nil {
		return "", err
	}
	if len(commit.SHA) != 40 || !isHex(commit.SHA) || !strings.HasPrefix(commit.SHA, prefix) {
		return "", errors.New("无法核对已安装的内测提交")
	}
	var runs workflowRuns
	query := base + "/actions/workflows/ci.yml/runs?branch=" + alphaBranch + "&event=push&status=success&head_sha=" + commit.SHA
	if err := u.getJSON(query, maxMetadata, true, &runs); err != nil {
		return "", err
	}
	for _, run := range runs.Runs {
		if trustedRun(run) && run.HeadSHA == commit.SHA && run.RunNumber == *rt.CIRun {
			return run.HeadSHA, nil
		}
	}
	return "", errors.New("未找到与当前核心匹配的官方内测构建，请先更新 Alpha")
}

func (u *updater) buildCoreML(next *store.Runtime, tx *transaction) error {
	if next.CIRun == nil || !u.runtimeReady(*next) {
		return errors.New("本机优化需要先安装官方 Alpha 内测版")
	}
	official := cloneRuntime(*next)
	official.Core = next.OfficialCore()
	if strings.Contains(official.Core, "+") || !u.runtimeReady(official) {
		return errors.New("缺少匹配的官方通用版，请先安装官方 Alpha")
	}
	u.reportBuild("1/7 · 核对已安装的 Alpha、资源层和模型权重…", 0, 0)
	commit, err := u.sourceCommit(official)
	if err != nil {
		return err
	}
	weights, err := u.effectiveWeights(official)
	if err != nil {
		return err
	}
	// Use a distinct immutable runtime for each weight set. A rollback must
	// also restore the fingerprints that matched the previous resource layer.
	hash := sha256.New()
	fmt.Fprintln(hash, builderCommit, commit)
	// The embedded OCR extension can change independently of the pinned builder.
	for _, name := range localBuildFiles {
		data, err := localScripts.ReadFile("localbuilder/" + name)
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%s %x\n", name, sha256.Sum256(data))
	}
	for _, spec := range modelWeights {
		fmt.Fprintln(hash, weights[spec.key].Digest)
	}
	version := fmt.Sprintf("%s%s%x", official.Core, store.LocalCoreMLSuffix, hash.Sum(nil)[:12])
	stage, err := u.stage("runtime", tx)
	if err != nil {
		return err
	}
	job := localBuild{Commit: commit, Version: version, Official: filepath.Join(u.home, "runtime", official.Core),
		Cache: filepath.Join(u.home, "coreml-cache"), Weights: weights}
	if err := u.compileLocal(stage, job); err != nil {
		return err
	}
	if err := contextError(u.ctx); err != nil {
		return err
	}
	content := filepath.Join(stage, version)
	if !regularDirectory(content) || !regularFile(filepath.Join(content, "libMaaCore.dylib")) {
		return errors.New("本机编译未生成有效核心")
	}
	if err := u.verifyLocalBuild(stage, job); err != nil {
		return err
	}
	actual, err := localResourceVersion(content)
	if err != nil || actual != official.Base {
		return errors.New("本机编译结果的底包资源版本不符")
	}
	current, err := u.effectiveWeights(official)
	if err != nil {
		return err
	}
	if len(changedWeights(weights, current)) != 0 {
		return errors.New("编译期间模型权重发生变化，已跳过切换")
	}
	candidate := cloneRuntime(*next)
	candidate.Core = version
	candidate.CICommit = commit
	if err := candidate.Validate(); err != nil {
		return err
	}
	u.reportBuild("7/7 · 验证核心与当前资源，准备切换…", 0, 0)
	undo, err := u.publishCore(content, candidate, next.Core == candidate.Core)
	if err != nil {
		return err
	}
	tx.add(undo)
	*next = candidate
	return nil
}

type replayChecks map[string]struct {
	Hits     []int `json:"hits"`
	Failures []int `json:"failures"`
}

func (u *updater) verifyLocalBuild(stage string, job localBuild) error {
	data, err := readBoundedRegularContext(u.ctx, filepath.Join(stage, "verified.json"), 1<<20)
	if err != nil {
		return fmt.Errorf("缺少本机回放报告: %w", err)
	}
	var result struct {
		Version string            `json:"version"`
		Commit  string            `json:"commit"`
		Weights map[string]string `json:"weights"`
		Checks  replayChecks      `json:"checks"`
	}
	if json.Unmarshal(data, &result) != nil || result.Version != job.Version || result.Commit != job.Commit || len(result.Weights) != len(modelWeights) {
		return errors.New("本机回放版本与目标不一致")
	}
	for _, spec := range modelWeights {
		if result.Weights[spec.key] != job.Weights[spec.key].Digest ||
			!regularFile(filepath.Join(stage, job.Version, "resource", "mygo-coreml", spec.key+".mlmodelc", "coremldata.bin")) {
			return fmt.Errorf("%s模型与回放结果不一致", spec.label)
		}
	}
	return result.Checks.verify()
}

func (checks replayChecks) verify() error {
	// The pinned replay contains three skill crops, two directions and one
	// battle frame, three clocks, a Chinese page and two different short
	// crops. Repeating the original crop must not trigger more predictions.
	for _, want := range []struct {
		mode           string
		hits, failures []int
	}{
		{"onnx", []int{0, 0, 0, 0, 0}, []int{0, 0, 0, 0, 0}},
		{"native", []int{3, 2, 1, 1, 5}, []int{0, 0, 0, 0, 0}},
		{"overlay", []int{0, 2, 1, 1, 0}, []int{1, 0, 0, 0, 1}},
		{"missing", []int{0, 0, 0, 0, 0}, []int{1, 1, 1, 1, 1}},
	} {
		report := checks[want.mode]
		if !slices.Equal(report.Hits, want.hits) || !slices.Equal(report.Failures, want.failures) {
			return fmt.Errorf("识别后端验证未通过 · %s", want.mode)
		}
	}
	return nil
}
