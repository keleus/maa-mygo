package device

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

const (
	testTCP  = "127.0.0.1:6610"
	testGame = "com.hypergryph.arknights"
)

func okReply(s string) (reply, error) {
	return reply{Success: true, Text: s}, nil
}

func testEnv(t *testing.T) (*env, string) {
	t.Helper()
	dir := t.TempDir()
	e := &env{
		sleep:             func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		now:               time.Now,
		userHome:          func() string { return dir },
		instanceDir:       func() string { return filepath.Join(dir, "instances") },
		testMode:          func() bool { return false },
		testHome:          func() string { return "" },
		isDir:             func(string) bool { return true },
		checkADBFile:      func(string) error { return nil },
		readAPKManifest:   readAPKManifest,
		verifyAPK:         verifyAPK,
		detectTimeout:     2 * time.Second,
		detectRetryDelay:  time.Millisecond,
		bootTimeout:       2 * time.Second,
		directGrace:       10 * time.Millisecond,
		adbTimeout:        200 * time.Millisecond,
		fullscreenTimeout: 500 * time.Millisecond,
		pollInterval:      time.Millisecond,
	}
	return e, dir
}

func writeResourceLayer(t *testing.T, root, configJSON string) {
	t.Helper()
	resDir := filepath.Join(root, "resource")
	if err := os.MkdirAll(resDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(resDir, "config.json"), []byte(configJSON), 0600); err != nil {
		t.Fatal(err)
	}
}

