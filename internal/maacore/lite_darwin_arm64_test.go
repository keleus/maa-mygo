//go:build maacore_integration

package maacore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// The benchmark starts a new process per runtime. OCR uses the raw synchronous
// ABI so neither Vision nor another task can fill in missing results.
func TestCoreLiteRecognition(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "lite" {
		t.Skip("run scripts/bench-core-lite.py")
	}
	cfg := isolatedCoreConfig(t, "fixture")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	type probe struct {
		Frame string
		Task  string
	}
	var probes []probe
	data, err := os.ReadFile("probes.json")
	check(err)
	check(json.Unmarshal(data, &probes))
	if len(probes) == 0 {
		t.Fatal("no recognition probes")
	}
	overlay := filepath.Join(cfg.Home, "probe-layer")
	dir := filepath.Join(overlay, "resource", "tasks")
	check(os.MkdirAll(dir, 0700))
	tasks := map[string]any{"LiteMiss": map[string]any{"algorithm": "JustReturn", "action": "DoNothing"}}
	for _, p := range probes {
		// Inherited tasks can normally tap a button and continue to another
		// screen. Only their recognizers are allowed through this overlay.
		task := map[string]any{"baseTask": p.Task, "action": "DoNothing", "cache": false,
			"preDelay": 0, "postDelay": 0, "next": []string{}, "sub": []string{},
			"onErrorNext": []string{}, "exceededNext": []string{}}
		// baseTask derives a new default template from the alias's name.
		// Preserve the actual image name for every template-based recognizer.
		switch p.Task {
		case "BattleOfficiallyBegin", "BattleKillsFlag":
			task["template"] = p.Task + ".png"
		case "InfrastEnteredFlag":
			task["template"] = "InfrastOverview.png"
		case "InfrastDorm", "InfrastDormMini":
			task["template"] = strings.TrimPrefix(p.Task, "Infrast") + ".png"
		case "InfrastMfgMini", "InfrastTradeMini", "InfrastPowerMini":
			task["template"] = "PureColor" + strings.TrimPrefix(p.Task, "Infrast") + ".png"
		case "StartButton2":
			task["template"] = []string{"StartButton2.png", "StartButton2Adverse.png"}
		case "InfrastEnterOperList", "InfrastStationedInfo", "StartButton1":
		default:
			t.Fatalf("unsupported probe %q", p.Task)
		}
		tasks["Lite"+p.Task] = task
	}
	data, err = json.Marshal(tasks)
	check(err)
	check(os.WriteFile(filepath.Join(dir, "tasks.json"), data, 0600))
	cfg.Layers = append(cfg.Layers, overlay)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	core, err := Open(cfg)
	check(err)
	defer core.Close()
	t.Logf("MaaCore %s", core.Version())

	evalLiteCases(t, core)
	check(core.Connect())
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	var decisions []string
	for _, p := range probes {
		if !filepath.IsLocal(p.Frame) || filepath.Base(p.Frame) != p.Frame {
			t.Fatalf("invalid frame %q", p.Frame)
		}
		png, err := os.ReadFile(filepath.Join("frames", p.Frame+".png"))
		check(err)
		check(os.WriteFile("fixture.png", png, 0600))
		name := "Lite" + p.Task
		choices := []string{name, "LiteMiss"}
		if p.Task == "InfrastDormMini" {
			// The native analyzer considers both zoom levels. Exercise both
			// templates before reporting a miss on a public overview.
			choices = []string{"LiteInfrastDorm", name, "LiteMiss"}
		}
		_, err = core.Append("Custom", map[string]any{"task_names": choices})
		check(err)
		matched := runLiteChain(t, ctx, core, "Custom", 1)
		if len(matched) != 1 || !slices.Contains(choices, matched[0]) {
			t.Fatalf("%s / %s: unexpected match %v", p.Frame, p.Task, matched)
		}
		decisions = append(decisions, matched[0])
	}
	data, err = json.Marshal(decisions)
	check(err)
	check(os.WriteFile("decisions.json", data, 0600))
	t.Logf("checked %d read-only Custom decisions", len(probes))
	if os.Getenv("MAA_LITE_REPLAY") != "1" {
		return
	}

	// Time the same single-image path as the client. The compatibility
	// batch above amortizes model setup and is not a per-image benchmark.
	for _, frame := range []string{"staff", "or-a"} {
		png, err := os.ReadFile(filepath.Join("frames", frame+".png"))
		check(err)
		var elapsed []time.Duration
		for range 5 {
			start := time.Now()
			words, err := core.EvalOCR(ctx, png)
			elapsed = append(elapsed, time.Since(start))
			check(err)
			if len(words) == 0 {
				t.Fatalf("empty OCR result for %s", frame)
			}
		}
		slices.Sort(elapsed)
		t.Logf("EvalOCR %s median %d ms", frame, elapsed[2].Milliseconds())
	}

	// Replay real map geometry and the native classifier. A static frame
	// cannot open the skill panel. The fixture records tap requests locally.
	check(os.WriteFile(".record-skill-taps", nil, 0600))
	for _, replay := range []struct {
		id, frame, stage string
		tile             [2]int
	}{
		{"or-ready", "or-a", "OR-1", [2]int{3, 5}},
		{"or-empty", "or-a", "OR-1", [2]int{5, 5}},
		{"ep-ready", "ep-b", "EP-1", [2]int{4, 5}},
	} {
		png, err := os.ReadFile(filepath.Join("frames", replay.frame+".png"))
		check(err)
		check(os.WriteFile("fixture.png", png, 0600))
		check(os.WriteFile("intercepted-taps", nil, 0600))
		_, err = core.Append("SingleStep", map[string]any{"type": "copilot", "subtype": "stage",
			"details": map[string]any{"stage_name": replay.stage}})
		check(err)
		_, err = core.Append("SingleStep", map[string]any{"type": "copilot", "subtype": "action",
			"details": map[string]any{"actions": []any{map[string]any{
				"type": "SkillUsage", "location": replay.tile, "skill_usage": 1, "post_delay": 350,
			}}}})
		check(err)
		runLiteChain(t, ctx, core, "SingleStep", 2)
		out := "native-" + replay.id
		check(os.Rename(filepath.Join("core-data", "debug", "skill_ready"), out))
		check(os.Rename("intercepted-taps", filepath.Join(out, "taps")))
	}
}

