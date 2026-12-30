//go:build maacore_integration

package vision

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/coreevents"
	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
	"github.com/keleus/maa-mygo/internal/store"
)

func TestRecruitTiming(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "recruit" || os.Getenv("MAA_MAC_TEST") != "1" {
		t.Skip("run scripts/bench-recruit.py")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	home, err := store.PreviewHome()
	check(err)
	t.Chdir(home)
	adb := filepath.Join(home, "fake-adb")
	data, err := os.ReadFile(adb)
	check(err)
	if !strings.Contains(string(data), "cat fixture.png") || !strings.Contains(string(data), "test -f .maamac-test") {
		t.Fatal("missing fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	inst, err := store.ReadInstallation(home)
	check(err)
	layers, err := inst.Active.Layers(home)
	check(err)
	p := model.BlankProfile("测试")
	p.Device["touch"], p.Device["address"], p.Device["adb"] = "adb", "fixture", adb
	p.Device["gpu"] = os.Getenv("MYGO_BENCH_WEBGPU") == "1"
	source := model.NewTask("Recruit")
	source.Params["recruit_limit"] = 2
	p.Tasks = []model.Task{source}
	v, err := plan.BuildVerification(ctx, home, layers, p)
	check(err)
	overlay, err := v.Overlay(home)
	check(err)
	if overlay == "" {
		t.Fatal("missing probe overlay")
	}
	defer os.RemoveAll(overlay)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	core, err := maacore.Open(maacore.Config{Home: home, Version: inst.Active.Core, Layers: append(layers, overlay), Device: p.Device})
	check(err)
	defer core.Close()
	check(core.Connect())
	t.Log(core.Version())
	shots := func() int { b, e := os.ReadFile("commands"); check(e); return strings.Count(string(b), "screencap -p") }
	for _, locked := range []bool{false, true} {
		want := [4]string{"Running", "Empty", "Running", "Empty"}
		names := []string{"立即招募", "开始招募", "立即招募", "开始招募"}
		if locked {
			want[3] = "Locked"
			names[3] = "办公室"
		}
		const font = "PingFangSC-Semibold"
		draws := []textDraw{{"公开招募", 150, 145, font, 38}}
		for i, name := range names {
			draws = append(draws, textDraw{name, float64(300 + 600*(i%2)), float64(370 + 210*(i/2)), font, 36})
		}
		check(os.WriteFile("fixture.png", renderSamplePNG(t, "board", 1280, 720, true, draws), 0600))
		_, err = core.Screenshot(ctx, "png")
		check(err)
		methods := []string{"MaaCore-OCR", "Vision", "Custom"}
		if os.Getenv("MYGO_BENCH_CACHED") == "1" {
			methods = []string{"MaaCore-OCR"}
		}
		totals := map[string][]time.Duration{}
		for round := 0; round < 6; round++ {
			for _, method := range methods {
				before := shots()
				var states [4]string
				start := time.Now()
				if method != "Custom" {
					if method == "Vision" {
						png, err := core.BorrowCachedFrame("png")
						check(err)
						states = Recruit(ctx, png, "Official")
					} else {
						states = CachedRecruit(ctx, core, "Official")
						if states != want {
							t.Errorf("single frame OCR got %q, want %q", states, want)
						}
					}
				}
				base := time.Since(start)
				raw := states
				if slices.Contains(states[:], "") {
					b := coreevents.Batch{Observe: func(e maacore.Event) error {
						if e.Code == 20002 {
							d, _ := e.Data["details"].(map[string]any)
							name, _ := d["task"].(string)
							plan.RecordRecruitState(&states, name)
						}
						return nil
					}}
					for i, probe := range plan.RecruitProbes(source) {
						if states[i] != "" {
							continue
						}
						id, err := core.Append("Custom", plan.Params("Custom", probe.Params, p.Device))
						check(err)
						b.Track(id)
					}
					check(core.Start())
					for {
						done, err := b.Poll(ctx, core, io.Discard)
						check(err)
						if done {
							break
						}
					}
				}
				elapsed := time.Since(start)
				if method == "MaaCore-OCR" && shots() != before {
					t.Fatal("unexpected recapture during single-frame OCR")
				}
				t.Logf("%v %d %s raw=%q %v total=%v shots=%d result=%q", locked, round, method, raw, base.Round(time.Millisecond), elapsed.Round(time.Millisecond), shots()-before, states)
				if states != want {
					t.Errorf("expected %q", want)
				}
				if round > 0 {
					totals[method] = append(totals[method], elapsed)
				}
			}
			slices.Reverse(methods)
		}
		for method, values := range totals {
			slices.Sort(values)
			t.Logf("locked=%v %s median %v", locked, method, values[len(values)/2].Round(time.Millisecond))
		}
	}

	for _, n := range []int{2, 3} {
		clocks := []string{"01:23:45", "00:45:10", "05:12:30"}[:n]
		var items []textDraw
		for i, clock := range clocks {
			items = append(items, textDraw{clock, 640, (float64(i) + .5) * 720 / float64(n), "Menlo-Bold", 64})
		}
		sample := renderSamplePNG(t, "clocks", 1280, 720, true, items)
		words, err := CoreText(ctx, core, sample)
		check(err)
		t.Logf("clocks %+v", words)
		for i, clock := range clocks {
			if !slices.ContainsFunc(words, func(w Text) bool {
				return w.Confidence >= .7 && int(w.Y*float64(n)/720) == i && strings.ReplaceAll(w.Value, " ", "") == clock
			}) {
				t.Errorf("missing clock %s", clock)
			}
		}
	}
}