func writeInstanceConf(t *testing.T, dir, fileName, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTCPAddress(t *testing.T) {
	for _, yes := range []string{testTCP, "localhost:4444", "abc.local:1", "[::1]:5555"} {
		if !TCPAddress(yes) {
			t.Fatalf("expected TCPAddress(%q) = true", yes)
		}
	}
	for _, no := range []string{
		"emulator-5554",
		"-x:123",
		"a:0",
		"localhost:",
		":55",
		"usb:ABC",
		"1:65536",
		"a:b:22",
		"[not-ip]:1",
		"a:1/2",
		"[fe80::1%eth0]:5555",
	} {
		if TCPAddress(no) {
			t.Fatalf("expected TCPAddress(%q) = false", no)
		}
	}
}

func TestCheckADBConnectsOnlyRequestedTCPAndRechecks(t *testing.T) {
	type step struct {
		want []string
		out  string
	}
	steps := []step{
		{[]string{"devices"}, "List of devices attached\nemulator-5554\tdevice"},
		{[]string{"connect", testTCP}, "connected to 127.0.0.1:6610"},
		{[]string{"devices"}, "List of devices attached\nemulator-5554\tdevice\n127.0.0.1:6610\tdevice"},
	}
	i := 0
	report, err := checkADB(
		context.Background(),
		testTCP,
		func(_ context.Context, args ...string) (reply, error) {
			if i >= len(steps) {
				t.Fatalf("unexpected extra adb call: %v", args)
			}
			s := steps[i]
			i++
			if !slices.Equal(args, s.want) {
				t.Fatalf("adb args = %v, want %v", args, s.want)
			}
			return okReply(s.out)
		},
		func(ctx context.Context, _ int) error { return ctx.Err() },
	)
	if err != nil {
		t.Fatal(err)
	}
	if report.Bad || !strings.Contains(report.Text, "已连接") || !strings.Contains(report.Text, "emulator-5554") {
		t.Fatalf("unexpected report: %+v", report)
	}
	if !slices.Equal(report.Online, []string{"emulator-5554", testTCP}) {
		t.Fatalf("online = %v", report.Online)
	}
	if i != len(steps) {
		t.Fatalf("consumed %d/%d steps", i, len(steps))
	}
}

func TestCheckADBShortOfflineHandshakeRechecksWithoutReconnecting(t *testing.T) {
	replies := []string{
		"",
		"connected to 127.0.0.1:6610",
		"127.0.0.1:6610\toffline",
		"127.0.0.1:6610\tdevice",
	}
	idx := 0
	connects := 0
	report, err := checkADB(
		context.Background(),
		testTCP,
		func(_ context.Context, args ...string) (reply, error) {
			if args[0] == "connect" {
				connects++
			}
			out := replies[idx]
			idx++
			return okReply(out)
		},
		func(ctx context.Context, _ int) error { return ctx.Err() },
	)
	if err != nil {
		t.Fatal(err)
	}
	if connects != 1 || report.Bad || !slices.Equal(report.Online, []string{testTCP}) {
		t.Fatalf("connects=%d report=%+v", connects, report)
	}
}

func TestCheckADBZeroStatusDoesNotHideRefusal(t *testing.T) {
	report, err := checkADB(
		context.Background(),
		testTCP,
		func(_ context.Context, args ...string) (reply, error) {
			switch args[0] {
			case "devices":
				return okReply("id\tdevice\n")
			case "connect":
				return okReply("failed to connect to '127.0.0.1:6610': Connection refused")
			default:
				t.Fatalf("unexpected adb call: %v", args)
				return reply{}, nil
			}
		},
		func(ctx context.Context, _ int) error { return ctx.Err() },
	)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Bad || !strings.Contains(report.Text, "拒绝") || !strings.Contains(report.Text, testTCP) || !strings.Contains(report.Text, "id") {
		t.Fatalf("unexpected report: %+v", report)
	}
	if !slices.Equal(report.Online, []string{"id"}) {
		t.Fatalf("online = %v", report.Online)
	}
}

func TestCheckADBSerialAndOnlineOrUnauthorizedDoNotConnect(t *testing.T) {
	for _, target := range []string{"emulator-5554", "FA121A", "", testTCP, "127.0.0.1:5555"} {
		report, err := checkADB(
			context.Background(),
			target,
			func(_ context.Context, args ...string) (reply, error) {
				if !slices.Equal(args, []string{"devices"}) {
					t.Fatalf("target=%q unexpected adb call: %v", target, args)
				}
				return okReply("serial1\toffline\n127.0.0.1:5555\tunauthorized\n127.0.0.1:6610\tdevice\n")
			},
			func(ctx context.Context, _ int) error { return ctx.Err() },
		)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(report.Online, []string{testTCP}) {
			t.Fatalf("target=%q online=%v", target, report.Online)
		}
		if target == testTCP {
			if report.Bad {
				t.Fatalf("expected good report for online target, got %+v", report)
			}
		} else {
			if !report.Bad || !strings.Contains(report.Text, "USB") || !strings.Contains(report.Text, "离线") {
				t.Fatalf("target=%q unexpected report: %+v", target, report)
			}
		}
	}
}

func TestBlueStacksInstancesAndPresetAddress(t *testing.T) {
	dir := t.TempDir()
	writeInstanceConf(t, dir, "Baklava64_u1.conf",
		"bst.instance.a.adb_port=\"5555\"\nbst.instance.a.status.adb_port=\"6610\"\n")

	ports := instanceAddresses(dir)
	if !slices.Equal(ports, []string{testTCP}) {
		t.Fatalf("ports = %v", ports)
	}
	if got := PresetAddress("127.0.0.1:5555", ports); got != testTCP {
		t.Fatalf("PresetAddress default = %q", got)
	}
	if got := PresetAddress("127.0.0.1:6620", ports); got != "127.0.0.1:6620" {
		t.Fatalf("PresetAddress custom = %q", got)
	}

	writeInstanceConf(t, dir, "b.conf", `bst.instance.b.adb_port="6620"`)
	writeInstanceConf(t, dir, "ignore.conf", `bst.instance.c.adb_port="84444"`)
	ports = instanceAddresses(dir)
	if !slices.Equal(ports, []string{testTCP, "127.0.0.1:6620"}) {
		t.Fatalf("ports = %v", ports)
	}
	if got := PresetAddress("127.0.0.1:5555", ports); got != "127.0.0.1:5555" {
		t.Fatalf("PresetAddress multi = %q", got)
	}
}

func TestSelectInstanceValidation(t *testing.T) {
	dir := t.TempDir()
	conf := "bst.instance.Baklava64_u1.adb_port=\"5555\"\nbst.instance.Baklava64_u1.status.adb_port=\"6610\"\n"
	writeInstanceConf(t, dir, "Baklava64_u1.conf", conf)

	inst, err := selectInstance(dir, testTCP)
	if err != nil || inst.name != "Baklava64_u1" {
		t.Fatalf("selectInstance tcp: %+v, %v", inst, err)
	}
	inst, err = selectInstance(dir, "localhost:6610")
	if err != nil || inst.port != 6610 {
		t.Fatalf("selectInstance localhost: %+v, %v", inst, err)
	}
	for _, addr := range []string{"127.0.0.1:5555", "10.0.0.1:6610", "emulator-6610", ""} {
		if _, err := selectInstance(dir, addr); err == nil {
			t.Fatalf("expected error for address %q", addr)
		}
	}

	writeInstanceConf(t, dir, "Baklava64_u1.conf", conf+`bst.instance.Baklava64_u1.enable_adb_access="0"`)
	if _, err := selectInstance(dir, testTCP); err == nil {
		t.Fatal("expected error when adb access is disabled")
	}

	writeInstanceConf(t, dir, "Baklava64_u1.conf", strings.ReplaceAll(conf, "Baklava64_u1", "other"))
	if _, err := selectInstance(dir, testTCP); err == nil {
		t.Fatal("expected error when instance name mismatches file")
	}

	writeInstanceConf(t, dir, "Baklava64_u1.conf", conf)
	writeInstanceConf(t, dir, "other.conf", strings.ReplaceAll(conf, "Baklava64_u1", "other"))
	if _, err := selectInstance(dir, testTCP); err == nil {
		t.Fatal("expected error when multiple instances share a port")
	}
}

func TestParseLauncherAndFocus(t *testing.T) {
	component := "com.hypergryph.arknights/com.u8.sdk.U8UnityContext"
	if got := parseLauncher("priority=0\n"+component+"\n", testGame); got != component {
		t.Fatalf("parseLauncher = %q, want %q", got, component)
	}
	for _, invalid := range []string{
		"No activity found",
		"com.hypergryph.arknights.bilibili/.Main",
		"com.hypergryph.arknights/",
		"com.hypergryph.arknights/.Main --display 1",
		"com.hypergryph.arknights/.Main;foo",
	} {
		if got := parseLauncher(invalid, testGame); got != "" {
			t.Fatalf("parseLauncher(%q) = %q, want empty", invalid, got)
		}
	}

	window := "mCurrentFocus=Window{aaa u0 com.hypergryph.arknights/.Main}"
	app := "mFocusedApp=ActivityRecord{bbb u0 com.hypergryph.arknights/.Main t7}"
	if !isFocused("  "+window+"\n  "+app, testGame) {
		t.Fatal("expected focused")
	}
	if isFocused("mCurrentFocus=null\n"+app, testGame) {
		t.Fatal("null focus should not match")
	}
	if isFocused("mCurrentFocus=Window{abc u0 SystemDialog}\n"+app, testGame) {
		t.Fatal("dialog focus should not match")
	}
	if isFocused(strings.ReplaceAll(window, "arknights/", "arknights.bilibili/"), testGame) {
		t.Fatal("other client should not match")
	}
	for _, multiOK := range []string{
		"  Display: mDisplayId=2\n  mCurrentFocus=null\n  mFocusedApp=null\n  Display: mDisplayId=0 (organized)\n  " + window + "\n  " + app,
		"  Display: mDisplayId=0 (organized)\n  " + window + "\n  " + app + "\n  Display: mDisplayId=2\n  mCurrentFocus=null\n  mFocusedApp=null",
		"  Display: mDisplayId=2\n  mCurrentFocus=Window{ccc u0 com.android.settings/.Main}\n  Display: mDisplayId=0\n  " + window,
		"  Display: mDisplayId=0\n  " + window + "\n  " + app + "\n  mFocusedApp=null",
	} {
		if !isFocused(multiOK, testGame) {
			t.Fatalf("expected multi-display focused for:\n%s", multiOK)
		}
	}
	for _, multiBad := range []string{
		"  Display: mDisplayId=2\n  " + window + "\n  Display: mDisplayId=0 (organized)\n  mCurrentFocus=null",
		"  Display: mDisplayId=2\n  " + window + "\n  Display: mDisplayId=0 (organized)\n  mCurrentFocus=Window{abc u0 SystemDialog}",
		"  Display: mDisplayId=2\n  " + window,
		"  Display: mDisplayId=0\n  " + window + "\n  Display: mDisplayId=0\n  " + window,
		"  Display: mDisplayId=0\n  Display: mDisplayId=2, flags=1\n  " + window,
		"  " + window + "\n  Display: mDisplayId=0\n  " + window,
		"  mCurrentFocus=null\n  " + window,
	} {
		if isFocused(multiBad, testGame) {
			t.Fatalf("expected multi-display unfocused for:\n%s", multiBad)
		}
	}

	e, _ := testEnv(t)
	d := deviceConfig{adb: "/fake/adb", address: "emulator-5564", avdName: "Legacy"}
	var calls []string
	e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
		cmd := args[len(args)-1]
		calls = append(calls, cmd)
		switch cmd {
		case focusQuery:
			return okReply("  Display: mDisplayId=0\n")
		case legacyFocusQuery:
			return okReply("  " + window + "\n  " + app + "\n")
		default:
			t.Fatalf("unexpected focus query: %q", cmd)
			return reply{}, nil
		}
	}
	player := &androidPlayer{env: e, device: &d, parent: t.Context(), log: func(string) {}}
	if ok, err := player.gameOpen(t.Context(), testGame); err != nil || !ok || len(calls) != 2 {
		t.Fatalf("legacy focus fallback = (%v, %v, %v)", ok, err, calls)
	}
}

