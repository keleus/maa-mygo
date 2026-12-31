package maacore

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestAVDCaptureSelection(t *testing.T) {
	for _, tc := range []struct {
		address, touch string
		gzip, want     bool
	}{
		{"emulator-5554", "adb", false, true},
		{"emulator-5564", "maatouch", false, true},
		{"emulator-5682", "minitouch", false, true},
		{"emulator-5564", "MaaFwAdb", false, false},
		{"emulator-5564", "MacPlayTools", false, false},
		{"emulator-5564", "adb", true, false},
		{"emulator-5565", "adb", false, false},
		{"emulator-5552", "adb", false, false},
		{"emulator-5684", "adb", false, false},
		{"emulator-05554", "adb", false, false},
		{"127.0.0.1:5555", "adb", false, false},
	} {
		if preferAVD(device{address: tc.address, touch: tc.touch, gzip: tc.gzip}) != tc.want {
			t.Errorf("unexpected capture preference for %+v", tc)
		}
	}
}

func TestAVDNormalize(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		src.SetRGBA(i%3, i/3, color.RGBA{uint8('A' + i), 17, 93, 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	const virtual = "mOverrideDisplayInfo=DisplayInfo{scrcpy, displayId 1, real 3 x 2, rotation 2, state ON}\n"
	const primary = "mOverrideDisplayInfo=DisplayInfo{built-in, displayId 0, displayGroupId 0, real %d x %d, rotation %d, state ON}"
	var a avdCapture
	var first *byte
	img := decodeAVD(bytes.NewReader(buf.Bytes()))
	if img == nil {
		t.Fatal("decode failed")
	}
	for rot, want := range []string{"ABCDEF", "CFBEAD", "FEDCBA", "DAEBFC"} {
		w, h := 3, 2
		if rot%2 == 1 {
			w, h = h, w
		}
		data := a.pack(img, parseAVDScreen(virtual+fmt.Sprintf(primary, w, h, rot)))
		if len(data) != 16+4*w*h {
			t.Fatalf("rotation %d invalid raw size: %d", rot, len(data))
		}
		if first == nil {
			first = &data[0]
		} else if &data[0] != first {
			t.Fatal("allocated a fresh RGBA buffer")
		}
		for i, v := range []int{w, h, 1, 1} {
			if binary.LittleEndian.Uint32(data[i*4:]) != uint32(v) {
				t.Fatalf("bad raw header: %v", data[:16])
			}
		}
		for i := range len(want) {
			if got := data[16+i*4 : 20+i*4]; !bytes.Equal(got, []byte{want[i], 17, 93, 255}) {
				t.Fatalf("rotation %d pixel %d: %v", rot, i, got)
			}
		}
	}
	for _, info := range []string{"", virtual, fmt.Sprintf(primary, 2, 3, 0), fmt.Sprintf(primary, 3, 2, 1), fmt.Sprintf(primary, 3, 2, 4)} {
		if a.pack(img, parseAVDScreen(info)) != nil {
			t.Errorf("accepted incompatible display: %s", info)
		}
	}
	if decodeAVD(bytes.NewReader(buf.Bytes()[:buf.Len()-12])) != nil {
		t.Fatal("accepted truncated PNG")
	}
}

func TestAVDConnectionFallback(t *testing.T) {
	c := fakeCore(t)
	c.device = device{adb: "/bin/echo", address: "emulator-5564", touch: "adb"}
	dir := t.TempDir()
	c.avd = &avdCapture{dir: dir}
	var calls []string
	c.api.connect = func(_ uintptr, _, _, profile string) uint8 {
		calls = append(calls, profile)
		if profile == avdPNGConfig {
			return 1
		}
		return 0
	}
	if err := c.Connect(); err != nil || !slices.Equal(calls, []string{avdConfig, avdPNGConfig}) {
		t.Fatal(calls, err)
	}
	c.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("AVD FIFO directory left behind")
	}
}

func TestAVDDisplayCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MAA_MAC_HOME", dir)
	adb := filepath.Join(dir, "fake-adb")
	const script = `#!/bin/sh
set -eu
cd "$MAA_MAC_HOME"
case "$3" in
 shell) echo query >> calls; cat screen;;
 emu) cp image.png "$6/Screenshot.png"; echo OK;;
 *) exit 1;;
esac
`
	if err := os.WriteFile(adb, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	update := func(w, h, rot int) {
		info := fmt.Sprintf("mOverrideDisplayInfo=DisplayInfo{main, displayId 0, real %d x %d, rotation %d, state ON}", w, h, rot)
		if err := os.WriteFile(filepath.Join(dir, "screen"), []byte(info), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeImage := func(w, h int, v uint8) {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := range w * h {
			img.SetRGBA(i%w, i/w, color.RGBA{v, 0, 0, 255})
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "image.png"), b.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := avdCapture{dir: dir}
	d := device{adb: adb, address: "emulator-5564"}
	check := func(queries int, v byte) {
		t.Helper()
		raw := a.native(t.Context(), d)
		data, err := os.ReadFile(filepath.Join(dir, "calls"))
		if err != nil || bytes.Count(data, []byte("query")) != queries || len(raw) != 40 || raw[16] != v {
			t.Fatalf("expected %d queries and fresh pixel %d, got %s, %v, %v", queries, v, data, err, raw)
		}
	}
	update(3, 2, 0)
	writeImage(3, 2, 17)
	check(1, 17)
	writeImage(3, 2, 39)
	a.checked = time.Now()
	check(1, 39)
	update(3, 2, 1)
	writeImage(2, 3, 46)
	a.checked = time.Now()
	check(2, 46)
	update(3, 2, 3)
	a.checked = time.Now().Add(-2 * time.Second)
	check(3, 46)
	if a.display.rotation != 3 {
		t.Fatal("stale rotation")
	}
}
