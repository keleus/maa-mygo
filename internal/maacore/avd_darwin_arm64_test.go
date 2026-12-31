//go:build maacore_integration

package maacore

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Run with test_support.isolated_test, completion_adb and MAA_MAC_CORE_TEST=fixture.
func TestIsolatedAVDCapture(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "fixture" {
		t.Skip("requires a private fake ADB")
	}
	cfg := isolatedCoreConfig(t, "fixture")
	adb := filepath.Join(cfg.Home, "avd adb")
	// Connect and one screenshot succeed. Break the next console frame and
	// ensure that even that request returns an ADB PNG, then retry only after the cooldown.
	const script = `#!/bin/bash
set -eu
cd "$MAA_MAC_HOME"
test -f .maamac-test
case "$*" in
  devices) printf 'List of devices attached\nemulator-5564\tdevice\n';;
  '-s emulator-5564 shell dumpsys display '*)
    echo 'mOverrideDisplayInfo=DisplayInfo{main, displayId 0, real 1280 x 720, rotation 0, state ON}';;
  '-s emulator-5564 emu screenrecord screenshot '*)
    echo "$*" >> commands
    if (( $(grep -c 'emu screenrecord screenshot' commands) != 3 )); then
      cp fixture.png "$6/Screenshot.png"
    else
      printf 'broken' > "$6/Screenshot.png"
    fi
    echo OK;;
  *) exec ./fake-adb "$@";;
esac
`
	if err := os.WriteFile(adb, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cfg.Device["address"], cfg.Device["adb"] = "emulator-5564", adb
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
	if core.avd == nil || core.avd.fallback.Load() {
		t.Fatal("AVD console not selected")
	}
	dir := core.avd.dir
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	want := bytes.Repeat([]byte{0xa3, 0x58, 0x17}, Width*Height)
	for i := range 4 {
		if i == 3 {
			time.Sleep(2100 * time.Millisecond)
		}
		got, err := core.Screenshot(ctx, "bgr")
		if err != nil || !bytes.Equal(got, want) || core.avd.fallback.Load() != (i == 1 || i == 2) {
			t.Fatalf("frame %d: %d bytes, fallback %v, error %v", i, len(got), core.avd.fallback.Load(), err)
		}
	}
	core.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("AVD FIFO directory left behind")
	}
	calls, err := os.ReadFile(filepath.Join(cfg.Home, "commands"))
	if err != nil || strings.Count(string(calls), "emu screenrecord screenshot") != 4 ||
		strings.Count(string(calls), "exec-out screencap -p") != 2 {
		t.Fatalf("unexpected capture commands: %s, %v", calls, err)
	}
}