func TestResolvePackageFromLayers(t *testing.T) {
	base := t.TempDir()
	layer1 := filepath.Join(base, "core")
	layer2 := filepath.Join(base, "ota")
	writeResourceLayer(t, layer1, `{"packageName":{"Official":"com.hypergryph.arknights","YoStarEN":"com.YoStarEN.Arknights"}}`)
	writeResourceLayer(t, layer2, `{"packageName":{"Official":"com.test.official","Bilibili":"com.bad;bad"}}`)
	layers := []string{layer1, layer2}

	if got, err := resolvePackage(layers, "Official"); err != nil || got != "com.test.official" {
		t.Fatalf("Official = %q, %v", got, err)
	}
	if got, err := resolvePackage(layers, "YoStarEN"); err != nil || got != "com.YoStarEN.Arknights" {
		t.Fatalf("YoStarEN = %q, %v", got, err)
	}
	if _, err := resolvePackage(layers, "Bilibili"); err == nil {
		t.Fatal("expected error for invalid package name")
	}
	if _, err := resolvePackage(layers, "unknown"); err == nil {
		t.Fatal("expected error for unknown client")
	}
}

func TestFullscreenParsing(t *testing.T) {
	const (
		status = "* Task{ac092f #7 type=standard A=10118:com.hypergryph.arknights U=0 visible=true visibleRequested=true mode=freeform translucent=false sz=1}\n" +
			"mCurrentFocus=Window{130b37b u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}\n" +
			"mFocusedApp=ActivityRecord{2953939 u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext t7}"
		caption = "Embedded{Caption of Task=7}, frame=[Rect(269, 113 - 1651, 161)]"
		menu    = "Additional view container of Task=7, frame=[Rect(1479, 161 - 1680, 473)]"
		row     = `<node index="0" resource-id="com.android.systemui:id/window_state_fullscreen_row" package="com.android.systemui" clickable="true" enabled="true" bounds="[1491,173][1668,245]"/>`
	)

	state := status + "\n" + caption + "\n" + menu
	win, ok := parseWindow(state, testGame)
	if !ok || win.ready() {
		t.Fatalf("parseWindow = %+v, %v", win, ok)
	}
	if mx, my, ok := win.caption.menuButton(); !ok || mx != 1579 || my != 137 {
		t.Fatalf("menuButton = (%d,%d,%v)", mx, my, ok)
	}
	if bx, by, ok := win.fullscreenButton(row); !ok || bx != 1579 || by != 209 {
		t.Fatalf("fullscreenButton = (%d,%d,%v)", bx, by, ok)
	}
	for _, bad := range []string{
		strings.ReplaceAll(row, "systemui:id", "launcher:id"),
		strings.ReplaceAll(row, "fullscreen_row", "maximized_row"),
		strings.ReplaceAll(row, "true", "false"),
		strings.ReplaceAll(row, "1491", "1478"),
		strings.ReplaceAll(row, "245", "173"),
		row + "\n" + row,
	} {
		if _, _, ok := win.fullscreenButton(bad); ok {
			t.Fatalf("expected invalid fullscreenButton for %q", bad)
		}
	}
	wrongTask, ok := parseWindow(strings.ReplaceAll(state, "container of Task=7,", "container of Task=70,"), testGame)
	if !ok {
		t.Fatal("expected parseWindow ok without matching task menu")
	}
	if _, _, ok := wrongTask.fullscreenButton(row); ok {
		t.Fatal("wrong task menu should not allow fullscreen tap")
	}

	maximized := status + "\nEmbedded{Caption of Task=7}, frame=[Rect(0, 0 - 1920, 48)]"
	if w, ok := parseWindow(maximized, testGame); !ok || w.ready() {
		t.Fatalf("maximized should not be ready: %+v, %v", w, ok)
	}
	fullscreen := strings.ReplaceAll(status, "freeform", "fullscreen")
	if w, ok := parseWindow(fullscreen, testGame); !ok || !w.ready() {
		t.Fatalf("fullscreen should be ready: %+v, %v", w, ok)
	}
	for _, extra := range []string{caption, menu} {
		if w, ok := parseWindow(fullscreen+"\n"+extra, testGame); !ok || w.ready() {
			t.Fatalf("fullscreen with %q should not be ready", extra)
		}
	}
	if w, ok := parseWindow(status+"\n"+caption+"\n"+caption, testGame); !ok || w.caption == nil {
		t.Fatalf("identical repeated caption from single dump should deduplicate: %+v, %v", w, ok)
	}
	if _, ok := parseWindow(fullscreen+"\n"+caption+"\nEmbedded{Caption of Task=7}, frame=[Rect(0, 0 - 1920, 48)]", testGame); ok {
		t.Fatal("conflicting caption rects must fail")
	}
	if _, ok := parseWindow(fullscreen+"\n"+strings.ReplaceAll(caption, "269", "-1"), testGame); ok {
		t.Fatal("negative rect coordinate must fail")
	}
	multiTask := "* Task{111111 #9 type=standard A=10118:com.hypergryph.arknights U=0 visible=false visibleRequested=false mode=freeform translucent=false sz=1}\n" +
		status + "\n" + caption
	if w, ok := parseWindow(multiTask, testGame); !ok || w.task != 7 {
		t.Fatalf("expected task #7 selected from multi-task output: %+v, %v", w, ok)
	}
	multiDisplay := "* Task{ac092f #7 type=standard A=10118:com.hypergryph.arknights U=0 visible=true visibleRequested=true mode=freeform translucent=false sz=1}\n" +
		"  Display: mDisplayId=2\n  mCurrentFocus=null\n  mFocusedApp=null\n" +
		"  Display: mDisplayId=0 (organized)\n" +
		"  mCurrentFocus=Window{130b37b u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}\n" +
		"  mFocusedApp=ActivityRecord{2953939 u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext t7}\n" +
		caption
	if w, ok := parseWindow(multiDisplay, testGame); !ok || w.ready() || w.task != 7 {
		t.Fatalf("multi-display parseWindow = %+v, %v", w, ok)
	}
	wrongDisplay := "* Task{ac092f #7 type=standard A=10118:com.hypergryph.arknights U=0 visible=true visibleRequested=true mode=freeform translucent=false sz=1}\n" +
		"  Display: mDisplayId=2\n" +
		"  mCurrentFocus=Window{130b37b u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}\n" +
		"  mFocusedApp=ActivityRecord{2953939 u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext t7}\n" +
		"  Display: mDisplayId=0 (organized)\n  mCurrentFocus=null\n  mFocusedApp=null\n" +
		caption
	if _, ok := parseWindow(wrongDisplay, testGame); ok {
		t.Fatal("expected parseWindow failure when game is only focused on non-default display")
	}
	for _, bad := range []string{
		strings.ReplaceAll(status, "#7 ", "#70 "),
		strings.ReplaceAll(status, "visible=true", "visible=false"),
		strings.ReplaceAll(status, "mode=freeform", "mode=multi-window"),
		strings.ReplaceAll(status, "10118:com.", "10118:other."),
		strings.Replace(status, "arknights/", "arknights.bilibili/", 1),
		strings.ReplaceAll(status, " t7}", " t8}"),
		status + "\nmCurrentFocus=null",
		status + "\nmFocusedApp=null",
	} {
		if _, ok := parseWindow(bad, testGame); ok {
			t.Fatalf("expected parseWindow failure for:\n%s", bad)
		}
	}
}

