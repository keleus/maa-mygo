package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/store"
)

func TestLocalToolRequiresPinnedArchiveEvenOnCacheHit(t *testing.T) {
	t.Setenv("MAA_MAC_TEST", "1")
	stage, cache := t.TempDir(), t.TempDir()
	u := updater{ctx: t.Context()}
	const name = "builder.zip"
	path := filepath.Join(cache, name)
	const body = "trusted"
	asset := releaseAsset{size: int64(len(body)), digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))}
	check := func(wantOK bool) {
		t.Helper()
		got, err := u.cachedTool(stage, cache, name, asset)
		if (err == nil) != wantOK || (wantOK && got != path) {
			t.Fatalf("unexpected cached tool %q, %v", got, err)
		}
	}
	check(false)
	localFile(t, path, body)
	check(true)
	localFile(t, path, "changed")
	check(false)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	localFile(t, filepath.Join(cache, "other"), body)
	if err := os.Symlink("other", path); err != nil {
		t.Fatal(err)
	}
	check(false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	u.ctx = ctx
	if _, err := u.cachedTool(stage, cache, name, asset); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation was lost during tool verification", err)
	}
}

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
		t.Fatal("a shadowed change triggered a build", err)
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

func fakeBuild(t *testing.T, stage string, job localBuild) {
	t.Helper()
	path := filepath.Join(stage, job.Version)
	localFile(t, filepath.Join(path, "libMaaCore.dylib"), "arm64")
	localFile(t, filepath.Join(path, "resource", "version.json"), `{"last_updated":"2026-01-01 00:00:00"}`)
	weights := map[string]string{}
	for _, spec := range modelWeights {
		localFile(t, filepath.Join(path, "resource", "mygo-coreml", spec.key+".mlmodelc", "coremldata.bin"), "data")
		localFile(t, filepath.Join(path, "resource", spec.file), spec.key)
		weights[spec.key] = job.Weights[spec.key].Digest
	}
	checks := map[string]any{
		"onnx":    map[string][]int{"hits": {0, 0, 0, 0, 0}, "failures": {0, 0, 0, 0, 0}},
		"native":  map[string][]int{"hits": {3, 2, 1, 1, 5}, "failures": {0, 0, 0, 0, 0}},
		"overlay": map[string][]int{"hits": {0, 2, 1, 1, 0}, "failures": {1, 0, 0, 0, 1}},
		"missing": map[string][]int{"hits": {0, 0, 0, 0, 0}, "failures": {1, 1, 1, 1, 1}},
	}
	result, _ := json.Marshal(map[string]any{"version": job.Version, "commit": job.Commit, "checks": checks, "weights": weights})
	localFile(t, filepath.Join(stage, "verified.json"), string(result))
}

