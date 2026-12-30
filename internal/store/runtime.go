// Package store handles v1 settings, instance locking and runtime selection.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/keleus/maa-mygo/internal/jsondoc"
)

type Runtime struct {
	Core       string  `json:"core"`
	CIRun      *uint64 `json:"ci_run,omitempty"`
	CICommit   string  `json:"ci_commit,omitempty"`
	CIArtifact uint64  `json:"ci_artifact,omitempty"`
	Base       string  `json:"base"`
	Resource   string  `json:"resource"`
	OTA        string  `json:"ota"`
}

type Installation struct {
	Active      Runtime  `json:"active"`
	Previous    *Runtime `json:"previous"`
	CoreMLBuilt bool     `json:"coreml_built,omitempty"`
}

// Older clients only recorded the last two selected runtimes. Keep the
// successful first build across rollbacks and explicit switches to official.
func (s Installation) HasBuiltCoreML() bool {
	return s.CoreMLBuilt || s.Active.IsLocalCoreML() || s.Previous != nil && s.Previous.IsLocalCoreML()
}

// A downloaded runtime is independent of the optional local compiler.
func (rt Runtime) IsLocalCoreML() bool {
	return rt.CIRun != nil && strings.Contains(rt.Core, LocalCoreMLSuffix)
}

// Reject ambiguous or partially corrupt installation pointers. In particular,
// a duplicate ci_run must not silently change an Alpha into another channel.
func (rt *Runtime) UnmarshalJSON(data []byte) error {
	var next Runtime
	if err := jsondoc.Fields(data, map[string]any{
		"core": &next.Core, "ci_run": &next.CIRun, "ci_commit": &next.CICommit, "ci_artifact": &next.CIArtifact, "base": &next.Base,
		"resource": &next.Resource, "ota": &next.OTA,
	}, "core"); err != nil {
		return err
	}
	*rt = next
	return nil
}

func (s *Installation) UnmarshalJSON(data []byte) error {
	var next Installation
	if err := jsondoc.Fields(data, map[string]any{
		"active": &next.Active, "previous": &next.Previous, "coreml_built": &next.CoreMLBuilt,
	}, "active"); err != nil {
		return err
	}
	*s = next
	return nil
}

var ErrNoCore = errors.New("尚未安装 MaaCore，仍可编辑任务")

// Match the versioned directory names accepted by Rust, including the
// git-describe versions used by CI builds. No path component is user-chosen.
var coreVersion = regexp.MustCompile(`^v?(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
var layerVersion = regexp.MustCompile(`^[0-9 _:-]*$`)
var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

const PrebuiltCoreMLSuffix = "+mygo.coreml.3"
const LegacyCoreMLSuffix = "+mygo.coreml.2"
const CoreMLAdapter = "libonnxruntime.1.29.0.dylib"
const LocalCoreMLSuffix = "+mygo.coreml.local."

// OfficialCore identifies the immutable universal files used for Alpha deltas.
func (rt Runtime) OfficialCore() string {
	if rt.CIRun != nil {
		for _, suffix := range []string{PrebuiltCoreMLSuffix, LegacyCoreMLSuffix} {
			if base, ok := strings.CutSuffix(rt.Core, suffix); ok {
				return base
			}
		}
		if base, _, ok := strings.Cut(rt.Core, LocalCoreMLSuffix); ok {
			return base
		}
	}
	return rt.Core
}

func (rt Runtime) Validate() error {
	if rt.CIArtifact != 0 && rt.CIRun == nil {
		return errors.New("内测附件缺少构建编号")
	}
	if rt.CICommit != "" && (rt.CIRun == nil || !commitID.MatchString(rt.CICommit)) {
		return errors.New("安装清单中的内测源码提交无效")
	}
	parts := coreVersion.FindStringSubmatch(rt.Core)
	if parts == nil {
		return errors.New("安装清单中的核心版本无效")
	}
	plain, _, _ := strings.Cut(strings.TrimPrefix(rt.Core, "v"), "-")
	plain, _, _ = strings.Cut(plain, "+")
	for _, number := range strings.Split(plain, ".") {
		if _, err := strconv.ParseUint(number, 10, 64); err != nil {
			return errors.New("安装清单中的核心版本超出范围")
		}
	}
	for _, id := range strings.Split(parts[1], ".") {
		if len(id) > 1 && id[0] == '0' && strings.Trim(id, "0123456789") == "" {
			return errors.New("安装清单中的预发布版本无效")
		}
	}
	for _, name := range []string{rt.Base, rt.Resource, rt.OTA} {
		if !layerVersion.MatchString(name) {
			return errors.New("安装清单中的资源版本无效")
		}
	}
	return nil
}

func (rt Runtime) Label() string {
	if rt.CIRun != nil {
		if base := rt.OfficialCore(); base != rt.Core {
			if strings.HasSuffix(rt.Core, PrebuiltCoreMLSuffix) {
				return fmt.Sprintf("内测版 #%d · %s · Core ML r3", *rt.CIRun, base)
			}
			if strings.HasSuffix(rt.Core, LegacyCoreMLSuffix) {
				return fmt.Sprintf("内测版 #%d · %s · 预编译 Core ML", *rt.CIRun, base)
			}
			return fmt.Sprintf("内测版 #%d · %s · 本机 Core ML", *rt.CIRun, base)
		}
		return fmt.Sprintf("内测版 #%d · %s", *rt.CIRun, rt.Core)
	}
	if rt.Core == "" {
		return "未安装"
	}
	version, _, _ := strings.Cut(rt.Core, "+")
	if strings.Contains(version, "-") {
		return "公测版 · " + rt.Core
	}
	return "稳定版 · " + rt.Core
}

// ReadInstallation is independent of settings.core_channel and client version.
// Only explicit or scheduled maintenance applies channel preferences.
func ReadInstallation(home string) (Installation, error) {
	var state Installation
	data, err := ReadDocument(filepath.Join(home, "installation.json"), 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return state, ErrNoCore
	}
	if err != nil {
		return state, fmt.Errorf("读取安装清单失败，已保留原文件 · %w", err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return Installation{}, fmt.Errorf("安装清单损坏，已保留原文件 · %w", err)
	}
	if err := state.Active.Validate(); err != nil {
		return Installation{}, err
	}
	if state.Previous != nil {
		if err := state.Previous.Validate(); err != nil {
			return Installation{}, err
		}
	}
	return state, nil
}

// Layers returns exactly the selected paths, never the largest version found
// on disk. Check each path before passing it to the dynamic loader.
func (rt Runtime) Layers(home string) ([]string, error) {
	if err := rt.Validate(); err != nil {
		return nil, err
	}
	var out []string
	for _, part := range []struct{ dir, name string }{
		{"runtime", rt.Core}, {"resources", rt.Resource}, {"ota", rt.OTA},
	} {
		if part.name == "" {
			continue
		}
		parent := filepath.Join(home, part.dir)
		root := filepath.Join(parent, part.name)
		for _, path := range []string{parent, root, filepath.Join(root, "resource")} {
			if info, err := os.Lstat(path); err != nil || !info.IsDir() {
				return nil, fmt.Errorf("本地 %s 层不完整或为符号链接，已保留现有安装", part.dir)
			}
		}
		out = append(out, root)
	}
	if !regular(filepath.Join(out[0], "libMaaCore.dylib")) {
		return nil, errors.New("活动版本缺少 libMaaCore.dylib，未切换或下载其他核心")
	}
	return out, nil
}