func TestPrepareConnectDoesNotLaunchAppsOrGames(t *testing.T) {
	e, _ := testEnv(t)
	opened := false
	e.openApp = func(context.Context, []string) (reply, error) {
		opened = true
		return okReply("")
	}
	var adbCalls [][]string
	e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
		adbCalls = append(adbCalls, slices.Clone(args))
		if slices.Equal(args, []string{"devices"}) {
			return okReply("List of devices attached\n127.0.0.1:6610\tdevice\n")
		}
		t.Fatalf("unexpected adb call: %v", args)
		return reply{}, nil
	}

	p := model.BlankProfile("test")
	p.Device["adb"] = "/fake/adb"
	p.Device["address"] = testTCP
	p.Device["launch"] = BlueStacksApp
	startup := model.NewTask("StartUp")
	startup.Params["start_game_enabled"] = true
	p.Tasks = []model.Task{startup}

	if err := e.prepare(context.Background(), nil, &p, "Connect", nil); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if opened {
		t.Fatal("Connect must never launch apps")
	}
	if len(adbCalls) != 1 {
		t.Fatalf("expected 1 adb devices call, got %v", adbCalls)
	}
	if p.Tasks[0].Params["start_game_enabled"] != true {
		t.Fatal("Connect must not mutate task params")
	}
}

