package device

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

const (
	testBootID = "60af29d0-5192-4ca9-9907-c5a453c428e9"
	stalled    = testBootID + "\n2745\n 2840 D [UnityGfxDeviceW]\nPhysical size: 1920x1080\n2044182088 8294416\n  mCurrentFocus=Window{f3a49ee u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}\n"
)

func testPNG(t *testing.T, w, h int) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestBattleStallNeedsConsecutiveEvidence(t *testing.T) {
	if NewBattleWatch(map[string]any{"touch": "MacPlayTools"}) != nil {
		t.Fatal("PlayCover should not use ADB")
	}
	for _, change := range [][2]string{
		{" D ", " S "}, {"UnityGfxDeviceW", "UnityMain"}, {"2044182088", "0"}, {"8294416", "0"},
		{"8294416", "1234"}, {"8294416", "8294400"}, {"8294416", "8294415"},
		{"arknights/", "arknights.bilibili/"}, {"2745", "2745 999"}, {"mCurrentFocus", "mFocusedApp"},
		{testBootID, "bad boot"},
	} {
		if got := parseStall(strings.Replace(stalled, change[0], change[1], 1), androidGames["Official"]); got.pid != "" {
			t.Errorf("accepted %v", change)
		}
	}
	multiStalled := testBootID + "\n2745\n 2840 D [UnityGfxDeviceW]\n" +
		"Physical size: 720x1280\nOverride size: 1080x1920\n2044182088 8294412\n" +
		"  Display: mDisplayId=2\n  mCurrentFocus=null\n  mFocusedApp=null\n" +
		"  Display: mDisplayId=0 (organized)\n" +
		"  mCurrentFocus=Window{f3a49ee u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}\n" +
		"  mFocusedApp=ActivityRecord{e7ba308 u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext t10}\n"
	if got := parseStall(multiStalled, androidGames["Official"]); got != (stalledFrame{testBootID, "2745", "2840", "2044182088", "8294412", 1080, 1920}) {
		t.Fatalf("multi-display stall = %+v", got)
	}
	if got := parseStall(multiStalled+"unexpected\n", androidGames["Official"]); got.pid != "" {
		t.Fatalf("accepted trailing garbage: %+v", got)
	}
	nonDefaultStalled := testBootID + "\n2745\n 2840 D [UnityGfxDeviceW]\nPhysical size: 1920x1080\n2044182088 8294416\n" +
		"  Display: mDisplayId=2\n" +
		"  mCurrentFocus=Window{f3a49ee u0 com.hypergryph.arknights/com.u8.sdk.U8UnityContext}\n" +
		"  Display: mDisplayId=0 (organized)\n  mCurrentFocus=null\n"
	if got := parseStall(nonDefaultStalled, androidGames["Official"]); got.pid != "" {
		t.Fatalf("accepted non-default display stall: %+v", got)
	}
	for _, change := range []string{testBootID, "2745", "2840", "2044182088", "offline", "delayed"} {
		t.Run(change, func(t *testing.T) {
			now := time.Unix(1000, 0)
			text := stalled
			w := NewBattleWatch(map[string]any{"address": "fixture"})
			w.env.now = func() time.Time { return now }
			w.env.checkADBFile = func(string) error { return nil }
			w.env.run = func(context.Context, time.Duration, string, ...string) (reply, error) {
				if text == "offline" {
					return reply{}, errors.New("offline")
				}
				return reply{Success: true, Text: text}, nil
			}
			for i := 0; i < 7; i++ {
				if i == 5 {
					switch change {
					case "offline":
						text = "offline"
					case "delayed":
						now = now.Add(time.Minute)
					case testBootID:
						text = strings.Replace(stalled, testBootID, "11111111-2222-3333-4444-555555555555", 1)
					default:
						text = strings.Replace(stalled, change, "1234", 1)
					}
				}
				if w.Frozen(t.Context()) {
					t.Fatal("discontinuous data caused restart")
				}
				now = now.Add(15 * time.Second)
				text = stalled
			}
		})
	}
}

