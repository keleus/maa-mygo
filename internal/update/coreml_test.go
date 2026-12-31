package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/store"
)

func TestWeightComparisonUsesLastLayerPerModel(t *testing.T) {
	home, rt := localSeed(t)
	u := updater{ctx: t.Context(), home: home}
	rt.Resource, rt.OTA = "2026-06-01 00:00:00", "222"
	skill := "skill_ready_cls.onnx"
	resource := filepath.Join(home, "resources", rt.Resource, "resource", "onnx")
	ota := filepath.Join(home, "ota", rt.OTA, "resource", "onnx")
	localFile(t, filepath.Join(resource, skill), "overridden")
	localFile(t, filepath.Join(resource, "operators_det.onnx"), "new bars")
	localFile(t, filepath.Join(ota, skill), "selected")
	first, err := u.effectiveWeights(rt)
	if err != nil || first["skill"].Path != filepath.Join(ota, skill) || filepath.Dir(first["bars"].Path) != resource {
		t.Fatal(first, err)
	}
	localFile(t, filepath.Join(resource, skill), "still hidden")
	second, err := u.effectiveWeights(rt)
	if err != nil || len(changedWeights(first, second)) != 0 {
		t.Fatal("a shadowed change should not register as changed", err)
	}
	rt.OTA = ""
	third, err := u.effectiveWeights(rt)
	if err != nil || strings.Join(changedWeights(second, third), ",") != "技能" {
		t.Fatal("removing an overlay should expose the underlying weight", err)
	}
}

func TestOCRWeightsUseIndependentOverrides(t *testing.T) {
	home, rt := localSeed(t)
	u := updater{ctx: t.Context(), home: home}
	baseline, err := u.effectiveWeights(rt)
	if err != nil {
		t.Fatal(err)
	}
	rt.Resource, rt.OTA = "2026-06-01 00:00:00", "222"
	resource := filepath.Join(home, "resources", rt.Resource, "resource", "PaddleOCR")
	ota := filepath.Join(home, "ota", rt.OTA, "resource", "PaddleOCR")
	localFile(t, filepath.Join(resource, "det", "inference.onnx"), "new detector")
	localFile(t, filepath.Join(ota, "rec", "inference.onnx"), "new recognizer")
	selected, err := u.effectiveWeights(rt)
	if err != nil || strings.Join(changedWeights(baseline, selected), ",") != "文字检测,文字识别" {
		t.Fatal(selected, err)
	}
	localFile(t, filepath.Join(resource, "rec", "inference.onnx"), "hidden")
	localFile(t, filepath.Join(ota, "det", "inference.onnx"), "det")
	next, err := u.effectiveWeights(rt)
	if err != nil || strings.Join(changedWeights(selected, next), ",") != "文字检测" {
		t.Fatal(next, err)
	}
	if err := os.Rename(ota, ota+"-real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ota+"-real", ota); err != nil {
		t.Fatal(err)
	}
	if _, err := u.effectiveWeights(rt); err == nil {
		t.Fatal("accepted linked OCR parent")
	}
}

func localSeed(t *testing.T) (string, store.Runtime) {
	t.Helper()
	home := t.TempDir()
	run := uint64(88)
	rt := store.Runtime{Core: "v2.0.0-7-gabcdef0123", CIRun: &run, CICommit: "abcdef0123" + strings.Repeat("1", 30), Base: "2026-01-01 00:00:00"}
	seedRuntime(t, home, rt, []byte("universal"))
	for _, spec := range modelWeights {
		localFile(t, filepath.Join(home, "runtime", rt.Core, "resource", spec.file), spec.key)
	}
	writeInstallation(t, home, store.Installation{Active: rt})
	return home, rt
}

func localFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
