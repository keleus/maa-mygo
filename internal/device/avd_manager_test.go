package device

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/assets"
	"github.com/keleus/maa-mygo/internal/model"
)

func TestAVDManagerInventory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANDROID_AVD_HOME", root)
	for _, name := range []string{"Zed", "Test.1", "Arknights_CN"} {
		if err := createAVD(root, name, "profile", false, AVDPhone); err != nil {
			t.Fatal(err)
		}
	}
	if err := createAVD(root, "../outside", "profile", false, AVDPhone); err == nil {
		t.Fatal("invalid name accepted")
	}
	if err := os.Mkdir(filepath.Join(root, "folder.ini"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "-bad.ini"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	names, err := LocalAVDs()
	if err != nil || !slices.Equal(names, []string{"Arknights_CN", "Test.1", "Zed"}) {
		t.Fatal(names, err)
	}
}

func TestAVDShortcutBundleAndLaunch(t *testing.T) {
	e, root := testEnv(t)
	bin := filepath.Join(root, "test ' MaaMyGO")
	dest := filepath.Join(root, "A & B.app")
	t.Setenv("ANDROID_AVD_HOME", filepath.Join(root, "AVD ' $ HOME"))
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$1\" \"$2\" \"$ANDROID_AVD_HOME\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s := AVDShortcut{AVDTarget{"Beta", "emulator-5554", "/fixture/adb"}, "com.example.launch", "A & B"}
	if err := s.writeBundle(dest, bin, assets.AppIcon); err != nil {
		t.Fatal(err)
	}
	if err := s.writeBundle(dest, bin, assets.AppIcon); err == nil {
		t.Fatal("replaced existing shortcut")
	}
	contents := filepath.Join(dest, "Contents")
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("/usr/bin/plutil", "-lint", filepath.Join(contents, "Info.plist")).CombinedOutput(); err != nil {
			t.Fatalf("plist: %s %v", out, err)
		}
	}
	if runtime.GOOS != "windows" {
		out, err := exec.Command(filepath.Join(contents, "MacOS", "Launcher")).CombinedOutput()
		if err != nil || string(out) != "--avd-app\n"+contents+"/MacOS/../Resources\n"+os.Getenv("ANDROID_AVD_HOME")+"\n" {
			t.Fatal(string(out), err)
		}
	}
	resources := filepath.Join(contents, "Resources")
	raw, err := os.ReadFile(filepath.Join(resources, "App.icns"))
	if err != nil {
		t.Fatal(err)
	}
	if img, err := decodeICNS(raw); err != nil || img.Bounds().Dx() != 256 {
		t.Fatal(err)
	}
	started := 0
	identity := "Beta"
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		if prog != s.Target.ADB {
			t.Fatal(prog)
		}
		switch cmd := strings.Join(args, " "); cmd {
		case "devices":
			return okReply(avdList + "emulator-5554 device\nemulator-5560 device")
		case "-s emulator-5554 emu avd name":
			return okReply("Other\nOK")
		case "-s emulator-5560 emu avd name":
			return okReply(identity + "\nOK")
		case "-s emulator-5560 shell getprop sys.boot_completed":
			return okReply("1")
		case "-s emulator-5560 shell pm path android":
			return okReply("package:/system/framework/framework-res.apk")
		case "-s emulator-5560 shell cmd package query-activities --components -a android.intent.action.MAIN -c android.intent.category.LAUNCHER":
			return okReply("com.example.launch/.Main\r\ncom.example.launch/.Other\ncom.android.settings/.Settings\n-invalid/.Test\nbad;cmd/.Test")
		case "-s emulator-5560 shell am start -a android.intent.action.MAIN -c android.intent.category.LAUNCHER -p com.example.launch":
			started++
			return okReply("Starting: Intent")
		default:
			t.Fatalf("unexpected command %s", cmd)
			return reply{}, nil
		}
	}
	got, icon, err := e.runAVDShortcut(t.Context(), resources)
	if err != nil || got.Target.Address != "emulator-5560" || got.Package != s.Package || started != 1 || len(icon) == 0 {
		t.Fatal(got, err, started)
	}
	d, err := got.Target.config()
	if err != nil {
		t.Fatal(err)
	}
	apps, err := e.launchers(t.Context(), d)
	if err != nil || !slices.Equal(apps, []string{"com.android.settings", s.Package}) {
		t.Fatal(apps, err)
	}
	for _, bad := range []string{"missing.app", "com.example.launch;echo", "-n", ""} {
		if err := e.launchAVDApp(t.Context(), d, bad); err == nil {
			t.Fatal("unexpected launch", bad)
		}
	}
	launcher := filepath.Join(root, "Beta.app")
	if err := CreateAVDLauncher(s.Target, launcher, assets.AppIcon); err != nil {
		t.Fatal(err)
	}
	got, icon, err = e.runAVDShortcut(t.Context(), filepath.Join(launcher, "Contents", "Resources"))
	if err != nil || got.Target.Address != "emulator-5560" || got.Package != "" || started != 1 || len(icon) == 0 {
		t.Fatal("launcher changed foreground app", got, err, started)
	}
	identity = "Replaced"
	if err := e.launchAVDApp(t.Context(), d, s.Package); err == nil || started != 1 {
		t.Fatal("reused wrong AVD", err)
	}
	t.Setenv("MAA_MAC_TEST", "1")
	if _, _, err := RunAVDShortcut(t.Context(), resources); err == nil {
		t.Fatal("allowed external launch in test mode")
	}
	if _, err := ListAVDApps(t.Context(), model.Default(), "Beta", s.Target.ADB, nil); err == nil {
		t.Fatal("allowed external query in test mode")
	}
	if err := CreateAVDShortcut(t.Context(), s.Target, s.Package, dest, nil); err == nil {
		t.Fatal("allowed shortcut in test mode")
	}
}

