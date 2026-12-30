//go:build maacore_integration

package rest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/vision"
)

func clockCore(t *testing.T) (*maacore.Core, string) {
	t.Helper()
	if os.Getenv("MAA_MAC_CORE_TEST") != "clocks" || os.Getenv("MAA_MAC_TEST") != "1" {
		t.Skip("use scripts/bench-recognition.py --client --samples")
	}
	home, err := store.PreviewHome()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(home)
	inst, err := store.ReadInstallation(home)
	if err != nil {
		t.Fatal(err)
	}
	layers, err := inst.Active.Layers(home)
	if err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	core, err := maacore.Open(maacore.Config{Home: home, Version: inst.Active.Core, Layers: layers,
		Device: map[string]any{"client": "Official", "gpu": os.Getenv("MYGO_BENCH_WEBGPU") == "1"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Close() })
	return core, home
}

// TestClockTiming uses the three 17:29:57 timers on the checksummed public
// staffing screenshot. Also replay its last two strips at scrolled positions.
// No connection, taps, timers or real game state are involved.
func TestClockTiming(t *testing.T) {
	core, home := clockCore(t)
	data, err := os.ReadFile(filepath.Join(home, "staff.bgr"))
	if err != nil {
		t.Fatal(err)
	}
	top, err := frameFromBGR(data)
	if err != nil {
		t.Fatal(err)
	}
	bottom := newRGBImage(frameWidth, frameHeight)
	bottom.replace(top.crop(1085, 332-17, 120, 34), 1085, 457-17)
	bottom.replace(top.crop(1085, 472-17, 120, 34), 1085, 596-17)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	want := now.Add(17*time.Hour + 29*time.Minute + 57*time.Second)

	for _, scrolled := range []bool{false, true} {
		frame, count := top, 3
		if scrolled {
			frame, count = bottom, 2
		}
		var fullCalls int
		full := func(ctx context.Context, png []byte, _ string) ([]vision.Text, error) {
			fullCalls++
			return vision.CoreText(ctx, core, png)
		}
		elapsed := map[string][]time.Duration{}
		for round := 0; round < 6; round++ {
			for _, fast := range []bool{round%2 == 1, round%2 == 0} {
				mode := "full"
				o := ops{recognize: full}
				if fast {
					mode = "lines"
					o.lines = core
				}
				before := fullCalls
				start := time.Now()
				got, err := scanBeds(t.Context(), frame, scrolled, now, o)
				took := time.Since(start)
				if err != nil || len(got) != count {
					t.Fatalf("rows=%d %s: %v %v", count, mode, got, err)
				}
				for _, v := range got {
					if !v.Equal(want) {
						t.Fatal(got)
					}
				}
				if fast && fullCalls != before {
					t.Fatalf("rows=%d unexpectedly fell back to full OCR", count)
				}
				if round > 0 {
					elapsed[mode] = append(elapsed[mode], took)
				}
			}
		}
		for _, mode := range []string{"full", "lines"} {
			vals := elapsed[mode]
			slices.Sort(vals)
			t.Logf("%d clocks %s median %v", count, mode, vals[len(vals)/2].Round(time.Millisecond))
		}
	}
}

// TestClockStress drives the actual scanner on difficult synthetic clocks
// and shifted crops. A fast answer for any wrong, missing or zero row fails.
func TestClockStress(t *testing.T) {
	if os.Getenv("MYGO_BENCH_STRESS") != "1" {
		t.Skip("use scripts/bench-recognition.py --stress")
	}
	core, home := clockCore(t)
	data, err := os.ReadFile(filepath.Join(home, "stress.json"))
	if err != nil {
		t.Fatal(err)
	}
	var frames []struct {
		Pixels []byte
		Labels []string
	}
	if err := json.Unmarshal(data, &frames); err != nil || len(frames) == 0 {
		t.Fatal("invalid fixtures", err)
	}
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	var labelled, blanks, fast, fastRows, errors, rejected, recovered, fallback int
	var baseline, optimized time.Duration
	for index, tc := range frames {
		const size = 120 * 34 * 3
		if (len(tc.Labels) != 2 && len(tc.Labels) != 3) || len(tc.Pixels) != len(tc.Labels)*size {
			t.Fatal("malformed clock frame", index)
		}
		frame := newRGBImage(frameWidth, frameHeight)
		rows := []int{192, 332, 472}
		bottom := len(tc.Labels) == 2
		if bottom {
			rows = []int{457, 596}
		}
		var want []time.Time
		canSkip := true
		for j, label := range tc.Labels {
			frame.replace(&rgbImage{120, 34, tc.Pixels[j*size : (j+1)*size]}, 1085, rows[j]-17)
			sec, valid := parseSeconds(label)
			if !valid && label != "" {
				t.Fatal("invalid reference clock", label)
			}
			if valid {
				labelled++
				want = append(want, now.Add(time.Duration(sec)*time.Second))
			} else {
				blanks++
			}
			canSkip = canSkip && valid && sec > 0
		}
		fullCalls := 0
		opts := ops{recognize: func(ctx context.Context, png []byte, _ string) ([]vision.Text, error) {
			fullCalls++
			return vision.CoreText(ctx, core, png)
		}}
		start := time.Now()
		original, originalErr := scanBeds(t.Context(), frame, bottom, now, opts)
		baseline += time.Since(start)
		if originalErr != nil {
			rejected++
		} else if !slices.Equal(original, want) {
			errors++
		}
		fullCalls = 0
		opts.lines = core
		start = time.Now()
		actual, err := scanBeds(t.Context(), frame, bottom, now, opts)
		optimized += time.Since(start)
		if fullCalls > 0 {
			fallback++
			if fullCalls != 1 || (err == nil) != (originalErr == nil) || !slices.Equal(actual, original) {
				t.Fatalf("frame %d changed during fallback: %v %v -> %v %v", index, original, originalErr, actual, err)
			}
			continue
		}
		if !canSkip || err != nil || !slices.Equal(actual, want) {
			t.Fatalf("frame %d unsafe shortcut for %v: %v %v", index, tc.Labels, actual, err)
		}
		if originalErr != nil || !slices.Equal(original, want) {
			recovered++
		}
		fast++
		fastRows += len(rows)
	}
	if fast == 0 || fallback == 0 {
		t.Fatalf("stress did not exercise both paths: %d/%d", fast, fallback)
	}
	t.Logf("stress %d pages, %d clocks, %d blanks, %d fast pages (%d correct clocks), %d fallbacks, original wrong/rejected %d/%d, recovered %d, total full/optimized %v/%v",
		len(frames), labelled, blanks, fast, fastRows, fallback, errors, rejected, recovered,
		baseline.Round(time.Millisecond), optimized.Round(time.Millisecond))
}