func TestPrepareLaunchGameColdAndFullscreen(t *testing.T) {
	e, dir := testEnv(t)
	writeInstanceConf(t, e.instanceDir(), "Baklava64_u1.conf",
		"bst.instance.Baklava64_u1.status.adb_port=\"6610\"\n")
	layer := filepath.Join(dir, "layer")
	writeResourceLayer(t, layer, `{"packageName":{"Official":"com.hypergryph.arknights"}}`)

	var openArgs []string
	booted := false
	gameStarted := false
	menuOpen := false
	isFullscreen := false

	const (
		freeformStatus = "* Task{ac092f #7 type=standard A=10118:com.hypergryph.arknights U=0 visible=true visibleRequested=true mode=freeform translucent=false sz=1}\n" +
			"mCurrentFocus=Window{130b37b u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}\n" +
			"mFocusedApp=ActivityRecord{2953939 u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext t7}"
		caption = "Embedded{Caption of Task=7}, frame=[Rect(269, 113 - 1651, 161)]"
		menu    = "Additional view container of Task=7, frame=[Rect(1479, 161 - 1680, 473)]"
		row     = `<node index="0" resource-id="com.android.systemui:id/window_state_fullscreen_row" package="com.android.systemui" clickable="true" enabled="true" bounds="[1491,173][1668,245]"/>`
	)

	now := time.Unix(1000, 0)
	e.now = func() time.Time { return now }
	e.sleep = func(ctx context.Context, d time.Duration) error {
		now = now.Add(d)
		return ctx.Err()
	}
	e.openApp = func(_ context.Context, args []string) (reply, error) {
		openArgs = slices.Clone(args)
		booted = true
		return okReply("")
	}
	e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
		cmd := strings.Join(args, " ")
		switch {
		case cmd == "devices":
			if !booted {
				return okReply("List of devices attached\n")
			}
			return okReply("List of devices attached\n127.0.0.1:6610\tdevice\n")
		case cmd == "connect 127.0.0.1:6610":
			if !booted {
				return okReply("failed to connect to '127.0.0.1:6610': Connection refused")
			}
			return okReply("connected to 127.0.0.1:6610")
		case strings.HasSuffix(cmd, "getprop sys.boot_completed"):
			return okReply("1\n")
		case strings.HasSuffix(cmd, "pm path android"):
			return okReply("package:/system/framework/framework-res.apk\n")
		case strings.HasSuffix(cmd, "pm path com.bluestacks.polaris"):
			return okReply("package:/system/app/Polaris.apk\n")
		case strings.HasSuffix(cmd, "pm path com.hypergryph.arknights"):
			return okReply("package:/data/app/arknights/base.apk\n")
		case strings.Contains(cmd, "dumpsys activity activities com.hypergryph.arknights"):
			switch {
			case isFullscreen:
				return okReply(strings.ReplaceAll(freeformStatus, "freeform", "fullscreen"))
			case menuOpen:
				return okReply(freeformStatus + "\n" + caption + "\n" + menu)
			default:
				return okReply(freeformStatus + "\n" + caption)
			}
		case strings.Contains(cmd, focusQuery):
			if gameStarted {
				return okReply("  mCurrentFocus=Window{130b37b u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}\n")
			}
			return okReply("  mCurrentFocus=Window{abc u0 com.android.launcher/.Launcher}\n")
		case strings.Contains(cmd, "resolve-activity"):
			return okReply("priority=0\ncom.hypergryph.arknights/com.u8.sdk.U8UnityContext\n")
		case strings.Contains(cmd, "am start --activity-single-top"):
			gameStarted = true
			return okReply("Starting: Intent { cmp=com.hypergryph.arknights/com.u8.sdk.U8UnityContext }\n")
		case strings.Contains(cmd, "uiautomator dump"):
			return okReply(row)
		case cmd == "-s 127.0.0.1:6610 shell input tap 1579 137":
			menuOpen = true
			return okReply("")
		case cmd == "-s 127.0.0.1:6610 shell input tap 1579 209":
			isFullscreen = true
			return okReply("")
		default:
			t.Fatalf("unexpected adb command: %q", cmd)
			return reply{}, nil
		}
	}

	p := model.BlankProfile("bs")
	p.Device["adb"] = "/fake/adb"
	p.Device["address"] = "localhost:6610"
	p.Device["launch"] = BlueStacksApp
	p.Device["launch_hidden"] = true
	p.Device["bluestacks_fullscreen"] = true
	startup := model.NewTask("StartUp")
	startup.Params["start_game_enabled"] = true
	p.Tasks = []model.Task{startup}

	var logs []string
	err := e.prepare(context.Background(), []string{layer}, &p, "LaunchGame", func(s string) {
		logs = append(logs, s)
	})
	if err != nil {
		t.Fatalf("LaunchGame failed: %v", err)
	}
	if p.Device["address"] != testTCP {
		t.Fatalf("expected canonicalized address %q, got %v", testTCP, p.Device["address"])
	}
	if !slices.Contains(openArgs, "-j") || !slices.Contains(openArgs, "--vm=Baklava64_u1") ||
		!slices.Contains(openArgs, "--launch-package="+testGame) {
		t.Fatalf("unexpected open args: %v", openArgs)
	}
	if !gameStarted || !isFullscreen {
		t.Fatalf("gameStarted=%v isFullscreen=%v", gameStarted, isFullscreen)
	}
	if p.Tasks[0].Params["start_game_enabled"] != true {
		t.Fatal("LaunchGame must not alter task queue")
	}
	if !slices.Contains(logs, "明日方舟已切换至蓝叠全屏") {
		t.Fatalf("missing fullscreen log: %v", logs)
	}
}

