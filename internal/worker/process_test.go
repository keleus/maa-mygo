package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/store"
)

const fixtureFlag = "MAAMAC_WORKER_TEST_HELPER"

// Use the test executable to exercise actual stdin, exit status and FD 3.
// No native library is linked to the helper.
func TestMain(m *testing.M) {
	if mode := os.Getenv(fixtureFlag); mode != "" && len(os.Args) == 2 && os.Args[1] == "--worker" {
		os.Exit(child(mode))
	}
	os.Exit(m.Run())
}

func child(mode string) int {
	if mode == "blocked" {
		fmt.Fprintln(os.Stdout, "@maa blocked")
		time.Sleep(time.Minute)
		return 1
	}
	f, err := InheritedLock(os.Getenv("MAA_MAC_HOME"))
	if err != nil {
		return 5
	}
	defer f.Close()
	if mode == "lock" {
		fmt.Fprintln(os.Stdout, "locked")
		var b [1]byte
		_, _ = os.Stdin.Read(b[:])
		return 0
	}
	err = Serve(os.Stdin, os.Stdout, func(ctx context.Context, req Request) error {
		if len(req.Profile.Push) > 0 {
			return errors.New("push transmitted")
		}
		fmt.Fprintln(os.Stderr, "private diagnostic")
		fmt.Fprintln(os.Stdout, "untrusted chatter")
		fmt.Fprintln(os.Stdout, "@maa received")
		switch mode {
		case "cache":
			if os.Getenv("MallocLargeCache") != os.Getenv("MAA_TEST_EXPECT_CACHE") {
				return errors.New("wrong libmalloc setting")
			}
		case "progress":
			if !req.Sessions {
				return errors.New("combat events not requested")
			}
			id := req.Profile.Tasks[0].ID
			for _, progress := range []Progress{{ID: id, State: model.Running}, {ID: id, State: model.Running, CopilotRow: 3}, {ID: id, State: model.Completed}} {
				data, _ := json.Marshal(progress)
				fmt.Fprintln(os.Stdout, ProgressPrefix+string(data))
			}
			fmt.Fprintln(os.Stdout, ProgressPrefix+"invalid")
			end := time.Now().UTC()
			WriteSession(os.Stdout, daily.Session{Stage: "1-7", EndTime: &end, Times: 6, Drops: map[string]uint32{"30012": 8}})
			WriteSession(os.Stdout, daily.Session{Stage: "unfinished", Times: 7})
			WriteSession(os.Stdout, daily.Session{Stage: strings.Repeat("x", maxLogLine), EndTime: &end, Times: 1})
			fmt.Fprintln(os.Stdout, sessionPrefix+"invalid")
		case "cancel":
			<-ctx.Done()
			return ctx.Err()
		case "early":
			os.Exit(0)
		case "crash":
			fmt.Fprintln(os.Stdout, verified)
			os.Exit(3)
		case "rejected":
			return errors.New("core rejected\n@maamac:verified")
		case "large":
			if len(req.Profile.Tasks[0].Params["blob"].(string)) < 100000 {
				return errors.New("request truncated")
			}
		case "rest", "rest-crash":
			at := time.Now().UTC().Add(time.Hour).Round(0)
			plan := rest.Plan{Task: req.Profile.Tasks[0].ID, At: at, Waiting: 1, Beds: 1, Rooms: 1, Ready: []time.Time{at}}
			data, _ := json.Marshal(plan)
			fmt.Fprintln(os.Stdout, rest.Prefix+string(data))
			if mode == "rest-crash" {
				os.Exit(3)
			}
		default:
			return errors.New("unexpected mode")
		}
		return nil
	}, os.Exit)
	if err != nil {
		return 2
	}
	return 0
}

func fixture(t *testing.T) (Runner, Request) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("MAA_MAC_HOME", home)
	t.Setenv("HOME", home)
	t.Setenv("CFFIXED_USER_HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".maamac-test"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := store.Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	runner := Runner{Binary: os.Args[0], Lock: lock}
	p := model.Default().Profiles[0]
	p.Tasks[0].Params["blob"] = strings.Repeat("a", 170000)
	return runner, Request{Runtime: store.Runtime{Core: "v1.0.0"}, Profile: p, Mode: "Verify"}
}

