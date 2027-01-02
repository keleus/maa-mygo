package device

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

func TestAVDSetupIsolation(t *testing.T) {
	t.Setenv("MAA_MAC_TEST", "1")
	cfg := model.Default()
	if _, err := SetupAVD(t.Context(), cfg, AVDSetup{}, nil); err == nil || !strings.Contains(err.Error(), "禁止") {
		t.Fatal(err)
	}
	if err := InstallAPK(t.Context(), avdProfile(), "/tmp/fixture.apk", nil); err == nil || !strings.Contains(err.Error(), "禁止") {
		t.Fatal(err)
	}
}

func TestAVDRegistrationIsIdempotent(t *testing.T) {
	root := t.TempDir()
	const name = "MaaMyGO_1234"
	dir := filepath.Join(root, name+".avd")
	index := filepath.Join(root, name+".ini")
	config := filepath.Join(dir, "config.ini")
	if err := createAVD(root, name, "original", false, AVDPhone); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(config)
	if err != nil || !strings.Contains(string(data), "image.sysdir.1="+systemImage+"/") || !strings.Contains(string(data), "hw.ramSize=4096") {
		t.Fatal(string(data), err)
	}
	if err := os.WriteFile(config, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := createAVD(root, name, "different", false, AVDPhone); err == nil {
		t.Fatal("claimed another profile's device")
	}
	if err := createAVD(root, name, "original", false, AVDPhone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := createAVD(root, name, "original", false, AVDPhone); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(config); err != nil || string(b) != "custom" {
		t.Fatal("rewrote existing device", err)
	}
	if err := os.WriteFile(index, []byte("path=/other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := createAVD(root, name, "original", false, AVDPhone); err == nil {
		t.Fatal("followed a different AVD")
	}
	if err := os.Mkdir(filepath.Join(root, "user.avd"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := createAVD(root, "user", "original", false, AVDPhone); err == nil {
		t.Fatal("overwrote unrelated directory")
	}
}

func TestAPKSelectionAndTarget(t *testing.T) {
	e, dir := testEnv(t)
	t.Setenv("TMPDIR", dir)
	file := filepath.Join(dir, "游戏 包.apk")
	for _, invalid := range []string{"", "relative.apk", file, filepath.Join(dir, "file.xapk")} {
		if validateAPK(invalid) == nil {
			t.Fatal(invalid)
		}
	}
	for _, entry := range []string{"nested/game.apk", "AndroidManifest.xml"} {
		f, err := os.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		w, err := z.Create(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, "fixture"); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if (validateAPK(file) == nil) != (entry == "AndroidManifest.xml") {
			t.Fatal(entry)
		}
	}
	d, err := parseDevice(avdProfile().Device, false)
	if err != nil {
		t.Fatal(err)
	}
	// Real manifest & signature parsers must reject unsigned dummy fixtures.
	if err := e.installAPK(t.Context(), d, file, func(string) {}); err == nil {
		t.Fatal("accepted dummy manifest in installAPK")
	}
	if err := e.preflightAPK(t.Context(), file, d.client); err == nil {
		t.Fatal("accepted dummy manifest in preflightAPK")
	}

	manifest := apkManifest{pkg: testGame + ".bilibili", name: "2.8.01", code: 220}
	sigErr := errors.New("APK 签名验证失败")
	e.readAPKManifest = func(path string) (apkManifest, error) {
		if path == file {
			t.Fatal("inspected original file instead of snapshot")
		}
		return manifest, nil
	}
	e.verifyAPK = func(_ context.Context, path string, api int32) (string, error) {
		if path == file || api != 35 {
			t.Fatalf("unexpected verifyAPK(%q, %d)", path, api)
		}
		return "AABB", sigErr
	}
	calls := 0
	name := "Other"
	installedCode := "220"
	var lastSnapshot string
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		if prog != d.adb {
			t.Fatal(prog)
		}
		switch strings.Join(args, " ") {
		case "-s " + d.address + " emu avd name":
			return okReply(name + "\nOK")
		case "-s " + d.address + " shell getprop ro.build.version.sdk":
			return okReply("35\n")
		case "-s " + d.address + " shell pm list packages -f --show-versioncode " + testGame:
			return okReply("package:/data/app/~~abc==/game/base.apk=" + testGame + " versionCode:" + installedCode + "\n")
		}
		if len(args) != 8 || !slices.Equal(args[:7], []string{"-s", d.address, "install", "--no-incremental", "-R", "--pkg", testGame}) || args[7] == file {
			t.Fatal(args)
		}
		lastSnapshot = args[7]
		calls++
		if calls == 1 || calls == 2 {
			return okReply("Performing Streamed Install\nSuccess\n")
		}
		return reply{Text: "Failure [INSTALL_FAILED_ALREADY_EXISTS] " + file}, nil
	}
	log := func(s string) {
		if strings.Contains(s, file) {
			t.Fatal("file name leaked")
		}
	}
	if err := e.installAPK(t.Context(), d, file, log); err == nil || !strings.Contains(err.Error(), "区服不一致") || calls != 0 {
		t.Fatalf("wrong channel = %v, calls=%d", err, calls)
	}
	manifest.pkg = testGame
	if err := e.installAPK(t.Context(), d, file, log); err == nil || calls != 0 {
		t.Fatal("installed to different AVD")
	}
	name = d.avdName
	if err := e.installAPK(t.Context(), d, file, log); err == nil || !strings.Contains(err.Error(), "签名") || calls != 0 {
		t.Fatalf("unsigned APK = %v, calls=%d", err, calls)
	}
	sigErr = nil
	if err := e.preflightAPK(t.Context(), file, d.client); err != nil {
		t.Fatalf("preflightAPK = %v", err)
	}
	installedCode = "219"
	if err := e.installAPK(t.Context(), d, file, log); err == nil || !strings.Contains(err.Error(), "未能确认游戏版本") {
		t.Fatalf("version mismatch = %v", err)
	}
	installedCode = "220"
	if err := e.installAPK(t.Context(), d, file, log); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lastSnapshot); !os.IsNotExist(err) {
		t.Fatalf("snapshot not cleaned up: %s", lastSnapshot)
	}
	if err := e.installAPK(t.Context(), d, file, log); err == nil || !strings.Contains(err.Error(), "未覆盖") || strings.Contains(err.Error(), file) {
		t.Fatal(err)
	}
}

func TestSDKResolutionPrefersADBSDK(t *testing.T) {
	e, dir := testEnv(t)
	envSDK := filepath.Join(dir, "env-sdk")
	adbSDK := filepath.Join(dir, "adb-sdk")
	for _, root := range []string{envSDK, adbSDK} {
		emu := filepath.Join(root, "emulator", "emulator")
		if err := os.MkdirAll(filepath.Dir(emu), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(emu, []byte("#!/bin/sh\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ANDROID_HOME", envSDK)
	t.Setenv("ANDROID_SDK_ROOT", envSDK)

	adb := filepath.Join(adbSDK, "platform-tools", "adb")
	got, err := e.emulatorPath(adb)
	if err != nil || got != filepath.Join(adbSDK, "emulator", "emulator") {
		t.Fatalf("emulatorPath = (%q, %v), want adbSDK", got, err)
	}
	if sdk, _ := avdPaths(dir, adb); sdk != adbSDK {
		t.Fatalf("avdPaths sdk = %q, want %q", sdk, adbSDK)
	}
	// Non-SDK adb (e.g. Homebrew) falls back to ANDROID_HOME.
	got, err = e.emulatorPath("/opt/homebrew/bin/adb")
	if err != nil || got != filepath.Join(envSDK, "emulator", "emulator") {
		t.Fatalf("fallback emulatorPath = (%q, %v), want envSDK", got, err)
	}
	if sdk, _ := avdPaths(dir, "/opt/homebrew/bin/adb"); sdk != envSDK {
		t.Fatalf("fallback avdPaths sdk = %q, want %q", sdk, envSDK)
	}
}

type sdkResponse func(*http.Request) (*http.Response, error)

func (r sdkResponse) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func TestSDKPackageIntegrityAndReuse(t *testing.T) {
	e, root := testEnv(t)
	pkg := sdkPackage{"tool", "tools", "test.zip", fmt.Sprintf("%x", sha256.Sum256([]byte("test"))), 4, []string{"tool"}}
	content := "bad!"
	downloads, unpacks := 0, 0
	client := &http.Client{Transport: sdkResponse(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://dl.google.com/android/repository/test.zip" {
			t.Fatal(req.URL)
		}
		downloads++
		return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(strings.NewReader(content))}, nil
	})}
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		if prog != "/usr/bin/ditto" {
			t.Fatal(prog)
		}
		unpacks++
		out := filepath.Join(args[len(args)-1], "tools")
		if err := os.Mkdir(out, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, "tool"), []byte("installed"), 0700); err != nil {
			t.Fatal(err)
		}
		return okReply("")
	}
	install := func(ctx context.Context) error { return e.installSDKPackage(ctx, root, pkg, client, func(string) {}) }
	for _, body := range []string{"bad!", "tes", "test!"} {
		content = body
		if err := install(t.Context()); err == nil || unpacks != 0 {
			t.Fatal("unverified package accepted", body, err)
		}
		if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
			t.Fatal("leaked staging files", files, err)
		}
	}
	content = "test"
	if err := install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := install(t.Context()); err != nil || downloads != 4 || unpacks != 1 {
		t.Fatal("did not reuse", downloads, unpacks, err)
	}
	if err := os.Remove(filepath.Join(root, "tools", "tool")); err != nil {
		t.Fatal(err)
	}
	if err := install(t.Context()); err == nil || downloads != 4 {
		t.Fatal("overwrote incomplete installation", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.prepareSDK(ctx, root, false, func(string) {}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAVDGooglePlaySelection(t *testing.T) {
	e, home := testEnv(t)
	sdk := filepath.Join(home, "sdk")
	root := filepath.Join(home, "avd")
	t.Setenv("ANDROID_AVD_HOME", root)
	for _, pkg := range sdkPackages {
		if pkg.dir == systemImage {
			pkg = googlePlayPackage
		}
		for _, file := range pkg.required {
			path := filepath.Join(sdk, pkg.dir, file)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			mode := os.FileMode(0700)
			if pkg.dir == googlePlayImage {
				mode = 0600
			}
			if err := os.WriteFile(path, []byte("fixture"), mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := e.prepareSDK(t.Context(), sdk, true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sdk, systemImage)); !os.IsNotExist(err) {
		t.Fatal("unexpected AOSP download")
	}
	for _, play := range []bool{true, false} {
		id, image, enabled, edition := "Standard", systemImage, "no", "AOSP"
		if play {
			id, image, enabled, edition = "Play", googlePlayImage, "yes", "Google Play"
		}
		if err := createAVD(root, id, "owner", play, AVDTablet); err != nil {
			t.Fatal(err)
		}
		_, _, data := avdConfig(id)
		cfg := avdProperties(data)
		if cfg["image.sysdir.1"] != image+"/" || cfg["PlayStore.enabled"] != enabled || LocalAVDInfo(id).Edition != edition {
			t.Fatal(cfg)
		}
	}
}

func TestViewerGameRegion(t *testing.T) {
	apps := []string{"com.android.settings", androidGames["Bilibili"], androidGames["Official"]}
	if ViewerGame(apps, "Official") != androidGames["Official"] || ViewerGame(apps, "") != androidGames["Bilibili"] || ViewerGame(apps[:1], "Official") != "" {
		t.Fatal("unexpected app selection")
	}
}
