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
	if run.ProfileID != p.ID || run.Started.IsZero() || run.Ended.Before(run.Started) ||
		!run.Nodes[0].Started.IsZero() || !run.Nodes[0].Ended.IsZero() ||
		run.Nodes[1].Started.Before(run.Started) || run.Nodes[1].Ended.Before(run.Nodes[1].Started) ||
		run.Nodes[1].Ended.After(run.Ended) || !run.Nodes[2].Started.IsZero() {
		t.Fatal("incorrect profile or node timestamps", run.Nodes)
	}
	if !prior.Ended.IsZero() || !prior.Nodes[1].Started.IsZero() {
		t.Fatal("timing changed a published snapshot")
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

func TestExecutionDirectCopilotTracksCheckedRowsWithoutSplittingTask(t *testing.T) {
	s := toolService(t)
	p := &s.editor.saved.Profiles[0]
	p.Copilot = model.Book{Multi: true, Items: []model.Entry{
		{Filename: "maa://1", Kind: "Normal", Title: "不执行"},
		{Filename: "maa://2", Kind: "Normal", Title: "同名", Stage: "1-7", Checked: true},
		{Filename: "maa://3", Kind: "Normal", Title: "同名", Stage: "2-5", Checked: true, IsRaid: true, NavNameOverride: "EX-3"},
		{Filename: "maa://4", Kind: "Normal", Title: "下一份", Stage: "3-1", Checked: true},
	}}
	s.journal.record("旧日志")
	s.performRun = func(_ context.Context, job model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		if len(job.Tasks) != 1 || len(job.Tasks[0].Params["copilot_list"].([]any)) != 3 || mode != "Run" {
			t.Fatal("native batch split or modified")
		}
		id := job.Tasks[0].ID
		s.journal.progress(worker.Progress{ID: id, State: model.Running})
		before := s.snapshot().Execution
		if before == nil || before.CopilotProfile != p.ID || len(before.Nodes) != 3 || before.Nodes[0].State != model.Running || before.Nodes[0].CopilotRow != 2 || before.Nodes[1].Task.Params["filename"] != "maa://3" || before.Nodes[1].Task.Params["copilot_list"] != nil {
			t.Fatalf("wrong snapshot: %+v", before)
		}
		for _, row := range []int{1, 2, 3, 2, 99} {
			s.journal.progress(worker.Progress{ID: id, State: model.Running, CopilotRow: row})
		}
		s.journal.progress(worker.Progress{ID: "foreign", State: model.Running, CopilotRow: 4})
		active := s.snapshot().Execution
		if before.Nodes[0].State != model.Running || active.Nodes[0].State != model.Completed || active.Nodes[1].State != model.Running || active.Nodes[2].State != model.Waiting {
			t.Fatal("stale or foreign row advanced a node", active.Nodes)
		}
		log("部署 · 芬")
		return context.Canceled
	}
	if err := s.perform(t.Context(), "copilot-run", "", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	run := s.snapshot().Execution
	lines := strings.Join(run.Lines, "\n")
	if run.State != model.Stopped || run.Nodes[1].State != model.Stopped || run.Nodes[2].State != model.Unstarted || strings.Contains(lines, "旧日志") || strings.Contains(lines, "不执行") || !strings.Contains(lines, "2-5 · 突袭 · 导航 EX-3") || !strings.Contains(lines, "部署 · 芬") || !strings.Contains(lines, "总耗时") {
		t.Fatal("wrong run result", run)
	}
	for i := range p.Copilot.Items {
		p.Copilot.Items[i].Checked = false
	}
	if err := s.perform(t.Context(), "copilot-run", "", nil); err == nil || s.snapshot().Execution != run {
		t.Fatal("invalid selection replaced previous run")
	}
}

func TestExecutionSingleCopilotAndVerification(t *testing.T) {
	s := toolService(t)
	if err := s.perform(t.Context(), "copilot-add", toolOperation, nil); err != nil {
		t.Fatal(err)
	}
	s.performRun = func(_ context.Context, job model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		if mode == "Verify" {
			log("验证通过")
			return nil
		}
		s.journal.progress(worker.Progress{ID: job.Tasks[0].ID, State: model.Running})
		return errors.New("模拟作业错误")
	}
	if err := s.perform(t.Context(), "copilot-run", "", nil); err == nil {
		t.Fatal("missing failure")
	}
	run := s.snapshot().Execution
	if run == nil || run.State != model.Failed || len(run.Nodes) != 1 || run.Nodes[0].State != model.Failed || run.Nodes[0].Task.Name != "主线作业" || !strings.Contains(strings.Join(run.Lines, "\n"), "模拟作业错误") {
		t.Fatal("single operation missing", run)
	}
	if err := s.perform(t.Context(), "copilot-verify", "", nil); err != nil || s.snapshot().Execution != run {
		t.Fatal("verification replaced execution", err)
	}
}

func TestExecutionCopilotBatchResultWithoutRowCallbacks(t *testing.T) {
	for _, state := range []model.TaskState{model.Completed, model.Skipped, model.Failed} {
		task := model.NewTask("ParadoxCopilot")
		run := Execution{Nodes: []Node{{Task: task, CopilotRow: 2, State: model.Waiting}, {Task: task, CopilotRow: 4, State: model.Waiting}}}
		run.advanceCopilot(worker.Progress{ID: task.ID, State: model.Running})
		run.advanceCopilot(worker.Progress{ID: task.ID, State: state})
		wantSecond := state
		if state == model.Failed {
			wantSecond = model.Waiting
		}
		if run.Nodes[0].State != state || run.Nodes[1].State != wantSecond || run.advanceCopilot(worker.Progress{ID: task.ID, State: model.Running, CopilotRow: 4}) {
			t.Fatal("terminal state lost", state, run.Nodes)
		}
	}
}

func TestExecutionPublishesSelectedShiftWithoutChangingSubmittedConfig(t *testing.T) {
	s, _ := clockFixture(t)
	p := &s.editor.saved.Profiles[0]
	task := model.NewTask("Infrast")
	task.Params["mode"], task.Params["plan_index"], task.Params["cycle_plan"] = 10000, 0, true
	p.Tasks = []model.Task{task}
	h := &s.journal
	h.beginRun(*p, "run")
	resolve := func(n int) { h.progress(worker.Progress{ID: task.ID, State: model.Running, ShiftNumber: n}) }
	resolve(1)
	h.progress(worker.Progress{ID: task.ID, State: model.Running})
	prior := s.snapshot().Execution
	resolve(3)
	resolve(2)
	h.progress(worker.Progress{ID: task.ID, State: model.Completed})
	resolve(4)
	h.endRun(nil)
	n := s.snapshot().Execution.Nodes[0]
	if prior.Nodes[0].ShiftNumber != 0 || n.ShiftNumber != 3 || n.Task.Params["plan_index"] != 0 || n.State != model.Completed || n.Started != prior.Nodes[0].Started {
		t.Fatal("late update mutated prior snapshot or queue", prior.Nodes, n)
	}
}