func TestResourceRefreshOnlyBuildsChangedEffectiveWeights(t *testing.T) {
	for _, mode := range []string{"queued", "queued-ocr", "queued-disabled", "queued-same", "queued-preempted", "disabled", "no-model", "same-bytes", "changed", "invalid-model", "compile-failed", "replay-failed", "probe-failed", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			fixture, server := newUpdateFixture(t)
			useFixtureConfig(t, server)
			home, rt := localSeed(t)
			// Exercise incremental updates independently of the first automatic build.
			writeInstallation(t, home, store.Installation{Active: rt, CoreMLBuilt: true})
			version := fixture.resourceVersion
			files := map[string][]byte{
				"base/resource/version.json":              []byte(fmt.Sprintf(`{"last_updated":%q}`, version)),
				"base/resource/item_index.json":           []byte("{}"),
				"base/resource/tasks/test.json":           []byte("{}"),
				"base/resource/onnx/skill_ready_cls.onnx": []byte("new"),
			}
			switch mode {
			case "queued-ocr":
				delete(files, "base/resource/onnx/skill_ready_cls.onnx")
				files["base/resource/PaddleOCR/rec/inference.onnx"] = []byte("new rec")
			case "no-model":
				delete(files, "base/resource/onnx/skill_ready_cls.onnx")
			case "same-bytes", "queued-same":
				files["base/resource/onnx/skill_ready_cls.onnx"] = []byte("skill")
			case "invalid-model":
				files["base/resource/onnx/skill_ready_cls.onnx"] = nil
			}
			fixture.resourceArchive = zipFixture(t, files)
			var calls int
			var lines []string
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			configForRun.localBuilder = func(_ context.Context, stage string, job localBuild) error {
				calls++
				if job.Commit != rt.CICommit || !strings.Contains(job.Weights["skill"].Path, "/resources/") || !strings.Contains(job.Weights["direction"].Path, "/runtime/") {
					t.Fatal(job)
				}
				if now, err := store.ReadInstallation(home); err != nil || now.Active.Resource != version {
					t.Fatal("update not committed before local build")
				}
				if mode == "compile-failed" {
					return errors.New("failed build")
				}
				fakeBuild(t, stage, job)
				if mode == "cancelled" {
					cancel()
				}
				if mode == "replay-failed" {
					localFile(t, filepath.Join(stage, "verified.json"), "{}")
				}
				return nil
			}
			if mode == "probe-failed" {
				probeRuntimeForRun = func(_ context.Context, _ string, next store.Runtime) error {
					if next.Core != rt.Core {
						return errors.New("probe failure")
					}
					return nil
				}
			}
			opts := Options{AutoCoreML: !strings.HasSuffix(mode, "disabled")}
			queued := 0
			if strings.HasPrefix(mode, "queued") {
				opts.QueueCoreML = func() {
					queued++
					if now, err := store.ReadInstallation(home); err != nil || now.Active.Resource != version {
						t.Fatal("queued before commit", now, err)
					}
				}
			}
			err := RunWithOptions(ctx, home, actionAutoResources, "alpha", opts, func(s string) {
				lines = append(lines, s)
				if mode == "queued-preempted" && strings.HasPrefix(s, "已就绪") {
					cancel()
				}
			})
			if mode == "cancelled" || mode == "queued-preempted" {
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			wantCalls := 1
			if opts.QueueCoreML != nil || mode == "disabled" || mode == "no-model" || mode == "same-bytes" || mode == "invalid-model" {
				wantCalls = 0
			}
			wantQueued := 0
			if mode == "queued" || mode == "queued-ocr" || mode == "queued-preempted" {
				wantQueued = 1
			}
			if queued != wantQueued {
				t.Fatalf("queued %d builds, want %d, log %v", queued, wantQueued, lines)
			}
			if calls != wantCalls {
				t.Fatalf("unexpected calls %d, log %v", calls, lines)
			}
			now, err := store.ReadInstallation(home)
			if err != nil || now.Active.OfficialCore() != rt.Core || now.Active.Resource != version || now.Active.OTA == "" || now.Previous == nil {
				t.Fatal(now, err)
			}
			if (mode == "changed") != (now.Active.Core != rt.Core) {
				t.Fatalf("incorrect activation: %+v / %v", now, lines)
			}
			if mode == "changed" {
				if err := RunWithOptions(ctx, home, actionOfficialCore, "alpha", opts, nil); err != nil {
					t.Fatal(err)
				}
				back, err := store.ReadInstallation(home)
				if err != nil || back.Active.Core != rt.Core || back.Active.Resource != version || calls != 1 {
					t.Fatal(back, err)
				}
				if err := RunWithOptions(ctx, home, actionRollback, "alpha", opts, nil); err != nil || calls != 1 {
					t.Fatal("rollback started a new build", err)
				}
			}
			entries, err := os.ReadDir(filepath.Join(home, "runtime"))
			if err != nil || mode != "changed" && len(entries) != 1 {
				t.Fatalf("left staging or failed core: %v %v", entries, err)
			}
		})
	}
}

func TestLocalBuildGuards(t *testing.T) {
	for _, mode := range []string{"stable", "commit-mismatch", "symlink", "wrong-result", "changed-while-building", "missing-model"} {
		t.Run(mode, func(t *testing.T) {
			_, server := newUpdateFixture(t)
			useFixtureConfig(t, server)
			home, rt := localSeed(t)
			if mode == "stable" {
				rt.CIRun = nil
				rt.CICommit = ""
			}
			if mode == "commit-mismatch" {
				rt.CICommit = strings.Repeat("a", 40)
			}
			writeInstallation(t, home, store.Installation{Active: rt})
			input := filepath.Join(home, "runtime", rt.Core, "resource", "onnx", "operators_det.onnx")
			if mode == "symlink" {
				if err := os.Remove(input); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("skill_ready_cls.onnx", input); err != nil {
					t.Fatal(err)
				}
			}
			called := false
			configForRun.localBuilder = func(_ context.Context, stage string, job localBuild) error {
				called = true
				fakeBuild(t, stage, job)
				switch mode {
				case "changed-while-building":
					localFile(t, input, "other")
				case "wrong-result":
					path := filepath.Join(stage, "verified.json")
					raw, _ := os.ReadFile(path)
					localFile(t, path, strings.Replace(string(raw), `"hits":[3,2,1,1,5]`, `"hits":[3,2,1,1,0]`, 1))
				case "missing-model":
					return os.Remove(filepath.Join(stage, job.Version, "resource", "mygo-coreml", "det.mlmodelc", "coremldata.bin"))
				}
				return nil
			}
			if err := Run(t.Context(), home, actionBuildCoreML, "alpha", nil); err == nil {
				t.Fatal("accepted invalid candidate")
			}
			now, err := store.ReadInstallation(home)
			if err != nil || !runtimeEqual(now.Active, rt) || now.Previous != nil {
				t.Fatal(now, err)
			}
			if called != (mode == "changed-while-building" || mode == "wrong-result" || mode == "missing-model") {
				t.Fatal("unexpected builder call", called)
			}
		})
	}
}
