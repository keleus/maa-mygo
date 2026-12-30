//go:build maacore_integration

package maacore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/keleus/maa-mygo/internal/store"
)

// Each region runs in its own process because MaaCore owns global models.
// Exercise the normal resource overlays and reject silent ABI fallback.
func TestRecognitionRegion(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "recognition-region" {
		t.Skip("use scripts/bench-recognition.py --regions")
	}
	cfg := isolatedCoreConfig(t, "offline")
	cfg.Device["client"] = os.Getenv("MYGO_BENCH_REGION")
	cfg.Device["gpu"] = os.Getenv("MYGO_BENCH_WEBGPU") == "1"
	png, err := os.ReadFile("region.png")
	if err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	core, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	if strings.HasSuffix(cfg.Version, "-mygo-perf") || (strings.Contains(cfg.Version, "+mygo.coreml.") && !strings.HasSuffix(cfg.Version, store.PrebuiltCoreMLSuffix)) {
		core.api.evalOCR = func() (ocrFunc, error) {
			t.Fatal("expected in-memory recognition")
			return nil, nil
		}
	} else {
		core.api.frameOCR = nil
	}
	words, err := core.EvalOCR(t.Context(), png)
	if err != nil || len(words) == 0 {
		t.Fatalf("region %v: empty or failed OCR: %v", cfg.Device["client"], err)
	}
	data, err := json.Marshal(words)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("region.json", data, 0600); err != nil {
		t.Fatal(err)
	}
}