func TestAVDSetupSecondInstance(t *testing.T) {
	e, home := testEnv(t)
	sdk, root := filepath.Join(home, "sdk"), filepath.Join(home, "avd")
	t.Setenv("ANDROID_AVD_HOME", root)
	t.Setenv("ANDROID_HOME", sdk)
	for _, pkg := range sdkPackages {
		for _, file := range pkg.required {
			path := filepath.Join(sdk, pkg.dir, file)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("fixture"), 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg := model.Default()
	p := cfg.Profiles[0].Device
	p["avd_name"], p["address"], p["adb"] = "Alpha", "emulator-5554", filepath.Join(sdk, "platform-tools", "adb")
	var running string
	e.startAVD = func(path string, args ...string) (<-chan error, error) {
		if running != "" || args[1] != "Beta" || args[3] == "5554" || !slices.Contains(args, "-no-window") {
			t.Fatal(args)
		}
		running = "emulator-" + args[3]
		return make(chan error), nil
	}
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		switch cmd := strings.Join(args, " "); cmd {
		case "devices":
			list := avdList + "emulator-5554 device\n"
			if running != "" {
				list += running + " device\n"
			}
			return okReply(list)
		case "-s emulator-5554 emu avd name":
			return okReply("Alpha\nOK")
		case "-list-avds":
			return okReply("Alpha\nBeta")
		case "-s " + running + " emu avd name":
			return okReply("Beta\nOK")
		case "-s " + running + " shell getprop sys.boot_completed":
			return okReply("1")
		case "-s " + running + " shell pm path android":
			return okReply("package:/system/framework/framework-res.apk")
		default:
			if running == "" && strings.HasSuffix(cmd, " emu avd name") {
				return reply{}, nil
			}
			t.Fatal(cmd)
			return reply{}, nil
		}
	}
	log := func(string) {}
	req := AVDSetup{Name: "Beta", Hidden: true}
	got, err := e.setupAVD(t.Context(), cfg, req, log)
	if err != nil || running == "" || got["address"] != running || got["avd_name"] != "Beta" || p["avd_name"] != "Alpha" || p["address"] != "emulator-5554" {
		t.Fatal(err, got, p)
	}
	if info := LocalAVDInfo("Beta"); info.Mode != AVDTablet || info.Width != 1280 || info.Density != 160 {
		t.Fatal(info)
	}
	// Starting from the list must reuse a live instance without querying apps.
	d, err := e.readyManagedAVD(t.Context(), cfg, "Beta", p["adb"].(string), false, log)
	if err != nil || d.address != running || d.launchHidden {
		t.Fatal(d, err)
	}
	if _, err := e.setupAVD(t.Context(), cfg, req, log); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatal(err)
	}
}

