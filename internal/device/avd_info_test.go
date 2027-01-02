package device

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAVDInfoAndRename(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	for _, id := range []string{"Alpha", "Beta"} {
		if err := createAVD(root, id, "profile", false, AVDPhone); err != nil {
			t.Fatal(err)
		}
	}
	want := AVDInfo{DisplayName: "Alpha", Edition: "AOSP", Android: "15", API: 35, ABI: "arm64-v8a", Cores: 4, RAMMiB: 4096, Width: 720, Height: 1280, Density: 240, Mode: AVDPhone, CanRename: true}
	if got := LocalAVDInfo("Alpha"); got != want {
		t.Fatal(got)
	}
	path := filepath.Join(root, "Alpha.avd", "config.ini")
	read := func(path string) []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	index := filepath.Join(root, "Alpha.ini")
	origIndex := read(index)
	base := bytes.ReplaceAll(read(path), []byte("\n"), []byte("\r\n"))
	base = append(base, []byte("# custom setting\r\ntest.value=alpha=beta\r\n")...)
	if err := os.WriteFile(path, []byte(string(base)+"avd.ini.displayname = old\r\navd.ini.displayname=Old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RenameAVD("Alpha", "  国服 主号  "); err != nil {
		t.Fatal(err)
	}
	want.DisplayName = "国服 主号"
	if got := LocalAVDInfo("Alpha"); got != want {
		t.Fatal(got)
	}
	after := read(path)
	if !bytes.Equal(origIndex, read(index)) || string(after) != string(base)+"avd.ini.displayname=国服 主号\r\n" {
		t.Fatal(string(after))
	}
	if err := RenameAVD("Beta", "国服 主号"); err == nil {
		t.Fatal("allowed duplicate")
	}
	for _, invalid := range []string{" ", "bEtA", "bad\nimage.sysdir.1=x", "a/b", strings.Repeat("字", 65)} {
		if err := RenameAVD("Alpha", invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	if !bytes.Equal(after, read(path)) {
		t.Fatal("invalid rename modified AVD")
	}
	if err := RenameAVD("Alpha", "Alpha"); err != nil || LocalAVDInfo("Alpha").DisplayName != "Alpha" {
		t.Fatal(err)
	}
}

func TestAVDInfoCustomDirectoryAndIncomplete(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	dir := filepath.Join(t.TempDir(), "Custom.avd")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	index := filepath.Join(root, "Studio.ini")
	config := filepath.Join(dir, "config.ini")
	write(index, "path="+dir+"\ntarget=android-32\n")
	if v := LocalAVDInfo("Studio"); v.Android != "12L" || v.CanRename {
		t.Fatal(v)
	}
	write(config, "AvdId=Studio\navd.ini.displayname=Pixel 9\nimage.sysdir.1 = system-images/android-34-ext8/google_apis/x86_64/\nhw.cpu.arch=x86_64\nhw.ramSize=1536M\nhw.lcd.width=-5")
	if v := LocalAVDInfo("Studio"); v.DisplayName != "Pixel 9" || v.RAMMiB != 1536 || v.API != 34 || v.Android != "14" || v.Width != 0 || v.ABI != "x86_64" || !v.CanRename {
		t.Fatal(v)
	}
	write(config, "AvdId=Other\nimage.sysdir.1=system-images/android-98/\n")
	if v := LocalAVDInfo("Studio"); v.Android != "" || v.API != 98 || v.CanRename {
		t.Fatal(v)
	}
	if RenameAVD("Studio", "New") == nil || RenameAVD("../Studio", "New") == nil {
		t.Fatal("changed wrong registration")
	}
	dest := filepath.Join(dir, "untouched")
	if err := os.Rename(config, dest); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dest, config); err != nil {
		t.Fatal(err)
	}
	if RenameAVD("Studio", "New") == nil {
		t.Fatal("followed symlink")
	}
}

func TestRunningAVDInfoChecksDevice(t *testing.T) {
	e, _ := testEnv(t)
	id := "Studio"
	e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
		switch cmd := strings.Join(args, " "); cmd {
		case "-s emulator-5562 emu avd name":
			return okReply(id + "\nOK")
		case "-s emulator-5562 shell getprop ro.build.version.release":
			return okReply("14\n")
		case "-s emulator-5562 shell getprop ro.build.version.sdk":
			return okReply("34\n")
		case "-s emulator-5562 shell getprop ro.product.cpu.abi":
			return okReply("x86_64\n")
		default:
			t.Fatal(cmd)
			return reply{}, nil
		}
	}
	target := AVDTarget{"Studio", "emulator-5562", "/sdk/adb"}
	if got := e.runningAVDInfo(t.Context(), target); got.Android != "14" || got.API != 34 || got.ABI != "x86_64" {
		t.Fatal(got)
	}
	id = "Other"
	if got := e.runningAVDInfo(t.Context(), target); got != (AVDInfo{}) {
		t.Fatal(got)
	}
}

func TestAVDModeChangesOnlyStoppedPanel(t *testing.T) {
	e, root := testEnv(t)
	t.Setenv("ANDROID_AVD_HOME", root)
	if err := createAVD(root, "Beta", "owner", true, AVDPhone); err != nil {
		t.Fatal(err)
	}
	if err := RenameAVD("Beta", "国服 主号"); err != nil {
		t.Fatal(err)
	}
	state := "live"
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		switch strings.Join(args, " ") {
		case "devices":
			if state == "live" {
				return okReply(avdList + "emulator-5554 device\n")
			}
			if state == "unknown" {
				return reply{}, nil
			}
			return okReply(avdList)
		case "-s emulator-5554 emu avd name":
			return okReply("Beta\nOK")
		}
		t.Fatal(args)
		return reply{}, nil
	}
	set := func(mode string) error { return e.setAVDMode(t.Context(), "Beta", "/mock/adb", mode) }
	path, _, original := avdConfig("Beta")
	lock := filepath.Join(filepath.Dir(path), "hardware-qemu.ini.lock")
	for _, state = range []string{"live", "unknown", "locked"} {
		if state == "locked" {
			if err := os.Mkdir(lock, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := set(AVDTablet); err == nil {
			t.Fatal("changed busy AVD", state)
		}
		if _, _, after := avdConfig("Beta"); !bytes.Equal(original, after) {
			t.Fatal("changed config on failure")
		}
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := set("invalid"); err == nil {
		t.Fatal("accepted invalid mode")
	}
	for _, mode := range []string{AVDTablet, AVDPhone} {
		if err := set(mode); err != nil {
			t.Fatal(err)
		}
		info := LocalAVDInfo("Beta")
		if info.Mode != mode || info.DisplayName != "国服 主号" || info.Edition != "Google Play" {
			t.Fatal(info)
		}
		_, _, after := avdConfig("Beta")
		props := avdProperties(after)
		for key, value := range avdPanels[mode].properties() {
			if props[key] != value || bytes.Count(after, []byte(key+"=")) != 1 {
				t.Fatal(key, string(after))
			}
		}
	}
}
