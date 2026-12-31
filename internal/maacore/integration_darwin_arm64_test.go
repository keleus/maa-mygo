//go:build maacore_integration

package maacore

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func isolatedCoreConfig(t *testing.T, mode string) Config {
	t.Helper()
	home := os.Getenv("MAA_MAC_HOME")
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil || os.Getenv("MAA_MAC_TEST") != "1" || filepath.Dir(home) != tmp ||
		!strings.HasPrefix(filepath.Base(home), "maamac-test-") || os.Getenv("HOME") != filepath.Join(home, "user") {
		t.Fatal("requires test_support.isolated_test")
	}
	for _, leaf := range []string{"", ".maamac-test", "installation.json"} {
		stat, err := os.Lstat(filepath.Join(home, leaf))
		if err != nil || stat.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("invalid test path %q: %v", leaf, err)
		}
	}
	t.Chdir(home)
	b, err := os.ReadFile(filepath.Join(home, "installation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct{ Active map[string]any }
	if err := json.Unmarshal(b, &manifest); err != nil {
		t.Fatal(err)
	}
	version, _ := manifest.Active["core"].(string)
	adb := filepath.Join(home, "fake-adb")
	cfg := Config{Home: home, Version: version, Device: map[string]any{
		"touch": "adb", "client": "Official", "adb": adb, "address": "fixture",
	}}
	if mode == "ios" {
		cfg.Device["touch"] = "MacPlayTools"
		cfg.Device["capture"] = "MacBGR"
		cfg.Device["client"] = "YoStarJP"
	}
	for _, layer := range [][2]string{{"runtime", "core"}, {"resources", "resource"}, {"ota", "ota"}} {
		name, _ := manifest.Active[layer[1]].(string)
		if name == "" {
			continue
		}
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			t.Fatal("invalid isolated layer")
		}
		dir := filepath.Join(home, layer[0], name)
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			t.Fatalf("invalid layer %q", dir)
		}
		cfg.Layers = append(cfg.Layers, dir)
	}
	if mode == "fixture" {
		if info, err := os.Lstat(adb); err != nil || !info.Mode().IsRegular() {
			t.Fatal("missing private fake-adb")
		}
		data, err := os.ReadFile(adb)
		if err != nil || !bytes.Contains(data, []byte("test -f .maamac-test")) || !bytes.Contains(data, []byte("cat fixture.png")) {
			t.Fatal("requires test_support.completion_adb")
		}
	}
	return cfg
}

// Run with -tags maacore_integration -run TestIsolatedMaaCore -count=1 in
// test_support.isolated_test(runtime=True). Use MAA_MAC_CORE_TEST=offline,
// MAA_MAC_CORE_TEST=ios for region/platform resources without connecting,
// or completion_adb(folder) and MAA_MAC_CORE_TEST=fixture for callbacks.
func TestIsolatedMaaCore(t *testing.T) {
	mode := os.Getenv("MAA_MAC_CORE_TEST")
	if mode != "offline" && mode != "ios" && mode != "fixture" {
		t.Skip("requires an explicit isolated MaaCore test mode")
	}
	cfg := isolatedCoreConfig(t, mode)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	core, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	t.Logf("MaaCore %s, %d layers", core.Version(), len(cfg.Layers))
	if mode == "fixture" {
		if err := core.Connect(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		want := bytes.Repeat([]byte{0xa3, 0x58, 0x17}, Width*Height)
		for range 3 {
			runtime.GC()
			got, err := core.Screenshot(ctx, "bgr")
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("BGR: %d bytes, %v", len(got), err)
			}
		}
		if _, err := core.CachedFrame("png"); err != nil {
			t.Fatal(err)
		}
		if _, err := core.Append("Custom", map[string]any{"task_names": []string{"Stop"}}); err != nil {
			t.Fatal(err)
		}
		if err := core.Start(); err != nil {
			t.Fatal(err)
		}
		chain, done := false, false
		for !done {
			e, err := core.Next(ctx)
			if err != nil {
				t.Fatal(err)
			}
			switch e.Code {
			case 0, 1, 10000, 10004:
				t.Fatalf("failed callback: %v", e)
			case 10002:
				chain = e.Data["taskchain"] == "Custom"
			case 3:
				done = true
			}
		}
		if !chain {
			t.Fatal("missing successful task chain callback")
		}
		for core.Running() {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	id, err := core.Append("Fight", map[string]any{"stage": "1-7", "times": 4})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetParams(id, map[string]any{"stage": "1-7", "times": 1}); err != nil {
		t.Fatal(err)
	}
	if core.Running() {
		t.Fatal("Append or SetParams started a task")
	}
	core.Close()
}

// The battle watchdog must hear the stopped chain before reusing the handle.
func TestStopThenRestartChain(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "fixture" {
		t.Skip("requires a private fake ADB")
	}
	cfg := isolatedCoreConfig(t, "fixture")
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	core, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	if err := core.Connect(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	wait := func(code int32) {
		t.Helper()
		for {
			e, err := core.Next(ctx)
			if err != nil {
				t.Fatalf("waiting for %d: %v", code, err)
			}
			if e.Code == code {
				return
			}
			if e.Code == 0 || e.Code == 1 || e.Code == 10000 {
				t.Fatalf("unexpected event: %v", e)
			}
		}
	}
	if _, err := core.Append("Roguelike", map[string]any{"theme": "JieGarden", "mode": 0, "starts_count": 3}); err != nil {
		t.Fatal(err)
	}
	if err := core.Start(); err != nil {
		t.Fatal(err)
	}
	wait(20001)
	if err := core.Stop(); err != nil {
		t.Fatal(err)
	}
	wait(10004)
	for core.Running() {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, err := core.Append("Custom", map[string]any{"task_names": []string{"Stop"}}); err != nil {
		t.Fatal(err)
	}
	if err := core.Start(); err != nil {
		t.Fatal(err)
	}
	wait(10002)
	wait(3)
}