func TestResolveAVDDoesNotBoot(t *testing.T) {
	e, home := testEnv(t)
	sdk := filepath.Join(home, "sdk")
	t.Setenv("ANDROID_HOME", sdk)
	cfg := model.Default()
	p := cfg.Profiles[0].Device
	p["avd_name"], p["address"] = "Target", "emulator-5554"
	running := true
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		if prog != filepath.Join(sdk, "platform-tools", "adb") {
			t.Fatalf("wrong adb %s", prog)
		}
		switch cmd := strings.Join(args, " "); cmd {
		case "devices":
			return okReply(avdList + "emulator-5554 device\nemulator-5560 device")
		case "-s emulator-5554 emu avd name":
			return okReply("Other\nOK")
		case "-s emulator-5560 emu avd name":
			if running {
				return okReply("Target\nOK")
			}
			return okReply("Third\nOK")
		default:
			t.Fatalf("unexpected device command %s", cmd)
			return reply{}, nil
		}
	}
	target, err := e.resolveAVD(t.Context(), cfg, "Target", "/manual/adb")
	if err != nil || target.Name != "Target" || target.Address != "emulator-5560" {
		t.Fatal(target, err)
	}
	running = false
	target, err = e.resolveAVD(t.Context(), cfg, "Target", "/manual/adb")
	if _, ok := model.AVDPort(target.Address); err != nil || !ok || target.Address == "emulator-5554" || target.Address == "emulator-5560" {
		t.Fatal(target, err)
	}
	if p["address"] != "emulator-5554" {
		t.Fatal("resolution modified profile")
	}
}

func TestRunningAVDsVerifiesEachConsole(t *testing.T) {
	e, home := testEnv(t)
	sdk := filepath.Join(home, "sdk")
	t.Setenv("ANDROID_HOME", sdk)
	adb := filepath.Join(sdk, "platform-tools", "adb")
	list := avdList + "phone device\n127.0.0.1:5555 device\nemulator-5554 device\nemulator-5556 device\n"
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		if prog != adb {
			t.Fatal(prog)
		}
		switch cmd := strings.Join(args, " "); cmd {
		case "devices":
			return okReply(list)
		case "-s emulator-5554 emu avd name":
			return okReply("Alpha\nOK")
		case "-s emulator-5556 emu avd name":
			return okReply("Beta\r\nOK")
		case "-s emulator-5558 emu avd name":
			return reply{}, nil
		default:
			t.Fatal("unexpected scan command", cmd)
			return reply{}, nil
		}
	}
	want := []AVDTarget{{"Alpha", "emulator-5554", adb}, {"Beta", "emulator-5556", adb}}
	got, err := e.runningAVDs(t.Context(), "/manual/adb")
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	list += "emulator-5558 offline\n"
	got, err = e.runningAVDs(t.Context(), "/manual/adb")
	if err == nil || !slices.Equal(got, want) {
		t.Fatal("unknown device should not hide verified targets", got, err)
	}
	list = "unavailable"
	if _, err := e.runningAVDs(t.Context(), adb); err == nil {
		t.Fatal("failed scan reported stopped")
	}
	t.Setenv("MAA_MAC_TEST", "1")
	if _, err := StartManagedAVD(t.Context(), model.Default(), "Alpha", adb, false, nil); err == nil {
		t.Fatal("test launch was not blocked")
	}
}
