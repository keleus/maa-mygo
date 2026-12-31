package device

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

const avdList = "List of devices attached\n"

func avdProfile() model.Profile {
	p := model.BlankProfile("avd")
	p.Device["address"], p.Device["avd_name"] = "emulator-5564", "Test_CN"
	p.Device["launch_hidden"] = true
	p.Tasks = []model.Task{model.NewTask("StartUp")}
	p.Tasks[0].Params["start_game_enabled"] = true
	return p
}

func TestAVDColdBootAndReuse(t *testing.T) {
	e, dir := testEnv(t)
	writeResourceLayer(t, dir, `{"packageName":{"Official":"com.hypergryph.arknights"}}`)
	sdk := filepath.Join(dir, "Library", "Android", "sdk")
	t.Setenv("ANDROID_HOME", "")
	t.Setenv("ANDROID_SDK_ROOT", "")
	path := filepath.Join(sdk, "emulator", "emulator")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0700); err != nil {
		t.Fatal(err)
	}
	starts, polls, bootChecks, launches := 0, 0, 0, 0
	e.startAVD = func(prog string, args ...string) (<-chan error, error) {
		starts++
		wantPrefix := []string{"-avd", "Test_CN", "-port", "5564", "-no-boot-anim", "-no-snapshot", "-no-metrics"}
		wantSuffix := []string{"-no-window", "-no-audio"}
		okBase := slices.Equal(args, append(slices.Clone(wantPrefix), wantSuffix...))
		okGRPC := slices.Equal(args, append(append(slices.Clone(wantPrefix), "-grpc", "8559", "-grpc-use-token"), wantSuffix...))
		if prog != path || (!okBase && !okGRPC) || starts > 1 {
			t.Fatalf("unexpected invocation %s %v", prog, args)
		}
		return make(chan error), nil
	}
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		cmd := strings.Join(args, " ")
		switch {
		case prog == path && cmd == "-list-avds":
			return okReply("Test_CN\nOther\n")
		case cmd == "devices":
			polls++
			switch polls {
			case 1, 2:
				return okReply(avdList)
			case 3:
				return okReply(avdList + "emulator-5564\toffline")
			default:
				return okReply(avdList + "emulator-5564\tdevice")
			}
		case cmd == "-s emulator-5564 emu avd name":
			if starts == 0 {
				return reply{}, nil
			}
			return okReply("Test_CN\r\nOK\r\n")
		case cmd == "-s emulator-5564 shell getprop sys.boot_completed":
			bootChecks++
			if bootChecks == 1 {
				return okReply("0")
			}
			return okReply("1")
		case cmd == "-s emulator-5564 shell pm path android":
			if bootChecks == 2 {
				return reply{}, nil
			}
			return okReply("package:/system/framework/framework-res.apk")
		case cmd == "-s emulator-5564 shell pm path "+testGame:
			if bootChecks < 3 {
				t.Fatal("launched before package manager ready")
			}
			return okReply("package:/game.apk")
		case cmd == "-s emulator-5564 shell "+focusQuery:
			if launches == 0 {
				return okReply("")
			}
			return okReply("  Display: mDisplayId=2\n  mCurrentFocus=null\n  mFocusedApp=null\n  Display: mDisplayId=0 (organized)\n  mCurrentFocus=Window{1 u0 " + testGame + "/.Main}\n")
		case strings.Contains(cmd, "resolve-activity"):
			return okReply(testGame + "/.Main")
		case strings.Contains(cmd, "am start") && strings.HasSuffix(cmd, "-n "+testGame+"/.Main"):
			launches++
			return okReply("")
		}
		t.Fatalf("unexpected command %s", cmd)
		return reply{}, nil
	}
	for _, mode := range []string{"Scheduled", "LaunchGame", "Queue", "Run", "Connect"} {
		p := avdProfile()
		if err := e.prepare(t.Context(), []string{dir}, &p, mode, nil); err != nil {
			t.Fatal(mode, err)
		}
		if p.Tasks[0].Params["start_game_enabled"] != (mode == "LaunchGame" || mode == "Connect") {
			t.Fatal("unexpected StartUp mutation", mode)
		}
	}
	if starts != 1 || launches != 1 {
		t.Fatal(starts, launches)
	}
}

func TestAVDGuardrails(t *testing.T) {
	for _, tc := range []struct{ mode, listing, name, other, want string }{
		{"Scheduled", "emulator-5564 device", "Other", "", "不符"},
		{"Queue", "", "Other", "", "占用"},
		{"Run", "emulator-5554 device", "", "Test_CN", "已在 emulator-5554"},
		{"Scheduled", "emulator-5564 unauthorized", "", "", "允许"},
		{"Queue", "", "", "", "测试模式"},
		{"Connect", "", "", "", "无法确认"},
		{"Connect", "", "Other", "", "不符"},
	} {
		t.Run(tc.mode+tc.want, func(t *testing.T) {
			e, _ := testEnv(t)
			e.testMode = func() bool { return true }
			e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
				switch strings.Join(args, " ") {
				case "devices":
					return okReply(avdList + tc.listing)
				case "-s emulator-5564 emu avd name":
					return okReply(tc.name + "\nOK")
				case "-s emulator-5554 emu avd name":
					return okReply(tc.other + "\nOK")
				}
				t.Fatalf("unexpected command %v", args)
				return reply{}, nil
			}
			p := avdProfile()
			p.Tasks = []model.Task{model.NewTask("Fight")}
			if err := e.prepare(t.Context(), nil, &p, tc.mode, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
}

func TestAVDOfflineAndCancel(t *testing.T) {
	e, _ := testEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
		if !slices.Equal(args, []string{"devices"}) {
			t.Fatal(args)
		}
		return okReply(avdList + "emulator-5564 offline")
	}
	e.sleep = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	p := avdProfile()
	p.Tasks = []model.Task{model.NewTask("VideoRecognition")}
	if err := e.prepare(ctx, nil, &p, "Queue", nil); err != nil || ctx.Err() != nil {
		t.Fatal("video started device", err)
	}
	p.Tasks = []model.Task{model.NewTask("Fight")}
	if err := e.prepare(ctx, nil, &p, "Scheduled", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDetectAVDNameWithoutLaunching(t *testing.T) {
	e, _ := testEnv(t)
	e.run = func(_ context.Context, _ time.Duration, _ string, args ...string) (reply, error) {
		switch strings.Join(args, " ") {
		case "devices":
			return okReply(avdList + "emulator-5564 device")
		case "-s emulator-5564 emu avd name":
			return okReply("Arknights_CN\r\nOK\r\n")
		}
		t.Fatalf("unexpected command %v", args)
		return reply{}, nil
	}
	p := avdProfile()
	if _, err := e.detect(t.Context(), p.Device); err == nil || !strings.Contains(err.Error(), "不符") {
		t.Fatal(err)
	}
	p.Device["avd_name"] = ""
	if text, err := e.detect(t.Context(), p.Device); err != nil || !strings.Contains(text, "Arknights_CN") {
		t.Fatal(text, err)
	}
}