func TestBattleRestartVerifiesGame(t *testing.T) {
	now := time.Unix(1000, 0)
	w := NewBattleWatch(map[string]any{"address": "emulator-5564", "avd_name": "Test_CN"})
	w.env.now = func() time.Time { return now }
	w.env.checkADBFile = func(string) error { return nil }
	const pkg = "com.hypergryph.arknights"
	const component = pkg + "/com.u8.sdk.U8UnityContext"
	sample := stalled
	launcher := component
	avdName := "Test_CN"
	bootID := testBootID
	pid := "2745"
	readyFocus := "  Display: mDisplayId=2\n  mCurrentFocus=null\n  Display: mDisplayId=0 (organized)\n  mCurrentFocus=Window{f3a49ee u0 " + component + "}"
	shot := testPNG(t, 1080, 1920)
	restarts, checks := 0, 0
	w.env.run = func(ctx context.Context, d time.Duration, path string, args ...string) (reply, error) {
		if len(args) < 3 || args[0] != "-s" || args[1] != "emulator-5564" || d <= 0 {
			t.Fatal(args, d)
		}
		if strings.Join(args[2:], " ") == "emu avd name" {
			return okReply(avdName + "\nOK")
		}
		if strings.Join(args[2:], " ") == "exec-out screencap -p" {
			return okReply(shot)
		}
		if args[2] != "shell" || len(args) != 4 {
			t.Fatal(args)
		}
		answer := reply{Success: true}
		switch cmd := args[3]; {
		case strings.HasPrefix(cmd, "p=$(pidof "+pkg+")"):
			checks++
			answer.Text = sample
		case strings.HasPrefix(cmd, "cmd package resolve-activity "):
			answer.Text = launcher
		case cmd == "am start -S -n "+component:
			restarts++
		case strings.HasPrefix(cmd, "b=$(cat /proc/sys/kernel/random/boot_id)"):
			answer.Text = bootID + "\n" + pid + "\n" + readyFocus
		default:
			t.Fatal(cmd)
		}
		return answer, nil
	}
	for i := 0; i < 90; i++ {
		if w.Frozen(t.Context()) {
			t.Fatal("early detection", i)
		}
		now = now.Add(time.Second)
	}
	if !w.Frozen(t.Context()) || checks != 7 {
		t.Fatal("missed freeze", checks)
	}
	avdName = "Other_AVD"
	if w.Restart(t.Context()) == nil || restarts != 0 {
		t.Fatal("restarted wrong AVD")
	}
	avdName = "Test_CN"
	sample = strings.Replace(stalled, "2044182088", "222", 1)
	if w.Restart(t.Context()) == nil || restarts != 0 {
		t.Fatal("ignored changed frame")
	}
	sample = stalled
	launcher = "another.app/.Main"
	if w.Restart(t.Context()) == nil || restarts != 0 {
		t.Fatal("foreign launcher")
	}
	launcher = component
	shot = "corrupt-png"
	if w.Restart(t.Context()) == nil || restarts != 0 {
		t.Fatal("restarted on corrupt screenshot")
	}
	shot = testPNG(t, 640, 480)
	if w.Restart(t.Context()) == nil || restarts != 0 {
		t.Fatal("restarted on wrong screenshot dimensions")
	}
	shot = testPNG(t, 1080, 1920)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if w.Restart(ctx) == nil || restarts != 0 {
		t.Fatal("ignored cancel")
	}
	if err := w.Restart(t.Context()); err != nil || restarts != 1 {
		t.Fatal(err, restarts)
	}
	if w.Ready(t.Context()) {
		t.Fatal("old process still foreground")
	}
	pid = "5123"
	bootID = "99999999-9999-9999-9999-999999999999"
	if w.Ready(t.Context()) {
		t.Fatal("accepted rebooted session")
	}
	bootID = testBootID
	avdName = "Other_AVD"
	if w.Ready(t.Context()) {
		t.Fatal("accepted wrong AVD in Ready")
	}
	avdName = "Test_CN"
	readyFocus = "  Display: mDisplayId=2\n  mCurrentFocus=Window{f3a49ee u0 " + component + "}\n  Display: mDisplayId=0 (organized)\n  mCurrentFocus=null"
	if w.Ready(t.Context()) {
		t.Fatal("accepted non-default display in Ready")
	}
	readyFocus = "  Display: mDisplayId=2\n  mCurrentFocus=null\n  Display: mDisplayId=0 (organized)\n  mCurrentFocus=Window{f3a49ee u0 " + component + "}"
	if !w.Ready(t.Context()) {
		t.Fatal("missing new game")
	}
	w.Reset()
	if w.Frozen(t.Context()) {
		t.Fatal("stale state")
	}
}