func TestPrepareRunQueueScheduledBlueStacksDisablesFirstStartupOnly(t *testing.T) {
	for _, mode := range []string{"Run", "Queue", "Scheduled"} {
		t.Run(mode, func(t *testing.T) {
			e, dir := testEnv(t)
			writeInstanceConf(t, e.instanceDir(), "Baklava64_u1.conf",
				"bst.instance.Baklava64_u1.status.adb_port=\"6610\"\n")
			layer := filepath.Join(dir, "layer")
			writeResourceLayer(t, layer, `{"packageName":{"Official":"com.hypergryph.arknights"}}`)

			e.openApp = func(context.Context, []string) (reply, error) {
				t.Fatal("warm instance should not invoke openApp")
				return reply{}, nil
			}
			e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
				cmd := strings.Join(args, " ")
				switch {
				case cmd == "devices":
					return okReply("127.0.0.1:6610\tdevice\n")
				case strings.HasSuffix(cmd, "getprop sys.boot_completed"):
					return okReply("1")
				case strings.HasSuffix(cmd, "pm path android"),
					strings.HasSuffix(cmd, "pm path com.bluestacks.polaris"),
					strings.HasSuffix(cmd, "pm path com.hypergryph.arknights"):
					return okReply("package:/app.apk")
				case strings.Contains(cmd, focusQuery):
					return okReply("mCurrentFocus=Window{1 u0 com.hypergryph.arknights/.Main}")
				default:
					t.Fatalf("unexpected adb: %q", cmd)
					return reply{}, nil
				}
			}

			p := model.BlankProfile("bs")
			p.Device["adb"] = "/fake/adb"
			p.Device["address"] = testTCP
			p.Device["launch"] = BlueStacksApp
			disabled := model.NewTask("Fight")
			disabled.Enabled = false
			first := model.NewTask("StartUp")
			first.Params["start_game_enabled"] = true
			second := model.NewTask("StartUp")
			second.Params["start_game_enabled"] = true
			p.Tasks = []model.Task{disabled, first, second}

			if err := e.prepare(context.Background(), []string{layer}, &p, mode, nil); err != nil {
				t.Fatalf("%s failed: %v", mode, err)
			}
			if p.Tasks[1].Params["start_game_enabled"] != false {
				t.Fatal("expected first enabled StartUp to have start_game_enabled cleared")
			}
			if p.Tasks[2].Params["start_game_enabled"] != true {
				t.Fatal("later StartUp task must stay enabled for game launch")
			}
		})
	}
}

func TestPrepareRunPlayCoverAndGenericLaunch(t *testing.T) {
	t.Run("PlayCoverAutoLaunch", func(t *testing.T) {
		e, dir := testEnv(t)
		var opened []string
		var slept time.Duration
		e.openApp = func(_ context.Context, args []string) (reply, error) {
			opened = slices.Clone(args)
			return okReply("")
		}
		e.sleep = func(ctx context.Context, d time.Duration) error {
			slept = d
			return ctx.Err()
		}

		p := model.BlankProfile("play")
		p.Device["touch"] = "MacPlayTools"
		p.Device["client"] = "YoStarEN"
		p.Device["adb"] = ""
		p.Device["launch"] = ""
		p.Device["wait_seconds"] = json.Number("3")
		startup := model.NewTask("StartUp")
		startup.Params["start_game_enabled"] = true
		p.Tasks = []model.Task{startup}

		if err := e.prepare(context.Background(), nil, &p, "Run", nil); err != nil {
			t.Fatalf("PlayCover Run failed: %v", err)
		}
		wantPath := filepath.Join(dir, "Library", "Containers", "io.playcover.PlayCover", "Applications", "com.YoStarEN.Arknights.app")
		if !slices.Equal(opened, []string{wantPath}) {
			t.Fatalf("opened = %v, want [%s]", opened, wantPath)
		}
		if slept != 3*time.Second {
			t.Fatalf("slept = %v, want 3s", slept)
		}
	})

	t.Run("GenericAppHiddenLaunch", func(t *testing.T) {
		e, _ := testEnv(t)
		var opened []string
		e.openApp = func(_ context.Context, args []string) (reply, error) {
			opened = slices.Clone(args)
			return okReply("")
		}
		e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
			return okReply("127.0.0.1:5555\tdevice\n")
		}

		p := model.BlankProfile("mumu")
		p.Device["adb"] = "/fake/adb"
		p.Device["address"] = "127.0.0.1:5555"
		p.Device["launch"] = "/Applications/MuMuPlayer.app"
		p.Device["launch_hidden"] = true
		p.Device["wait_seconds"] = 2

		if err := e.prepare(context.Background(), nil, &p, "Queue", nil); err != nil {
			t.Fatalf("Generic launch failed: %v", err)
		}
		if !slices.Equal(opened, []string{"-g", "-j", "/Applications/MuMuPlayer.app"}) {
			t.Fatalf("opened = %v", opened)
		}
	})

	t.Run("VideoRecognitionOnlySkipsLaunchAndADB", func(t *testing.T) {
		e, _ := testEnv(t)
		e.openApp = func(context.Context, []string) (reply, error) {
			t.Fatal("VideoRecognition-only should not launch apps")
			return reply{}, nil
		}
		e.run = func(context.Context, time.Duration, string, ...string) (reply, error) {
			t.Fatal("VideoRecognition-only should not run ADB")
			return reply{}, nil
		}

		p := model.BlankProfile("video")
		p.Device["adb"] = "/fake/adb"
		p.Device["launch"] = "/Applications/MuMuPlayer.app"
		p.Tasks = []model.Task{model.NewTask("VideoRecognition")}

		if err := e.prepare(context.Background(), nil, &p, "Run", nil); err != nil {
			t.Fatalf("VideoRecognition-only failed: %v", err)
		}
	})
}

