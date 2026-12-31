// Package coreevents consumes one MaaCore queue at a time on its owner thread.
package coreevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/maacore"
)

type Core interface {
	Next(context.Context) (maacore.Event, error)
	Running() bool
}

// Batch is ready to use after AsstStart. Use a new one for each queue.
// Observe can persist results or publish task progress on the same thread.
type Batch struct {
	Observe func(maacore.Event) error

	recovery          *recovery
	exitAttempts      int
	ids               map[int32]bool
	reportedFight     map[int32]bool
	failed, completed bool
	idle              time.Time
}

// Track limits task-specific callbacks to the submitted IDs. Without Track,
// Poll accepts all callbacks for a worker that runs just one batch.
func (b *Batch) Track(id int32) {
	if b.ids == nil {
		b.ids = make(map[int32]bool)
	}
	b.ids[id] = true
}

func taskID(v any) int32 {
	n, _ := v.(json.Number)
	id, err := strconv.ParseInt(n.String(), 10, 32)
	if err != nil {
		return 0
	}
	return int32(id)
}

func (b *Batch) belongs(e maacore.Event) bool {
	if len(b.ids) == 0 || e.Code == 0 || e.Code == 1 {
		return true
	}
	if e.Code == 3 {
		if ids, _ := e.Data["finished_tasks"].([]any); len(ids) != 0 {
			for _, id := range ids {
				if b.ids[taskID(id)] {
					return true
				}
			}
			return false
		}
	}
	id := taskID(e.Data["taskid"])
	return id <= 0 || b.ids[id]
}

// Poll handles at most one event per call so an interactive session can apply
// a live parameter change or stop between events. Wait for both queue completion
// and native idle, even if either one arrives first.
func (b *Batch) Poll(ctx context.Context, c Core, out io.Writer) (bool, error) {
	if b.recovery != nil {
		return b.recovery.poll(ctx, b, out)
	}
	return b.poll(ctx, c, out)
}

func (b *Batch) poll(ctx context.Context, c Core, out io.Writer) (bool, error) {
	wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	e, err := c.Next(wait)
	cancel()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return false, err
	}
	received := err == nil
	if received && b.belongs(e) {
		if b.recovery != nil {
			b.recovery.observe(e)
		}
		if b.Observe != nil {
			if err := b.Observe(e); err != nil {
				return false, err
			}
		}
		if err := b.process(e, out); err != nil {
			return false, err
		}
	}
	if c.Running() {
		b.idle = time.Time{}
		return false, nil
	}
	// Drain one quiet polling window after the last event. A delayed terminal
	// failure must not be hidden by an earlier completion callback and idle bit.
	if received {
		b.idle = time.Now()
		return false, nil
	}
	if b.completed {
		if b.idle.IsZero() {
			b.idle = time.Now()
			return false, nil
		}
		if time.Since(b.idle) < 50*time.Millisecond {
			return false, nil
		}
		if b.failed {
			return false, errors.New("部分任务执行失败，请查看日志")
		}
		return true, nil
	}
	if b.idle.IsZero() {
		b.idle = time.Now()
	} else if time.Since(b.idle) >= 5*time.Second {
		return false, errors.New("执行结束但未收到完成回调")
	}
	return false, nil
}