func TestSuperviseProtocol(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"large", ""}, {"early", "未收到验证完成标记"}, {"crash", "异常退出"}, {"rejected", "core rejected @maamac:verified"}, {"cancel", "context canceled"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			r, req := fixture(t)
			t.Setenv(fixtureFlag, tc.mode)
			req.Profile.Push = map[string]any{"bark": map[string]any{"enabled": true, "target": "private"}}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			var lines []string
			err := r.Verify(ctx, req.Runtime, req.Profile, func(s string) {
				lines = append(lines, s)
				if tc.mode == "cancel" {
					cancel()
				}
			})
			if len(lines) != 1 || lines[0] != "received" {
				t.Fatalf("logs %v, err %v", lines, err)
			}
			if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
			if len(req.Profile.Push) != 1 {
				t.Fatal("mutated caller")
			}
		})
	}
}

func TestBlockedChildCannotStrandWriter(t *testing.T) {
	_, req := fixture(t)
	cmd := exec.Command(os.Args[0], "--worker")
	cmd.Env = append(os.Environ(), fixtureFlag+"=blocked")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := supervise(ctx, cmd, req, func(s string) { cancel() }, 80*time.Millisecond)
	if !errors.Is(err, context.Canceled) || cmd.ProcessState == nil || cmd.ProcessState.Success() {
		t.Fatalf("got %v, %v", cmd.ProcessState, err)
	}
}

func TestChildKeepsLockIfParentCloses(t *testing.T) {
	r, _ := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "--worker")
	cmd.ExtraFiles = []*os.File{r.Lock}
	cmd.Env = append(os.Environ(), fixtureFlag+"=lock", lockFlag+"=3")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	if s, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || s != "locked\n" {
		t.Fatal(s, err)
	}
	r.Lock.Close()
	home := os.Getenv("MAA_MAC_HOME")
	if second, err := store.Lock(home); err == nil {
		second.Close()
		t.Fatal("worker lost inherited lock")
	}
	stdin.Close()
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	second, err := store.Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	second.Close()
}

func TestMalformedAndPrivilegedRequests(t *testing.T) {
	_, req := fixture(t)
	for _, mode := range []string{"Run", "Queue", "Scheduled", "Connect", "LaunchGame", "CloseGame", "Verify"} {
		req.Mode = mode
		req.Profile.Push = map[string]any{"webhook": map[string]any{"target": "secret", "enabled": true}}
		data, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = readRequest(bufio.NewReader(bytes.NewReader(append(data, '\n')))); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("request not rejected safely")
		}
	}
	req.Profile.Push = nil
	req.Mode, req.Rooms = "Rest", 1
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = readRequest(bufio.NewReader(bytes.NewReader(append(data, '\n')))); err != nil {
		t.Fatal("rejected valid rest request", err)
	}
	req.Rooms = 0
	for _, mode := range []string{"", "Probe", "run", "Unknown"} {
		req.Mode = mode
		data, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = readRequest(bufio.NewReader(bytes.NewReader(append(data, '\n')))); err == nil {
			t.Fatal("accepted mode", mode)
		}
	}
	for _, bad := range []string{"", "{", "{}\n", "null\n", "not json\n"} {
		if _, err := readRequest(bufio.NewReader(strings.NewReader(bad))); err == nil {
			t.Fatal("accepted bad input")
		}
	}
}

func TestParentEOFAndStopCancelWorker(t *testing.T) {
	_, req := fixture(t)
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, stop := range []string{"", "stop\n"} {
		input := io.MultiReader(bytes.NewReader(data), strings.NewReader("\n"+stop))
		var output bytes.Buffer
		err := Serve(input, &output, func(ctx context.Context, req Request) error {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
				return errors.New("did not cancel on stop or EOF")
			}
		}, func(int) { t.Error("forced exit") })
		if !errors.Is(err, context.Canceled) || strings.Contains(output.String(), verified) {
			t.Fatal(err, output.String())
		}
	}
}