func runLiteChain(t *testing.T, ctx context.Context, core *Core, chain string, count int) []string {
	t.Helper()
	if err := core.Start(); err != nil {
		t.Fatal(err)
	}
	var matched []string
	for {
		event, err := core.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		switch event.Code {
		case 0, 1, 10000, 10004, 20000:
			t.Fatalf("%s failed: %+v", chain, event)
		case 20002:
			details, _ := event.Data["details"].(map[string]any)
			if task, _ := details["task"].(string); strings.HasPrefix(task, "Lite") {
				matched = append(matched, task)
			}
		case 10002:
			if event.Data["taskchain"] != chain {
				t.Fatalf("unexpected chain: %+v", event)
			}
			count--
		case 3:
			if count != 0 {
				t.Fatalf("missing %s completion", chain)
			}
			for core.Running() {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(10 * time.Millisecond):
				}
			}
			return matched
		}
	}
}

// Runtime layers are optional in normal use. For a regional test the
// selected pack must actually be present, even if MaaCore can load without it.
func TestCoreLiteRegion(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "lite-region" {
		t.Skip("run scripts/bench-core-lite.py --regions")
	}
	cfg := isolatedCoreConfig(t, "fixture")
	client := os.Getenv("MAA_LITE_REGION")
	if !slices.Contains([]string{"YoStarEN", "YoStarJP", "YoStarKR", "txwy"}, client) {
		t.Fatalf("unexpected region %q", client)
	}
	path := filepath.Join(cfg.Layers[0], "resource", "global", client, "resource")
	if fi, err := os.Lstat(path); err != nil || !fi.IsDir() {
		t.Fatalf("missing region %q", client)
	}
	cfg.Device["client"] = client
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	core, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	evalLiteCases(t, core)
}

func evalLiteCases(t *testing.T, core *Core) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	request, err := os.ReadFile("ocr-request.json")
	check(err)
	fn, err := core.api.evalOCR()
	check(err)
	q, token := registerInbox()
	defer sinks.Delete(token)
	if fn(string(request), core.api.callback, token) == 0 || q.overflowed() {
		t.Fatal("AsstEvalOcr failed")
	}
	var events []json.RawMessage
	for len(q.events) > 0 {
		e := <-q.events
		if e.code == 20003 {
			events = append(events, e.data)
		}
	}
	data, err := json.Marshal(events)
	check(err)
	check(os.WriteFile("ocr-results.json", data, 0600))
}
