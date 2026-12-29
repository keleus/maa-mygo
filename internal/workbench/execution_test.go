package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/worker"
)

func TestExecutionJournalSeparatesJobsAndKeepsTaskSnapshots(t *testing.T) {
	s, _ := clockFixture(t)
	p := &s.editor.saved.Profiles[0]
	p.Tasks = []model.Task{model.NewTask("Fight"), model.DraftTask("Mall"), model.NewTask("Fight"), model.NewTask("Award")}
	p.Tasks[0].Name, p.Tasks[2].Name = "同名", "同名"
	p.Tasks[0].Params["stage"] = "1-7"
	first, second := p.Tasks[0].ID, p.Tasks[2].ID
	h := &s.journal
	h.record("上一次运行")
	var prior *Execution
	s.performRun = func(_ context.Context, job model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		prior = s.snapshot().Execution
		if mode != "Queue" || prior == nil || prior.State != model.Running || len(prior.Nodes) != 3 || len(prior.Lines) != 1 {
			t.Fatal("run not admitted", mode)
		}
		job.Tasks[0].Params["stage"] = "CE-6"
		h.progress(worker.Progress{ID: first, State: model.Skipped})
		h.progress(worker.Progress{ID: second, State: model.Running})
		h.progress(worker.Progress{ID: first, State: model.Completed})
		h.progress(worker.Progress{ID: "unrelated", State: model.Failed})
		for i := range 650 {
			log(fmt.Sprintf("本次 %d", i))
		}
		h.record("其他定时提醒")
		return errors.New("模拟崩溃")
	}
	if err := s.perform(t.Context(), "run", "", nil); err == nil {
		t.Fatal("expected worker failure")
	}
	run := s.snapshot().Execution
	if run.State != model.Failed || run.Nodes[0].State != model.Skipped || run.Nodes[1].State != model.Failed || run.Nodes[2].State != model.Unstarted {
		t.Fatal("incorrect terminal state", run.Nodes)
	}
	if prior.Nodes[0].Task.Params["stage"] != "1-7" || prior.Nodes[0].State != model.Waiting || len(prior.Lines) != 1 || prior.State != model.Running {
		t.Fatal("published snapshot mutated")
	}
	if len(run.Lines) != 652 || !strings.HasSuffix(run.Lines[1], "本次 0") || !strings.HasSuffix(run.Lines[650], "本次 649") || !strings.Contains(run.Lines[651], "模拟崩溃") {
		t.Fatal("incorrect run boundary", len(run.Lines))
	}
	if err := s.manual(t.Context(), "verify", nil, func(_ context.Context, log func(string)) error { log("无关验证"); return nil }); err != nil || s.snapshot().Execution != run {
		t.Fatal("other operation replaced last queue", err)
	}
	if err := s.perform(t.Context(), "clear-history", "", nil); err != nil || s.snapshot().Execution != nil {
		t.Fatal("clearing history kept old execution", err)
	}
}

func TestExecutionManualSelectionAndStop(t *testing.T) {
	s, _ := clockFixture(t)
	p := &s.editor.saved.Profiles[0]
	p.Tasks = []model.Task{model.NewTask("Award"), model.DraftTask("Fight"), model.NewTask("Recruit")}
	id := p.Tasks[1].ID
	s.performRun = func(_ context.Context, job model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		s.journal.progress(worker.Progress{ID: id, State: model.Running})
		return context.Canceled
	}
	for name, count := range map[string]int{"run-one": 1, "run-from": 2} {
		if err := s.perform(t.Context(), name, id, nil); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		run := s.snapshot().Execution
		if len(run.Nodes) != count || run.Nodes[0].Task.ID != id || run.State != model.Stopped || run.Nodes[0].State != model.Stopped {
			t.Fatal("incorrect run selection or stop", name)
		}
	}
}

func TestExecutionScheduledBeginsOnlyAfterAdmission(t *testing.T) {
	s, now := clockFixture(t)
	p := s.editor.saved.Profiles[0]
	s.journal.beginRun(p, "run")
	s.journal.endRun(nil)
	prior := s.snapshot().Execution
	s.enqueue([]model.Profile{p}, nil, now)
	if s.snapshot().Execution != prior {
		t.Fatal("waiting job replaced visible run")
	}
	s.performRun = func(_ context.Context, job model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		for _, task := range job.Tasks {
			s.journal.progress(worker.Progress{ID: task.ID, State: model.Skipped})
		}
		return worker.ErrSkipped
	}
	s.tick(now.Add(-time.Minute))
	waitOperation(t, s)
	run := s.snapshot().Execution
	if run.ID == prior.ID || run.Action != "定时运行" || run.State != model.Skipped || len(run.Nodes) == 0 || run.Nodes[0].State != model.Skipped {
		t.Fatal("scheduled execution missing or skipped result lost")
	}
}