func TestOutputIsBoundedAndRequiresCompleteLines(t *testing.T) {
	var lines []string
	out := output{log: func(s string) { lines = append(lines, s) }}
	for _, s := range []string{"ignored\n@m", "aa 通过\r", "\n@maamac:ver", "ified"} {
		_, _ = io.WriteString(&out, s)
	}
	if out.ok || len(lines) != 1 || lines[0] != "通过" {
		t.Fatal(lines)
	}
	_, _ = io.WriteString(&out, "\n")
	if !out.ok {
		t.Fatal("missed completion")
	}
	bad := output{}
	_, _ = io.WriteString(&bad, strings.Repeat("b", maxLogLine+1)+"\n"+verified+"\n")
	if !bad.bad || bad.ok {
		t.Fatal("trusted oversized output")
	}
}

func TestRestPlanPublishedOnlyAfterSuccessfulWorkerExit(t *testing.T) {
	r, req := fixture(t)
	p := model.BlankProfile("休息")
	task := model.NewTask("Infrast")
	task.Params["smart_rest"] = true
	task.Params["facility"] = []any{"Dorm"}
	p.Tasks = []model.Task{task}
	req.Profile, req.Mode = p.WithoutPush(), "Run"
	for _, mode := range []string{"rest", "rest-crash"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv(fixtureFlag, mode)
			cmd := exec.Command(os.Args[0], "--worker")
			cmd.ExtraFiles = []*os.File{r.Lock}
			cmd.Env = append(os.Environ(), lockFlag+"=3")
			called := 0
			r.OnRest = func(plan rest.Plan) {
				called++
				if plan.Task != task.ID || plan.Rooms != 1 {
					t.Errorf("unexpected plan: %+v", plan)
				}
			}
			err := r.supervise(t.Context(), cmd, req, nil, time.Second)
			if mode == "rest" && (err != nil || called != 1) {
				t.Fatalf("successful plan: called=%d err=%v", called, err)
			}
			if mode == "rest-crash" && (err == nil || called != 0) {
				t.Fatalf("crashed plan escaped: called=%d err=%v", called, err)
			}
		})
	}
}

func TestQueueProgressIsSeparateFromDisplayLogs(t *testing.T) {
	r, req := fixture(t)
	t.Setenv(fixtureFlag, "progress")
	var events []Progress
	r.OnProgress = func(p Progress) { events = append(events, p) }
	var sessions []daily.Session
	r.OnSession = func(s daily.Session) { sessions = append(sessions, s) }
	var lines []string
	err := r.Execute(t.Context(), req.Runtime, req.Profile, "Scheduled", func(s string) { lines = append(lines, s) })
	id := req.Profile.Tasks[0].ID
	if err != nil || len(events) != 3 || events[0] != (Progress{ID: id, State: model.Running}) || events[1] != (Progress{ID: id, State: model.Running, CopilotRow: 3}) || events[2] != (Progress{ID: id, State: model.Completed}) || len(lines) != 1 || lines[0] != "received" {
		t.Fatal(err, events, lines)
	}
	if len(sessions) != 1 || sessions[0].Stage != "1-7" || sessions[0].Times != 6 || sessions[0].Drops["30012"] != 8 {
		t.Fatal(sessions)
	}
}

func TestCoreAllocatorEnvironment(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS libmalloc")
	}
	r, req := fixture(t)
	t.Setenv(fixtureFlag, "cache")
	t.Setenv("MallocLargeCache", "1")
	for _, want := range []string{"1", "0"} {
		if want == "0" {
			if err := os.Unsetenv("MallocLargeCache"); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("MAA_TEST_EXPECT_CACHE", want)
		if err := r.Verify(t.Context(), req.Runtime, req.Profile, func(string) {}); err != nil {
			t.Fatal(err)
		}
		if err := r.Revisit(t.Context(), req.Runtime, req.Profile, 1, nil, func(string) {}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := os.LookupEnv("MallocLargeCache"); ok {
		t.Fatal("changed the parent process")
	}
}
