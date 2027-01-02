package workbench

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/keleus/maa-mygo/internal/copilot"
	"github.com/keleus/maa-mygo/internal/host"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/push"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/schedule"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/worker"
)

func (s *service) execute(ctx context.Context, p model.Profile, mode string, visit *rest.Revisit, log func(string)) error {
	if log != nil {
		log("运行配置 · " + p.Name)
	}
	cfg := s.editor.settings()
	inst, err := store.ReadInstallation(s.editor.home)
	if err != nil {
		return err
	}
	// A temporary queue uses the worker's device checks and CloseDown batch.
	// runOnce owns its deadline and host actions. It never sends reports.
	temporary := mode == temporaryMode
	if temporary {
		mode = "Queue"
	}
	queue := mode == "Queue" || mode == "Scheduled"
	if mode == "Scheduled" {
		p.AfterQueue = schedule.ScheduledActions(p)
	}
	runner := s.runner
	runner.OnProgress = s.journal.progress
	var report *push.Run
	if queue && !temporary {
		report = push.Track(&runner, p, mode)
	}
	if queue || mode == "Run" || mode == "Verify" {
		if err := copilot.Prepare(ctx, s.editor.home, p.WithoutPush(), log); err != nil {
			return err
		}
	}
	if queue || mode == "Run" || mode == "LaunchGame" {
		reset := mode == "LaunchGame" || slices.ContainsFunc(p.Tasks, func(t model.Task) bool {
			return t.Enabled && (t.Kind == "Infrast" || t.Kind == "StartUp" || t.Kind == "CloseDown")
		})
		s.mu.Lock()
		s.revisits = slices.DeleteFunc(s.revisits, func(r *rest.Revisit) bool {
			return reflect.DeepEqual(r.Device["address"], p.Device["address"]) && (reset || r.Profile != p.ID)
		})
		s.mu.Unlock()
	}
	var plans []rest.Plan
	runner.OnRest = func(plan rest.Plan) { plans = append(plans, plan) }
	release := host.PreventSleep(ctx, cfg.PreventSleep && mode != "Verify")
	if visit != nil {
		err = runner.Revisit(ctx, inst.Active, p.WithoutPush(), visit.Plan.Rooms, rest.Cutoff(cfg, time.Now()), log)
	} else {
		err = runner.Execute(ctx, inst.Active, p.WithoutPush(), mode, log)
	}
	release()
	if errors.Is(err, worker.ErrSkipped) {
		return err
	}
	if err == nil {
		err = ctx.Err()
	}
	current := s.editor.settings()
	if err == nil && len(p.AfterQueue) == 0 && !slices.ContainsFunc(p.Tasks, func(t model.Task) bool { return t.Enabled && t.Kind == "CloseDown" }) {
		for _, plan := range plans {
			r, e := rest.NewRevisit(p, plan)
			if e != nil {
				log(e.Error())
				continue
			}
			now := time.Now()
			if _, _, ok := r.Source(current, now); !ok || !r.Plan.AvoidTimers(current, now) {
				continue
			}
			log("智能休息 · 已安排 " + r.Plan.At.Local().Format("01-02 15:04"))
			s.mu.Lock()
			s.revisits = append(s.revisits, r)
			s.mu.Unlock()
		}
	}
	if !queue || temporary || store.TestMode() {
		return err
	}
	if report != nil {
		notice := report.Finish(err, s.editor.home, inst.Active)
		if p.Notify && slices.ContainsFunc(current.Profiles, func(q model.Profile) bool { return q.ID == p.ID && q.Notify }) {
			if e := host.Notify(s.ctx, notice.Body()); e != nil {
				log("通知失败 · " + e.Error())
			}
		}
		notice.Dispatch(s.ctx, p, current, log)
	}
	return s.finishActions(ctx, p, mode, err, log)
}

func (s *service) hostPerform(ctx context.Context, action string, device map[string]any) error {
	if s.performHost != nil {
		return s.performHost(ctx, action, device)
	}
	return host.Perform(ctx, action, device)
}

func (s *service) finishActions(ctx context.Context, p model.Profile, mode string, runErr error, log func(string)) error {
	if runErr != nil {
		if mode != "Scheduled" || errors.Is(runErr, context.Canceled) || ctx.Err() != nil || !slices.Contains(p.AfterQueue, "close_emulator") {
			return runErr
		}
		if !s.permitted(p, mode, "close_emulator", time.Now()) {
			log("已有待办任务或配置已变更，跳过关闭模拟器")
			return runErr
		}
		log("定时任务执行失败，仍按配置关闭模拟器")
		if err := s.hostPerform(ctx, "close_emulator", p.Device); err != nil {
			log("关闭模拟器失败 · " + err.Error())
		} else {
			log("模拟器已退出")
		}
		return runErr
	}
	return s.complete(ctx, p, mode, log)
}

func (s *service) permitted(p model.Profile, mode, action string, now time.Time) bool {
	cfg := s.editor.settings()
	if imminent(cfg, now) {
		return false
	}
	s.mu.Lock()
	// A temporary queue can run from an unsaved draft. Device cleanup uses
	// its saved device, but power actions still protect unsaved changes.
	protectEdits := mode != temporaryMode || action == "sleep" || action == "shutdown"
	busy := (s.editing && protectEdits) || s.closing || len(s.waiting) > 0 || len(s.revisits) > 0
	s.mu.Unlock()
	if busy {
		return false
	}
	for _, current := range cfg.Profiles {
		if current.ID != p.ID || !reflect.DeepEqual(current.Device, p.Device) {
			continue
		}
		actions := current.AfterQueue
		switch mode {
		case "Scheduled":
			actions = schedule.ScheduledActions(current)
		case temporaryMode:
			actions = p.AfterQueue
		}
		return slices.Contains(actions, action)
	}
	return false
}

func (s *service) complete(ctx context.Context, p model.Profile, mode string, log func(string)) error {
	for _, action := range p.AfterQueue {
		if action == "close_game" {
			continue
		} // already handled by the worker
		if !s.permitted(p, mode, action, time.Now()) {
			log("已有待办任务或配置已变更，跳过完成后动作")
			return nil
		}
		if action == "sleep" || action == "shutdown" {
			label := map[string]string{"sleep": "睡眠", "shutdown": "关机"}[action]
			log("30 秒后" + label + "，可点击停止取消")
			for range 30 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
				}
				if !s.permitted(p, mode, action, time.Now()) {
					log("已取消" + label)
					return nil
				}
			}
		}
		if err := s.hostPerform(ctx, action, p.Device); err != nil {
			return err
		}
	}
	return nil
}