func TestTestModeGuardrailsAndRealFakeADB(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake-adb test runs on unix")
	}

	home := t.TempDir()
	fakeADB := filepath.Join(home, "fake-adb")
	script := `#!/bin/sh
case "$*" in
  devices)
    printf 'List of devices attached\nfixture\tdevice\n127.0.0.1:6610\tdevice\n'
    ;;
  "connect 127.0.0.1:6610")
    printf 'connected to 127.0.0.1:6610\n'
    ;;
  *)
    exit 1
    ;;
esac
`
	if err := os.WriteFile(fakeADB, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("MAA_MAC_HOME", home)
	t.Setenv("MAA_MAC_TEST", "1")

	// Allowed: Detect using MAA_MAC_HOME/fake-adb.
	out, err := Detect(context.Background(), map[string]any{
		"adb":     fakeADB,
		"address": testTCP,
	})
	if err != nil {
		t.Fatalf("Detect with fake-adb failed: %v", err)
	}
	if !strings.Contains(out, testTCP) || !strings.Contains(out, "fixture") {
		t.Fatalf("unexpected Detect output: %q", out)
	}

	// Allowed: Prepare Connect using MAA_MAC_HOME/fake-adb.
	p := model.BlankProfile("iso")
	p.Device["adb"] = fakeADB
	p.Device["address"] = testTCP
	if err := Prepare(context.Background(), nil, &p, "Connect", nil); err != nil {
		t.Fatalf("Prepare Connect with fake-adb failed: %v", err)
	}

	// Forbidden: real/system ADB path under MAA_MAC_TEST.
	if _, err := Detect(context.Background(), map[string]any{
		"adb":     "/opt/homebrew/bin/adb",
		"address": testTCP,
	}); err == nil {
		t.Fatal("expected error when using non-fake-adb under MAA_MAC_TEST")
	}

	// Forbidden: symlink named fake-adb under MAA_MAC_TEST.
	otherDir := t.TempDir()
	otherBin := filepath.Join(otherDir, "fake-adb")
	if err := os.WriteFile(otherBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Detect(context.Background(), map[string]any{
		"adb":     otherBin,
		"address": testTCP,
	}); err == nil {
		t.Fatal("expected error for fake-adb outside MAA_MAC_HOME")
	}

	symHome := t.TempDir()
	symADB := filepath.Join(symHome, "fake-adb")
	if err := os.Symlink(otherBin, symADB); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MAA_MAC_HOME", symHome)
	if _, err := Detect(context.Background(), map[string]any{
		"adb":     symADB,
		"address": testTCP,
	}); err == nil {
		t.Fatal("expected error for symlink fake-adb under MAA_MAC_TEST")
	}

	// Forbidden: launching an app under MAA_MAC_SMOKE.
	t.Setenv("MAA_MAC_HOME", home)
	t.Setenv("MAA_MAC_SMOKE", "1")
	fakeApp := filepath.Join(home, "Dummy.app")
	if err := os.MkdirAll(fakeApp, 0700); err != nil {
		t.Fatal(err)
	}
	p.Device["launch"] = fakeApp
	p.Device["wait_seconds"] = 0
	err = Prepare(context.Background(), nil, &p, "Run", nil)
	if err == nil || !strings.Contains(err.Error(), "测试模式下禁止启动外部应用") {
		t.Fatalf("expected app launch blocked under MAA_MAC_SMOKE, got: %v", err)
	}
}

func TestShellMetacharactersRejectedAndCancellationKillsSubprocess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix subprocess cancellation test")
	}

	// Configured paths with shell metacharacters must be rejected before execution.
	for _, bad := range []string{
		"/tmp/adb;touch /tmp/pwn",
		"/tmp/$(id)/adb",
		"/tmp/adb|cat",
		"/tmp/adb`id`",
		"relative/adb",
	} {
		if _, err := Detect(context.Background(), map[string]any{"adb": bad}); err == nil {
			t.Fatalf("expected rejection for adb path %q", bad)
		}
	}

	home := t.TempDir()
	hangingADB := filepath.Join(home, "fake-adb")
	if err := os.WriteFile(hangingADB, []byte("#!/bin/sh\nsleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MAA_MAC_HOME", home)
	t.Setenv("MAA_MAC_TEST", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Detect(ctx, map[string]any{
		"adb":     hangingADB,
		"address": testTCP,
	})
	elapsed := time.Since(start)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("hanging subprocess was not terminated promptly: %v", elapsed)
	}

	// Immediate cancellation before start.
	canceled, stop := context.WithCancel(context.Background())
	stop()
	if _, err := Detect(canceled, map[string]any{"adb": hangingADB, "address": testTCP}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestBlueStacksWaitAndroidRetriesCommandTimeoutsUntilReadyOrBootTimeout(t *testing.T) {
	e, dir := testEnv(t)
	writeInstanceConf(t, e.instanceDir(), "Baklava64_u1.conf",
		"bst.instance.Baklava64_u1.status.adb_port=\"6610\"\n")

	attempts := 0
	e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
		cmd := strings.Join(args, " ")
		switch {
		case cmd == "devices":
			attempts++
			if attempts <= 2 {
				return reply{}, errCommandTimeout
			}
			return okReply("127.0.0.1:6610\tdevice\n")
		case strings.HasSuffix(cmd, "getprop sys.boot_completed"):
			return okReply("1")
		case strings.HasSuffix(cmd, "pm path android"), strings.HasSuffix(cmd, "pm path com.bluestacks.polaris"):
			return okReply("package:/app.apk")
		default:
			return reply{}, errCommandTimeout
		}
	}

	p := model.BlankProfile("bs")
	p.Device["adb"] = "/fake/adb"
	p.Device["address"] = testTCP
	p.Device["launch"] = BlueStacksApp
	if err := e.prepare(context.Background(), []string{dir}, &p, "Run", nil); err != nil {
		t.Fatalf("expected recovery after transient command timeout, got: %v", err)
	}

	// Now verify boot timeout fires cleanly when never ready.
	e.bootTimeout = 25 * time.Millisecond
	e.pollInterval = 5 * time.Millisecond
	e.sleep = sleepContext
	e.run = func(ctx context.Context, _ time.Duration, _ string, _ ...string) (reply, error) {
		if ctx.Err() != nil {
			return reply{}, ctx.Err()
		}
		return reply{}, errCommandTimeout
	}
	err := e.prepare(context.Background(), []string{dir}, &p, "Run", nil)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected boot timeout error, got: %v", err)
	}
}