// Replay real task rules via the private, non-forwarding ADB fixture. Pin the
// result of each task, the actual crop and the decision to select a tile.
func TestRecognitionRules(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "recognition-rules" {
		t.Skip("use scripts/bench-recognition.py --rules --samples")
	}
	cfg := isolatedCoreConfig(t, "fixture")
	cfg.Device["gpu"] = os.Getenv("MYGO_BENCH_WEBGPU") == "1"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		frame, task, template string
		want                  bool
	}{
		{"staff", "InfrastStationedInfo", "", true},
		{"staff", "InfrastEnterOperList", "", true},
		{"base-b", "InfrastTradeMini", "PureColorTradeMini.png", true},
		{"base-b", "InfrastPowerMini", "PureColorPowerMini.png", true},
		{"base-b", "InfrastMfgMini", "PureColorMfgMini.png", true},
		{"stage", "StartButton1", "", true},
		{"or-a", "BattleOfficiallyBegin", "BattleOfficiallyBegin.png", true},
		{"or-a", "BattleKillsFlag", "BattleKillsFlag.png", true},
		{"base-a", "BattleOfficiallyBegin", "BattleOfficiallyBegin.png", false},
		{"or-b", "InfrastStationedInfo", "", false},
	}
	tasks := map[string]any{"ProbeMiss": map[string]any{"algorithm": "JustReturn", "action": "DoNothing"}}
	adapter := os.Getenv("MYGO_BENCH_ORT") == "1"
	if adapter {
		for name, roi := range map[string][]int{"ProbePage": {0, 0, 1280, 720}, "ProbeLine": {73, 45, 152, 54}} {
			tasks[name] = map[string]any{"algorithm": "OcrDetect", "action": "DoNothing",
				"roi": roi, "text": []string{"开始行动"}, "withoutDet": name == "ProbeLine", "cache": false}
		}
	}
	for _, tc := range cases {
		rule := map[string]any{"baseTask": tc.task, "action": "DoNothing", "cache": false,
			"preDelay": 0, "postDelay": 0, "next": []string{}, "sub": []string{},
			"onErrorNext": []string{}, "exceededNext": []string{}}
		if tc.template != "" {
			rule["template"] = tc.template
		}
		tasks["Probe"+tc.task] = rule
	}
	layer := filepath.Join(cfg.Home, "read-only-rules")
	dir := filepath.Join(layer, "resource", "tasks")
	check(os.MkdirAll(dir, 0700))
	data, err := json.Marshal(tasks)
	check(err)
	check(os.WriteFile(filepath.Join(dir, "tasks.json"), data, 0600))
	cfg.Layers = append(cfg.Layers, layer)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	core, err := Open(cfg)
	check(err)
	defer core.Close()
	check(core.Connect())
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	frame := func(name string) {
		png, err := os.ReadFile(filepath.Join("frames", name+".png"))
		check(err)
		check(os.WriteFile("fixture.png", png, 0600))
	}
	run := func(chain string, params ...map[string]any) string {
		t.Helper()
		for _, p := range params {
			_, err := core.Append(chain, p)
			check(err)
		}
		check(core.Start())
		remaining := len(params)
		var hit string
		for {
			event, err := core.Next(ctx)
			check(err)
			switch event.Code {
			case 0, 1, 10000, 10004, 20000:
				t.Fatalf("%s failed: %+v", chain, event)
			case 20002:
				d, _ := event.Data["details"].(map[string]any)
				if name, _ := d["task"].(string); strings.HasPrefix(name, "Probe") {
					if hit != "" {
						t.Fatalf("multiple probe decisions: %s, %s", hit, name)
					}
					hit = name
				}
			case 10002:
				if event.Data["taskchain"] != chain {
					t.Fatalf("wrong task %v", event)
				}
				remaining--
			case 3:
				if remaining != 0 {
					t.Fatalf("%s: expected %d more completions", chain, remaining)
				}
				for core.Running() {
					select {
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-time.After(10 * time.Millisecond):
					}
				}
				return hit
			}
		}
	}
	for _, tc := range cases {
		frame(tc.frame)
		name := "Probe" + tc.task
		got := run("Custom", map[string]any{"task_names": []string{name, "ProbeMiss"}})
		if (tc.want && got != name) || (!tc.want && got != "ProbeMiss") {
			t.Fatalf("%s/%s: unexpected decision %s", tc.frame, tc.task, got)
		}
	}
	t.Logf("rules %d read-only decisions passed", len(cases))

	// Only numeric taps for the private fixture are intercepted from this
	// point on. An empty tile must never request a tap.
	check(os.WriteFile(".record-skill-taps", nil, 0600))
	var count func(int32, int32) uint64
	if adapter || os.Getenv("MYGO_BENCH_NATIVE_SKILL") == "1" {
		libName, symbol := "libMaaCore.dylib", "MaaMyGOModelCountV1"
		if adapter {
			libName, symbol = store.CoreMLAdapter, "ReplayCount"
			if os.Getenv("MYGO_BENCH_ORT_R3") == "1" {
				symbol = "MaaMyGOOrtCountV3"
			}
		}
		lib, err := purego.Dlopen(filepath.Join(cfg.Layers[0], libName), purego.RTLD_NOW|purego.RTLD_LOCAL)
		check(err)
		ptr, err := purego.Dlsym(lib, symbol)
		check(err)
		purego.RegisterFunc(&count, ptr)
		defer purego.Dlclose(lib)
	}
	if adapter {
		frame("client-cn")
		for index, name := range []string{"ProbePage", "ProbeLine"} {
			model := int32(index + 3)
			before := count(model, 0)
			hit := run("Custom", map[string]any{"task_names": []string{name, "ProbeMiss"}})
			if hit != name || count(model, 0) <= before || count(model, 2) != 0 {
				t.Fatalf("adapter OCR %s: hit %q, calls %d -> %d", name, hit, before, count(model, 0))
			}
			t.Logf("rules %s: Core ML calls %d -> %d", name, before, count(model, 0))
		}
	}
	scores := regexp.MustCompile(`_([0-9]+)_([0-9]+)\(c[0-9.]+\)\(n[0-9.]+\)\(y([0-9.]+)\)`)
	for _, tc := range []struct {
		stage, shot string
		tile        [2]int
		ready       bool
	}{
		{"OR-1", "or-a", [2]int{3, 5}, true},
		{"OR-1", "or-a", [2]int{5, 5}, false},
		{"EP-1", "ep-b", [2]int{4, 5}, true},
	} {
		frame(tc.shot)
		check(os.WriteFile("intercepted-taps", nil, 0600))
		var before uint64
		if count != nil {
			before = count(0, 0)
		}
		run("SingleStep", map[string]any{"type": "copilot", "subtype": "stage", "details": map[string]any{"stage_name": tc.stage}},
			map[string]any{"type": "copilot", "subtype": "action", "details": map[string]any{"actions": []any{map[string]any{
				"type": "SkillUsage", "location": tc.tile, "skill_usage": 1, "post_delay": 350,
			}}}})
		if count != nil && (count(0, 0) <= before || count(0, 1) != 0) {
			t.Fatalf("Core ML was not used for %v", tc)
		}
		debug := filepath.Join("core-data", "debug", "skill_ready")
		files, err := filepath.Glob(filepath.Join(debug, "*", "*.png"))
		check(err)
		if len(files) == 0 {
			t.Fatalf("no native classifier output for %v", tc)
		}
		taps, err := os.ReadFile("intercepted-taps")
		check(err)
		if (len(taps) > 0) != tc.ready {
			t.Fatalf("unexpected tap decision %v %q", tc, taps)
		}
		for _, file := range files {
			m := scores.FindStringSubmatch(filepath.Base(file))
			ready := filepath.Base(filepath.Dir(file)) == "y"
			if m == nil || ready != tc.ready || (ready && !strings.HasPrefix(string(taps), "-s fixture shell input tap "+m[1]+" "+m[2]+"\n")) {
				t.Fatalf("wrong native skill output for %v: %s %q", tc, file, taps)
			}
			t.Logf("rules %s %v ready score %s, select tile %v", tc.stage, tc.tile, m[3], ready)
		}
		check(os.Rename(debug, filepath.Join(cfg.Home, tc.stage+"-"+scores.FindStringSubmatch(filepath.Base(files[0]))[1])))
	}
}
