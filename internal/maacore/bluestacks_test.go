package maacore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBlueStacksCaptureSelection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "Library/Application Support/BlueStacks_polar/instances")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.conf"), []byte(`bst.instance.test.status.adb_port="6610"`), 0600); err != nil {
		t.Fatal(err)
	}
	const app = "/Applications/BlueStacks Desktop.app"
	for _, tc := range []struct {
		launch, address, touch string
		gzip, want             bool
	}{
		{app, "fixture", "maatouch", false, true},
		{"", "localhost:6610", "adb", false, true},
		{"", "127.0.0.1:6610", "minitouch", false, true},
		{"", "127.0.0.1:6620", "adb", false, false},
		{"", "10.0.0.2:6610", "adb", false, false},
		{"/Applications/Other.app", "127.0.0.1:6610", "adb", false, false},
		{app, "fixture", "maatouch", true, false},
		{app, "fixture", "MacPlayTools", false, false},
		{app, "fixture", "MaaFwAdb", false, false},
	} {
		d := device{address: tc.address, touch: tc.touch, gzip: tc.gzip}
		if preferRawByNC(map[string]any{"launch": tc.launch}, d) != tc.want {
			t.Errorf("unexpected capture preference for %+v", tc)
		}
	}
}

func TestBlueStacksCaptureOverlay(t *testing.T) {
	home := t.TempDir()
	layers := []string{filepath.Join(home, "base"), filepath.Join(home, "global"), filepath.Join(home, "tasks")}
	for i, file := range []string{"config.json", "config_custom.json"} {
		dir := filepath.Join(layers[i], "resource")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		data := `{"options":{},"region":"` + filepath.Base(layers[i]) + `","connection":[]}`
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var temp string
	load := func(dir string) uint8 {
		temp = dir
		data, err := os.ReadFile(filepath.Join(dir, "resource/config.json"))
		var doc struct {
			Region     string
			Connection []map[string]string
		}
		if err != nil || json.Unmarshal(data, &doc) != nil || doc.Region != "global" || len(doc.Connection) != 2 {
			t.Fatalf("bad overlay %s: %v", data, err)
		}
		for i, key := range []string{"screencapRawByNC", "screencapEncode"} {
			profile := doc.Connection[i]
			if _, overridden := profile[key]; overridden || profile["baseConfig"] != "CompatMac" {
				t.Fatal("did not inherit capture command", profile)
			}
		}
		return 1
	}
	if !loadCaptureProfiles(home, layers, load) {
		t.Fatal("overlay not loaded")
	}
	if _, err := os.Stat(temp); !os.IsNotExist(err) {
		t.Fatal("temporary overlay left behind")
	}
	if loadCaptureProfiles(home, layers, func(string) uint8 { return 0 }) {
		t.Fatal("rejected overlay selected")
	}
}

func TestBlueStacksCaptureFallback(t *testing.T) {
	for _, tc := range []struct {
		name    string
		success string
		want    []string
	}{
		{"raw", rawConfig, []string{rawConfig}},
		{"png", pngConfig, []string{rawConfig, pngConfig}},
		{"both fail", "", []string{rawConfig, pngConfig}},
		{"cancel", "", []string{rawConfig}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fakeCore(t)
			c.device = device{adb: "/bin/echo", address: "fixture", rawByNC: true}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls, logs []string
			c.api.connect = func(_ uintptr, _, _, profile string) uint8 {
				calls = append(calls, profile)
				if tc.name == "cancel" {
					cancel()
				}
				if profile == tc.success {
					return 1
				}
				return 0
			}
			err := c.ConnectWithLog(ctx, func(s string) { logs = append(logs, s) })
			if !slices.Equal(calls, tc.want) || (err == nil) != (tc.success != "") {
				t.Fatal(calls, err)
			}
			if tc.name == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if strings.Contains(strings.Join(logs, " "), "PNG") != (len(calls) == 2) {
				t.Fatal(logs)
			}
		})
	}
}
