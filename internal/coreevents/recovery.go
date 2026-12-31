package coreevents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
)

type battleWatch interface {
	Reset()
	Frozen(context.Context) bool
	Restart(context.Context) error
	Ready(context.Context) bool
}

type recoveryCore interface {
	Core
	Stop() error
	Append(string, map[string]any) (int32, error)
	Start() error
}

type recoveryPhase int

const (
	exploring recoveryPhase = iota
	stopping
	restarting
	loggingIn
)

type recovery struct {
	core             recoveryCore
	watch            battleWatch
	params, startup  map[string]any
	stage            string
	starts           int64
	used, stopped    bool
	phase            recoveryPhase
	until, nextCheck time.Time
}

// WatchRoguelike is for a single native task only. Never replay other tasks
// or reset a user-specified investment budget by submitting a fresh chain.
func (b *Batch) WatchRoguelike(c recoveryCore, t model.Task, values map[string]any) {
	if t.Kind != "Roguelike" || t.Params["recover_frozen_game"] != true || !plan.RogueFieldActive(t.Params, "recover_frozen_game") {
		return
	}
	w := device.NewBattleWatch(values)
	if w == nil {
		return
	}
	b.recovery = &recovery{core: c, watch: w, params: plan.Params(t.Kind, t.Params, values),
		startup: plan.Params("StartUp", map[string]any{"start_game_enabled": false}, values)}
}

func (r *recovery) observe(e maacore.Event) {
	if e.Data["taskchain"] != "Roguelike" || r.phase != exploring {
		return
	}
	d, _ := e.Data["details"].(map[string]any)
	switch e.Code {
	case 20001:
		if d["task"] == "StartExplore" {
			r.starts++
		}
	case 20003:
		switch e.Data["what"] {
		case "StageInfo":
			r.stage, _ = d["name"].(string)
			r.watch.Reset()
		case "RoguelikeCombatEnd":
			r.stage = ""
		}
	case 10000, 10002, 10004:
		r.stage = ""
	}
}

func (r *recovery) start(ctx context.Context, b *Batch, kind string, params map[string]any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := r.core.Append(kind, params)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.core.Start(); err != nil {
		return err
	}
	*b = Batch{Observe: b.Observe, recovery: r}
	b.Track(id)
	return nil
}

// Advance one step per Poll. The outer queue's cancellation, control input
// and run limit stay active during stop, Android launch and game login.
func (r *recovery) poll(ctx context.Context, b *Batch, out io.Writer) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if r.phase != exploring && time.Now().After(r.until) {
		return false, errors.New("集成战略恢复超时，已停止，请检查游戏和模拟器")
	}
	switch r.phase {
	case stopping:
		wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		e, err := r.core.Next(wait)
		cancel()
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return false, err
		}
		if err == nil && b.belongs(e) {
			switch e.Code {
			case 10004:
				r.stopped = true
			case 0, 1, 3, 10000, 10002:
				return false, errors.New("原任务状态已变化，已取消游戏重启")
			}
		}
		if !r.stopped || r.core.Running() {
			return false, nil
		}
		if err := writeLog(out, "集成战略 · 已停止原任务，正在复核并重启游戏"); err != nil {
			return false, err
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := r.watch.Restart(ctx); err != nil {
			return false, fmt.Errorf("集成战略恢复失败 · %w", err)
		}
		r.phase, r.until = restarting, time.Now().Add(30*time.Second)
		return false, nil
	case restarting:
		if time.Now().Before(r.nextCheck) {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(100 * time.Millisecond):
				return false, nil
			}
		}
		if !r.watch.Ready(ctx) {
			r.nextCheck = time.Now().Add(time.Second)
			return false, ctx.Err()
		}
		r.phase, r.until = loggingIn, time.Now().Add(3*time.Minute)
		return false, r.start(ctx, b, "StartUp", r.startup)
	case loggingIn:
		done, err := b.poll(ctx, r.core, out)
		if err != nil || !done {
			return false, err
		}
		if r.params["investment_enabled"] != false && r.params["investments_count"] != nil {
			return false, errors.New("游戏已重新唤醒，为避免重置投资上限，已停止探索")
		}
		if limit, ok := r.params["starts_count"]; ok {
			count, err := strconv.ParseInt(fmt.Sprint(limit), 10, 32)
			if err != nil || count <= r.starts {
				return false, errors.New("游戏已重新唤醒，探索次数已用完，不再开局")
			}
			r.params["starts_count"] = count - r.starts
		}
		if err := writeLog(out, "集成战略 · 游戏唤醒成功，按剩余次数恢复刷分"); err != nil {
			return false, err
		}
		r.phase = exploring
		r.stage = ""
		return false, r.start(ctx, b, "Roguelike", r.params)
	}
	done, err := b.poll(ctx, r.core, out)
	if err != nil || done || b.failed || b.completed || r.stage == "" || !r.core.Running() || !r.watch.Frozen(ctx) {
		return done, err
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if r.used {
		return false, errors.New("集成战略 · 重启后渲染再次卡死，已停止，避免重复重启")
	}
	if err := writeLog(out, "集成战略 · "+r.stage+" 渲染线程阻塞且画面已冻结 90 秒，尝试恢复（1/1）"); err != nil {
		return false, err
	}
	r.phase, r.used, r.until = stopping, true, time.Now().Add(10*time.Second)
	return false, r.core.Stop()
}
