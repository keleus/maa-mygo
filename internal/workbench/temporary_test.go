package workbench

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/worker"
)

func TestTemporaryRunIsolatedAndDeadline(t *testing.T) {
	s, _ := clockFixture(t)
	p := &s.editor.saved.Profiles[0]
	p.Tasks = []model.Task{model.DraftTask("Roguelike")}
	p.AfterQueue = []string{"shutdown"}
	p.Notify = true
	before := s.editor.settings()
	req := TemporaryRun{ProfileID: p.ID, Tasks: []model.Task{p.Tasks[0].Clone()}}
	req.Tasks[0].Params["theme"] = "JieGarden"
	req.Tasks[0].Days = [7]bool{}
	s.performRun = func(ctx context.Context, job model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		if mode != "Run" || len(job.Tasks) != 1 || job.Tasks[0].Params["theme"] != "JieGarden" || !job.Tasks[0].Enabled || job.Tasks[0].Days != [7]bool{true, true, true, true, true, true, true} || job.Notify || len(job.Push)+len(job.Timers)+len(job.AfterQueue) > 0 {
			t.Fatal("unexpected temporary profile")
		}
		job.Tasks[0].Params["theme"] = "Sami"
		at, ok := ctx.Deadline()
		if !ok || !at.Equal(req.StopAt) {
			t.Fatal("missing stop time")
		}
		<-ctx.Done()
		return ctx.Err()
	}
	req.StopAt = time.Now().Add(70 * time.Millisecond)
	if err := s.runOnce(t.Context(), req, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	run := s.snapshot().Execution
	if run == nil || run.State != model.Stopped || run.Action != "临时运行" || run.Nodes[0].Task.Params["theme"] != "JieGarden" || req.Tasks[0].Params["theme"] != "JieGarden" || !reflect.DeepEqual(before, s.editor.settings()) {
		t.Fatal("run leaked into settings or history changed")
	}
}

func TestTemporaryRejectsInvalidRequest(t *testing.T) {
	s, _ := clockFixture(t)
	id := s.editor.saved.Profiles[0].ID
	rogue := model.NewTask("Roguelike")
	s.performRun = func(context.Context, model.Profile, string, *rest.Revisit, func(string)) error {
		t.Fatal("invalid request reached worker")
		return nil
	}
	for _, req := range []TemporaryRun{
		{ProfileID: id},
		{ProfileID: id, Tasks: []model.Task{rogue}, AfterQueue: model.Actions{"unknown"}},
		{ProfileID: id, Tasks: []model.Task{rogue}, AfterQueue: model.Actions{"sleep", "shutdown"}},
		{ProfileID: model.NewID(), Tasks: []model.Task{rogue}},
		{ProfileID: id, Tasks: []model.Task{rogue, rogue}},
		{ProfileID: id, Tasks: []model.Task{rogue}, StopAt: time.Now().Add(-time.Minute)},
		{ProfileID: id, Tasks: []model.Task{model.DraftTask("Custom")}},
	} {
		if err := s.runOnce(t.Context(), req, nil); err == nil {
			t.Fatal("invalid run accepted")
		}
	}
}

func TestTemporaryCompletionActions(t *testing.T) {
	for _, tc := range []string{"success", "deadline", "failure", "cancel", "skip", "device changed", "pending", "manual stop at deadline"} {
		t.Run(tc, func(t *testing.T) {
			s, _ := clockFixture(t)
			p := &s.editor.saved.Profiles[0]
			p.Timers = nil
			p.AfterQueue = model.Actions{"shutdown"}
			p.ScheduledPower = true
			s.editing = true // the original queue has unsaved edits
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls []string
			s.performHost = func(ctx context.Context, action string, device map[string]any) error {
				if ctx.Err() != nil || !reflect.DeepEqual(device, p.Device) {
					t.Fatal("wrong device or cleanup context")
				}
				calls = append(calls, action)
				return nil
			}
			failure := errors.New("worker failed")
			s.performRun = func(ctx context.Context, job model.Profile, mode string, _ *rest.Revisit, _ func(string)) error {
				calls = append(calls, mode)
				if mode == "CloseGame" {
					if ctx.Err() != nil || len(job.Tasks)+len(job.AfterQueue) != 0 {
						t.Fatal("cleanup would repeat tasks or use an expired deadline")
					}
					return nil
				}
				if job.ScheduledPower || !slices.Equal(job.AfterQueue, model.Actions{"close_game", "close_emulator"}) {
					t.Fatal("wrong actions", job.AfterQueue)
				}
				switch tc {
				case "deadline", "manual stop at deadline":
					<-ctx.Done()
					if tc == "manual stop at deadline" {
						cancel()
					}
					return ctx.Err()
				case "failure":
					return failure
				case "cancel":
					cancel()
					return ctx.Err()
				case "skip":
					return worker.ErrSkipped
				case "device changed":
					p.Device["address"] = "other"
				case "pending":
					s.waiting = []model.Profile{*p}
				}
				return nil
			}
			req := TemporaryRun{ProfileID: p.ID, Tasks: []model.Task{model.NewTask("Award")}, AfterQueue: model.Actions{"close_emulator", "close_game", "close_emulator"}}
			want := []string{temporaryMode}
			var wantErr error
			switch tc {
			case "success":
				want = append(want, "close_emulator")
			case "deadline", "manual stop at deadline":
				req.StopAt = time.Now().Add(70 * time.Millisecond)
				if tc == "deadline" {
					want = append(want, "CloseGame", "close_emulator")
					wantErr = ErrTemporaryStop
				} else {
					wantErr = context.Canceled
				}
			case "cancel":
				wantErr = context.Canceled
			case "failure":
				wantErr = failure
			}
			err := s.runOnce(ctx, req, nil)
			if err != wantErr || !slices.Equal(calls, want) || !slices.Equal(p.AfterQueue, model.Actions{"shutdown"}) {
				t.Fatalf("got %v %v, want %v %v", calls, err, want, wantErr)
			}
		})
	}
}

func TestTemporaryPowerCanBeStopped(t *testing.T) {
	s, _ := clockFixture(t)
	p := &s.editor.saved.Profiles[0]
	p.Timers = nil
	s.performRun = func(context.Context, model.Profile, string, *rest.Revisit, func(string)) error { return nil }
	s.performHost = func(context.Context, string, map[string]any) error {
		t.Fatal("power action ran despite stop")
		return nil
	}
	req := TemporaryRun{ProfileID: p.ID, Tasks: []model.Task{model.NewTask("Award")}, AfterQueue: model.Actions{"sleep"}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := s.runOnce(ctx, req, func(line string) {
		if line == "30 秒后睡眠，可点击停止取消" {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
