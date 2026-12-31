package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/keleus/maa-mygo/internal/store"
)

// The same five inputs, in the same order, as MaaCore's ResourceLoader and
// the prebuilt Core ML r3 adapter. Later resource layers take precedence per file.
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
