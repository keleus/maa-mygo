package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
)

const temporaryMode = "Temporary"

// ErrTemporaryStop marks the user's clock time, distinct from a manual stop.
var ErrTemporaryStop = fmt.Errorf("已到本次停止时间 · %w", context.Canceled)

// TemporaryRun contains only the selected nodes, in execution order. The
// saved device, credentials and timer definitions never come from the dialog.
type TemporaryRun struct {
	ProfileID  string
	Tasks      []model.Task
	StopAt     time.Time
	AfterQueue model.Actions
}

func (s *service) runOnce(ctx context.Context, req TemporaryRun, report func(string)) error {
	return s.manual(ctx, "run-once", report, func(ctx context.Context, log func(string)) error {
		cfg := s.editor.settings()
		i := slices.IndexFunc(cfg.Profiles, func(p model.Profile) bool { return p.ID == req.ProfileID })
		if i < 0 {
			return errors.New("配置已被删除")
		}
		if len(req.Tasks) == 0 {
			return errors.New("请至少选择一个任务")
		}
		p := cfg.Profiles[i]
		actions, err := req.AfterQueue.Normalized()
		if err != nil {
			return err
		}
		p.Timers, p.AfterQueue, p.Push = nil, actions, nil
		p.Notify, p.BackHome, p.ScheduledPower = false, false, false
		p.Tasks = make([]model.Task, len(req.Tasks))
		for i, t := range req.Tasks {
			if err := catalog.Validate(t.Kind, t.Params); err != nil {
				return fmt.Errorf("第 %d 项 · %w", i+1, err)
			}
			t.Enabled = true
			for day := range t.Days {
				t.Days[day] = true
			}
			p.Tasks[i] = t.Clone()
		}
		if err := p.Validate(); err != nil {
			return err
		}
		runCtx := ctx
		if !req.StopAt.IsZero() {
			if !req.StopAt.After(time.Now()) {
				return errors.New("已到停止时间")
			}
			var cancel context.CancelFunc
			runCtx, cancel = context.WithDeadlineCause(ctx, req.StopAt, ErrTemporaryStop)
			defer cancel()
		}
		s.journal.beginRun(p, "run-once")
		if !req.StopAt.IsZero() {
			log("本次停止时间 · " + req.StopAt.Local().Format("01-02 15:04"))
		}
		mode := "Run"
		if len(actions) > 0 {
			mode = temporaryMode
		}
		err = s.performRun(runCtx, p, mode, nil, log)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Only the task worker has the clock deadline. Cleanup remains under
		// the manual operation so Stop and application exit still cancel it.
		if context.Cause(runCtx) == ErrTemporaryStop && errors.Is(err, context.DeadlineExceeded) {
			log("已到本次停止时间")
			if slices.ContainsFunc(p.Tasks, func(t model.Task) bool { return t.Kind != "VideoRecognition" }) {
				if err := s.finishTemporaryAtDeadline(ctx, p, log); err != nil {
					return err
				}
			}
			return ErrTemporaryStop
		}
		if err != nil {
			return err
		}
		return s.complete(ctx, p, temporaryMode, log)
	})
}

func (s *service) finishTemporaryAtDeadline(ctx context.Context, p model.Profile, log func(string)) error {
	// The interrupted worker could not run its normal CloseDown batch.
	if slices.Contains(p.AfterQueue, "close_game") {
		if !s.permitted(p, temporaryMode, "close_game", time.Now()) {
			log("已有待办任务或配置已变更，跳过完成后动作")
			return nil
		}
		log("到点停止 · 关闭明日方舟")
		closeJob := p
		closeJob.Tasks, closeJob.AfterQueue = nil, nil
		if err := s.performRun(ctx, closeJob, "CloseGame", nil, log); err != nil {
			return fmt.Errorf("关闭明日方舟失败 · %w", err)
		}
	}
	return s.complete(ctx, p, temporaryMode, log)
}