func TestPrepareEdgeCasesAndErrors(t *testing.T) {
	t.Run("InvalidModeAndNilProfile", func(t *testing.T) {
		e, _ := testEnv(t)
		if err := e.prepare(context.Background(), nil, nil, "Connect", nil); err == nil {
			t.Fatal("expected error for nil profile")
		}
		p := model.BlankProfile("x")
		if err := e.prepare(context.Background(), nil, &p, "UnknownMode", nil); err == nil {
			t.Fatal("expected error for unknown mode")
		}
	})

	t.Run("DetectPlayCoverSkipsADB", func(t *testing.T) {
		e, _ := testEnv(t)
		e.run = func(context.Context, time.Duration, string, ...string) (reply, error) {
			t.Fatal("PlayCover Detect must not run ADB")
			return reply{}, nil
		}
		out, err := e.detect(context.Background(), map[string]any{
			"touch": "MacPlayTools",
			"adb":   "",
		})
		if err != nil || !strings.Contains(out, "PlayCover") {
			t.Fatalf("out=%q err=%v", out, err)
		}
	})

	t.Run("ConnectHostnameToleranceVsNumericFailure", func(t *testing.T) {
		e, _ := testEnv(t)
		e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
			if args[0] == "connect" {
				return okReply("connected to 127.0.0.1:6610")
			}
			return okReply("List of devices attached\n127.0.0.1:6610\tdevice\n")
		}
		p := model.BlankProfile("host")
		p.Device["adb"] = "/fake/adb"
		p.Device["address"] = "localhost:6610"
		if err := e.prepare(context.Background(), nil, &p, "Connect", nil); err != nil {
			t.Fatalf("hostname address should pass through to MaaCore: %v", err)
		}

		e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
			if args[0] == "connect" {
				return okReply("failed to connect to '127.0.0.1:6610': Connection refused")
			}
			return okReply("List of devices attached\n")
		}
		p.Device["address"] = testTCP
		if err := e.prepare(context.Background(), nil, &p, "Connect", nil); err == nil || !strings.Contains(err.Error(), "拒绝") {
			t.Fatalf("numeric refused address should fail Connect, got: %v", err)
		}
	})

	t.Run("LaunchGameRequiresBlueStacksAndInstalledGame", func(t *testing.T) {
		e, dir := testEnv(t)
		p := model.BlankProfile("plain")
		p.Device["touch"] = "MacPlayTools"
		p.Device["adb"] = ""
		if err := e.prepare(context.Background(), nil, &p, "LaunchGame", nil); err == nil || !strings.Contains(err.Error(), "蓝叠") {
			t.Fatalf("expected BlueStacks requirement error, got: %v", err)
		}

		writeInstanceConf(t, e.instanceDir(), "Baklava64_u1.conf",
			"bst.instance.Baklava64_u1.status.adb_port=\"6610\"\n")
		layer := filepath.Join(dir, "layer")
		writeResourceLayer(t, layer, `{"packageName":{"Official":"com.hypergryph.arknights"}}`)

		e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
			cmd := strings.Join(args, " ")
			switch {
			case cmd == "devices":
				return okReply("127.0.0.1:6610\tdevice\n")
			case strings.HasSuffix(cmd, "getprop sys.boot_completed"):
				return okReply("1")
			case strings.HasSuffix(cmd, "pm path android"), strings.HasSuffix(cmd, "pm path com.bluestacks.polaris"):
				return okReply("package:/sys.apk")
			case strings.HasSuffix(cmd, "pm path com.hypergryph.arknights"):
				return reply{Success: false, Text: ""}, nil
			default:
				t.Fatalf("unexpected cmd: %q", cmd)
				return reply{}, nil
			}
		}

		bs := model.BlankProfile("bs")
		bs.Device["adb"] = "/fake/adb"
		bs.Device["address"] = testTCP
		bs.Device["launch"] = BlueStacksApp
		err := e.prepare(context.Background(), []string{layer}, &bs, "LaunchGame", nil)
		if err == nil || !strings.Contains(err.Error(), "未安装") {
			t.Fatalf("expected uninstalled game error, got: %v", err)
		}
	})

	t.Run("LaunchAppWaitCanBeCanceled", func(t *testing.T) {
		e, _ := testEnv(t)
		e.sleep = sleepContext
		ctx, cancel := context.WithCancel(context.Background())
		e.openApp = func(context.Context, []string) (reply, error) {
			cancel()
			return okReply("")
		}

		p := model.BlankProfile("mumu")
		p.Device["adb"] = "/fake/adb"
		p.Device["address"] = "127.0.0.1:5555"
		p.Device["launch"] = "/Applications/MuMuPlayer.app"
		p.Device["wait_seconds"] = 30

		err := e.prepare(ctx, nil, &p, "Run", nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled during wait_seconds, got: %v", err)
		}
	})
}