func (b *Batch) process(e maacore.Event, out io.Writer) error {
	chain, _ := e.Data["taskchain"].(string)
	id := taskID(e.Data["taskid"])
	var title string
	if e.Code >= 10000 && e.Code <= 10002 {
		title = "未知任务"
		if spec, ok := catalog.Lookup(chain); ok {
			title = spec.Title
		}
	}
	var line string
	switch e.Code {
	case 0, 1:
		return errors.New("核心内部错误")
	case 3:
		b.completed = true
	case 10000:
		b.failed = true
		line = "执行失败 · " + title
	case 10001:
		line = "正在执行 · " + title
	case 10002:
		if b.reportedFight[id] {
			delete(b.reportedFight, id)
			return nil
		}
		line = "执行完成 · " + title
	case 10004:
		return errors.New("任务已停止")
	case 20000:
		name, _ := e.Data["subtask"].(string)
		if name == "ProcessTask" && probeMiss(chain, e.Data) {
			slog.Debug("MaaCore 条件检查未命中", "taskchain", chain, "first", e.Data["first"])
			return nil
		}
		if name != "" {
			line = "子任务出错 · " + name
		}
	case 20001:
		if chain == "Roguelike" {
			details, _ := e.Data["details"].(map[string]any)
			if details["task"] == "RoguelikeBattleExitBegin" {
				b.exitAttempts++
				if b.exitAttempts >= 12 {
					return errors.New("集成战略 · 连续 12 次无法退出战斗，已停止，请检查游戏画面")
				}
			} else if details["task"] != nil {
				b.exitAttempts = 0
			}
		}
		if chain == "Copilot" || chain == "SSSCopilot" || chain == "ParadoxCopilot" {
			details, _ := e.Data["details"].(map[string]any)
			switch details["task"] {
			case "BattleStartAll":
				line = "作业 · 开始行动"
			case "StageDrops-Stars-3", "StageDrops-Stars-Adverse":
				line = "作业 · 作战成功"
			}
		}
	case 20003:
		what, _ := e.Data["what"].(string)
		details, _ := e.Data["details"].(map[string]any)
		if progress := detail(what, details); progress != "" {
			if err := writeLog(out, progress); err != nil {
				return err
			}
		}
		if chain == "Fight" {
			if reason := annihilation(what, details); reason != "" {
				if id > 0 {
					if b.reportedFight[id] {
						return nil
					}
					if b.reportedFight == nil {
						b.reportedFight = make(map[int32]bool)
					}
					b.reportedFight[id] = true
				}
				line = reason
			}
		}
	}
	if line == "" {
		return nil
	}
	return writeLog(out, line)
}

// MaaCore also emits SubTaskError when a standalone condition is false.
// Match the entire candidate list, never a later failure in the same process.
// The raw callback remains in core-data/debug/asst.log and reaches Observe.
func probeMiss(chain string, data map[string]any) bool {
	if prev := data["pre_task"]; prev != nil && prev != "" {
		return false
	}
	if details, ok := data["details"].(map[string]any); data["details"] != nil && (!ok || len(details) != 0) {
		return false
	}
	if data["what"] != nil || data["why"] != nil {
		return false
	}
	first, _ := data["first"].([]any)
	if len(first) == 2 {
		return chain == "Fight" && first[0] == "ResourceStageUnableToAgent" && first[1] == "UsePrtsSuccessCheck"
	}
	if len(first) != 1 {
		return false
	}
	switch first[0] {
	case "InfrastOperListTabMoodDoubleClickWhenUnclicked", "UnlockClues", "EndOfClueExchange", "InfrastClueSelfFull":
		return chain == "Infrast"
	case "LastBattleStageName":
		return chain == "Fight"
	case "CreditShop-NoMoney":
		return chain == "Mall"
	}
	return false
}

func writeLog(out io.Writer, line string) error {
	line = strings.NewReplacer("\r", " ", "\n", " ").Replace(line)
	if _, err := fmt.Fprintln(out, "@maa", line); err != nil {
		return err
	}
	if f, ok := out.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

func annihilation(what string, details map[string]any) string {
	switch what {
	case "AnnihilationEntryNotFound":
		return "跳过 · 剿灭作战 · 游戏待办中未找到剿灭入口，可能已达本周合成玉上限或识别有误"
	case "StageDrops":
		values, _ := details["annihilation_weekly_process"].([]any)
		if len(values) != 2 {
			return ""
		}
		a, _ := values[0].(json.Number)
		b, _ := values[1].(json.Number)
		earned, errA := strconv.ParseUint(a.String(), 10, 64)
		limit, errB := strconv.ParseUint(b.String(), 10, 64)
		if errA == nil && errB == nil && limit > 0 && earned >= limit {
			return fmt.Sprintf("剿灭作战 · 本周合成玉已达上限（%d/%d），已停止连刷", earned, limit)
		}
	}
	return ""
}
