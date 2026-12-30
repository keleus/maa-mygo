package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/update"
	"github.com/keleus/maa-mygo/internal/worker"
)

func clockFixture(t *testing.T) (*service, time.Time) {
	t.Helper()
	t.Setenv("MAA_MAC_TEST", "1")
	home, file, cfg := prepare(t)
	now := time.Date(2026, 12, 21, 13, 0, 30, 0, time.Local)
	cfg.Profiles[0].Timers = cfg.Profiles[0].Timers[:1]
	cfg.Profiles[0].Timers[0].Time = "13:00"
	cfg.Profiles[0].Timers[0].Days = [7]bool{true, true, true, true, true, true, true}
	cfg.Profiles[0].Timers[0].Once = true
	cfg.Profiles[0].Tasks[0].Params["stage"] = "1-7"
	cfg.AutoCore, cfg.AutoResource, cfg.AutoClient = false, false, false
	cfg.Onboarding = "complete"
	if err := file.Save(cfg); err != nil {
		t.Fatal(err)
	}
	s := newService(home, file, cfg, worker.Runner{})
	t.Cleanup(s.close)
	return s, now
}
func waitOperation(t *testing.T, s *service) {
	t.Helper()
	s.mu.Lock()
	op := s.active
	s.mu.Unlock()
	if op != nil {
		select {
		case <-op.done:
		case <-time.After(4 * time.Second):
			t.Fatal("operation did not finish")
		}
	}
}
func TestTickClaimsOnceAndSavesBeforeRunning(t *testing.T) {
	s, now := clockFixture(t)
	var calls int
	s.performRun = func(ctx context.Context, p model.Profile, mode string, r *rest.Revisit, log func(string)) error {
		calls++
		if mode != "Scheduled" || len(p.Tasks) != 1 || len(p.Timers) != 0 || r != nil {
			t.Error("unexpected scheduled task")
		}
		if timer := s.editor.settings().Profiles[0].Timers[0]; timer.Enabled || timer.Last == nil || *timer.Last != "2026-12-21" {
			t.Error("claim not committed")
		}
		return nil
	}
	s.tick(now)
	waitOperation(t, s)
	s.tick(now.Add(time.Second))
	waitOperation(t, s)
	if calls != 1 {
		t.Fatal(calls)
	}
}
func TestFailedTimerSaveNeverLaunches(t *testing.T) {
	s, now := clockFixture(t)
	if err := os.WriteFile(filepath.Join(s.editor.home, "settings.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	s.performRun = func(context.Context, model.Profile, string, *rest.Revisit, func(string)) error {
		t.Error("uncommitted timer ran")
		return nil
	}
	s.tick(now)
	waitOperation(t, s)
	if s.editor.settings().Profiles[0].Timers[0].Last != nil {
		t.Fatal("timer consumed")
	}
}
func TestScheduledBusyPolicy(t *testing.T) {
	s, now := clockFixture(t)
	p := s.editor.settings().Profiles[0]
	s.mu.Lock()
	op := s.beginLocked(t.Context(), "run", false)
	s.mu.Unlock()
	defer s.finish(op, nil)
	p.ScheduledStart = "skip"
	s.enqueue([]model.Profile{p}, nil, now)
	p.ScheduledStart = "interrupt"
	empty := p.Clone()
	empty.Tasks = nil
	s.enqueue([]model.Profile{empty}, []string{t.TempDir()}, now)
	if len(s.waiting) != 0 || op.ctx.Err() != nil {
		t.Fatal("skipped or empty timer interrupted")
	}
	first := p.Clone()
	first.ScheduledStart = "queue"
	first.Name = "prior"
	s.enqueue([]model.Profile{first, p}, []string{t.TempDir()}, now)
	if len(s.waiting) != 2 || s.waiting[0].Name != p.Name || !errors.Is(op.ctx.Err(), context.Canceled) {
		t.Fatal("priority or cancellation")
	}
}
func TestMaintenanceUsesConfiguredChannelEvenWithAlpha(t *testing.T) {
	s, now := clockFixture(t)
	home := s.editor.home
	root := filepath.Join(home, "runtime", "v1.2.3")
	if err := os.MkdirAll(filepath.Join(root, "resource"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{filepath.Join(root, "libMaaCore.dylib"): "", filepath.Join(home, "installation.json"): `{"active":{"core":"v1.2.3","ci_run":42}}`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s.editor.saved.Profiles[0].Timers = nil
	s.editor.saved.AutoCore = true
	s.editor.saved.AutoResource = true
	s.editor.saved.AutoCoreML = true
	s.editor.saved.CoreChannel = "stable"
	var calls []string
	s.update = func(ctx context.Context, h, name, channel string, opts update.Options, log func(string)) error {
		if h != home || channel != "stable" || !opts.AutoCoreML {
			t.Error("did not follow current settings")
		}
		opts.CompileProgress("编译 MaaCore", 140, 280)
		if live := s.snapshot(); live.CompileMessage != "编译 MaaCore" || live.CompileDone != 140 || live.CompileTotal != 280 {
			t.Error("lost build progress")
		}
		calls = append(calls, name)
		return errors.New("offline")
	}
	for range 3 {
		s.tick(now)
		waitOperation(t, s)
	}
	if len(calls) != 2 || calls[0] != "auto-core" || calls[1] != "auto-resources" {
		t.Fatal(calls)
	}
	if live := s.snapshot(); live.CompileMessage != "" || live.CompileDone != 0 || live.CompileTotal != 0 {
		t.Fatal("stale build progress after failed update")
	}
	s.editor.saved.AutoCore = false
	s.tick(now.Add(8 * time.Hour))
	waitOperation(t, s)
	if len(calls) != 3 || calls[2] != "auto-resources" {
		t.Fatal(calls)
	}
}
func TestPreflightAndPowerRevalidation(t *testing.T) {
	s, now := clockFixture(t)
	cfg := s.editor.saved
	cfg.AutoCore = true
	cfg.UpdateLeadMinutes = 5
	s.maintenance.started("install", now.Add(-10*time.Minute))
	if s.maintenance.due(cfg, now.Add(-8*time.Minute), true, false) != "" || s.maintenance.due(cfg, now.Add(-3*time.Minute), true, false) != "auto-core" {
		t.Fatal("preflight window")
	}
	s.maintenance.started("install", now.Add(-10*time.Minute))
	if s.maintenance.due(cfg, now.Add(-3*time.Minute), true, true) != "" || s.maintenance.due(cfg, now.Add(time.Minute), true, false) != "auto-core" {
		t.Fatal("background compilation should defer preflight without losing it")
	}
	cfg.Profiles[0].AfterQueue = model.Actions{"sleep"}
	p := cfg.Profiles[0].Clone()
	if s.permitted(p, "Scheduled", "sleep", now.Add(-4*time.Minute)) || s.permitted(p, "Queue", "sleep", now) {
		t.Fatal("unsafe power action")
	}
	if !s.permitted(p, "Queue", "sleep", now.Add(-4*time.Minute)) {
		t.Fatal("explicit queue permission missing")
	}
	cfg.Profiles[0].Device["address"] = "other"
	if s.permitted(p, "Queue", "sleep", now.Add(-4*time.Minute)) {
		t.Fatal("device changed")
	}
}

func TestScheduledFailureStillClosesEmulatorOnly(t *testing.T) {
	s, _ := clockFixture(t)
	cfg := s.editor.saved
	cfg.Profiles[0].Timers = nil
	cfg.Profiles[0].AfterQueue = model.Actions{"close_game", "close_emulator", "sleep"}
	cfg.Profiles[0].ScheduledPower = true
	p := cfg.Profiles[0].Clone()

	var performed []string
	s.performHost = func(_ context.Context, action string, _ map[string]any) error {
		performed = append(performed, action)
		return nil
	}
	var logs []string
	log := func(line string) { logs = append(logs, line) }

	runErr := errors.New("部分任务执行失败，请查看日志")
	if got := s.finishActions(t.Context(), p, "Scheduled", runErr, log); !errors.Is(got, runErr) {
		t.Fatalf("got err %v, want %v", got, runErr)
	}
	if len(performed) != 1 || performed[0] != "close_emulator" {
		t.Fatalf("performed = %v, want [close_emulator]", performed)
	}

	// Manual Queue failure should not close the emulator.
	performed = nil
	if got := s.finishActions(t.Context(), p, "Queue", runErr, log); !errors.Is(got, runErr) {
		t.Fatalf("got err %v, want %v", got, runErr)
	}
	if len(performed) != 0 {
		t.Fatalf("manual queue failure performed %v", performed)
	}

	// Canceled scheduled run should not close the emulator.
	performed = nil
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := s.finishActions(canceledCtx, p, "Scheduled", context.Canceled, log); !errors.Is(got, context.Canceled) {
		t.Fatalf("got err %v, want context.Canceled", got)
	}
	if len(performed) != 0 {
		t.Fatalf("canceled scheduled run performed %v", performed)
	}

	// Scheduled failure while another job is waiting must skip closing the emulator.
	performed = nil
	s.mu.Lock()
	s.waiting = []model.Profile{p}
	s.mu.Unlock()
	if got := s.finishActions(t.Context(), p, "Scheduled", runErr, log); !errors.Is(got, runErr) {
		t.Fatalf("got err %v, want %v", got, runErr)
	}
	if len(performed) != 0 {
		t.Fatalf("waiting queue did not block close_emulator: %v", performed)
	}
	s.mu.Lock()
	s.waiting = nil
	s.mu.Unlock()

	// Close failure is logged without masking the original run error.
	s.performHost = func(_ context.Context, _ string, _ map[string]any) error {
		return errors.New("未找到模拟器")
	}
	logs = nil
	if got := s.finishActions(t.Context(), p, "Scheduled", runErr, log); !errors.Is(got, runErr) {
		t.Fatalf("got err %v, want %v", got, runErr)
	}
	foundCloseErr := false
	for _, line := range logs {
		if line == "关闭模拟器失败 · 未找到模拟器" {
			foundCloseErr = true
		}
	}
	if !foundCloseErr {
		t.Fatalf("expected close failure log, got %v", logs)
	}
}

func TestStopMaintenanceDuringTimerPreflight(t *testing.T) {
	s, timer := clockFixture(t)
	cfg := s.editor.saved
	cfg.AutoCore, cfg.AutoResource, cfg.AutoClient = true, true, true
	cfg.UpdateLeadMinutes = 5
	start := timer.Add(-6 * time.Minute)
	stop := timer.Add(-4 * time.Minute)
	m := s.maintenance
	if got := m.due(cfg, start, true, false); got != "auto-core" {
		t.Fatal(got)
	}
	m.started("auto-core", start)
	// A tick during the download discovers the upcoming timer.
	if got := m.due(cfg, stop, true, false); got != "auto-core" {
		t.Fatal("missing preflight", got)
	}
	m.stopped("auto-core", stop)
	if got := m.due(cfg, stop.Add(time.Second), true, false); got != "" {
		t.Fatal("explicit Stop immediately restarted maintenance", got)
	}
	if got := m.due(cfg, stop.Add(time.Duration(cfg.UpdateHours)*time.Hour), true, false); got != "auto-core" {
		t.Fatal("normal maintenance never resumed", got)
	}
}

func TestExplicitStopWinsOverMaintenancePreemption(t *testing.T) {
	for _, name := range []string{"auto-core", "download-client"} {
		t.Run(name, func(t *testing.T) {
			s, _ := clockFixture(t)
			s.mu.Lock()
			op := s.beginLocked(s.ctx, name, true)
			op.preempted = true
			s.mu.Unlock()
			s.stop()
			s.finish(op, op.ctx.Err())
			if !errors.Is(op.ctx.Err(), context.Canceled) || s.snapshot().Busy {
				t.Fatal("operation not stopped")
			}
			if name == "auto-core" && s.maintenance[name].IsZero() || name == "download-client" && !s.autoBlocked {
				t.Fatal("explicit Stop left an immediate retry")
			}
		})
	}
}
