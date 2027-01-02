package ui

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func TestTemporaryRunEditsOnlySubmittedNodes(t *testing.T) {
	b := newService()
	p := &b.settings.Profiles[0]
	p.Tasks = []model.Task{model.NewTask("StartUp"), model.DraftTask("Roguelike")}
	send := make(chan workbench.TemporaryRun, 1)
	actions := b.actions()
	actions.RunOnce = func(_ context.Context, req workbench.TemporaryRun, _ func(string)) error { send <- req; return nil }
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(1160, 780)
	replace(t, tt, "任务别名", "草稿")
	original := a.doc.Peek().queue()
	save, once, verify := find(t, tt, "保存"), find(t, tt, "临时运行"), find(t, tt, "验证队列")
	if once.Y != verify.Y || once.X < save.X+save.W || once.X+once.W > verify.X {
		t.Fatalf("temporary action outside header group: %v %v %v", save, once, verify)
	}
	click(t, tt, "临时运行")
	click(t, tt, "清空选择")
	r := a.temporary.Peek()
	if queueEnabled(r.q) {
		t.Fatal("did not clear temporary selection")
	}
	click(t, tt, "按今日计划")
	if !r.q.tasks.Peek()[0].enabled.Peek() || r.q.tasks.Peek()[1].enabled.Peek() {
		t.Fatal("wrong initial selection")
	}
	click(t, tt, "第 2 项 · 集成战略")
	click(t, tt, "启用任务")
	click(t, tt, "傀影与猩红血钻")
	click(t, tt, "岁的界园志异")
	replace(t, tt, "开始探索次数", "99")
	click(t, tt, "上移任务")
	click(t, tt, "本次结束后")
	click(t, tt, "关闭模拟器")
	click(t, tt, "完成")
	replace(t, tt, "本次停止时间", "25:30")
	click(t, tt, "运行一次")
	if a.temporary.Peek() != r || r.problem.Peek() == "" {
		t.Fatal("invalid clock accepted")
	}
	replace(t, tt, "本次停止时间", "0330")
	click(t, tt, "运行一次")
	waitForCheck(t, a, tt)
	select {
	case req := <-send:
		if !slices.Equal(req.AfterQueue, model.Actions{"close_emulator"}) || req.ProfileID != p.ID || req.StopAt.Format("15:04") != "03:30" || len(req.Tasks) != 2 || req.Tasks[0].Params["theme"] != "JieGarden" || fmt.Sprint(req.Tasks[0].Params["starts_count"]) != "99" || req.Tasks[1].Name != "草稿" {
			t.Fatalf("wrong submission: %+v", req)
		}
	default:
		t.Fatal("missing temporary submission")
	}
	if a.temporary.Peek() != nil || a.doc.Peek().queue() != original || original.tasks.Peek()[0].name.Peek() != "草稿" || original.tasks.Peek()[1].enabled.Peek() || p.Tasks[0].Name != "" || b.settings.Profiles[0].Tasks[1].Params["theme"] != "Phantom" {
		t.Fatal("temporary edits escaped")
	}
}

func TestTemporaryCancelAndCompact(t *testing.T) {
	b := newService()
	actions := b.actions()
	actions.RunOnce = func(context.Context, workbench.TemporaryRun, func(string)) error {
		t.Error("cancel ran tasks")
		return nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(360, 600)
	checkWidth(t, tt, 360)
	click(t, tt, "临时运行")
	checkWidth(t, tt, 360)
	click(t, tt, "停止时间")
	if err := tt.ChooseMenuItem("1 小时后"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	at, err := temporaryStop(a.temporary.Peek().clock.Peek(), now)
	if err != nil || at.Sub(now) < 59*time.Minute || at.Sub(now) > time.Hour {
		t.Fatal("wrong preset", at, err)
	}
	checkWidth(t, tt, 360)
	click(t, tt, "停止时间")
	if err := tt.ChooseMenuItem("不设停止时间"); err != nil || a.temporary.Peek().clock.Peek() != "" {
		t.Fatal("could not clear preset", err)
	}
	click(t, tt, "第 1 项 · 开始唤醒")
	checkWidth(t, tt, 360)
	click(t, tt, "复制任务")
	click(t, tt, "移除任务")
	click(t, tt, "移除")
	click(t, tt, "返回队列")
	click(t, tt, "清空选择")
	tt.Key(0, ui.KeyEscape)
	if a.temporary.Peek() != nil || a.doc.Peek().changed() {
		t.Fatal("cancel left changes")
	}
}

func TestTemporaryStop(t *testing.T) {
	now := time.Date(2026, 12, 31, 23, 45, 0, 0, time.Local)
	at, err := temporaryStop("3：30", now)
	if err != nil || at.Format("2006-01-02 15:04") != "2027-01-01 03:30" {
		t.Fatal(at, err)
	}
	if at, err := temporaryStop("", now); err != nil || !at.IsZero() {
		t.Fatal(at, err)
	}
}

func TestTemporaryLibraryAndSelectedOnly(t *testing.T) {
	b := newService()
	actions := b.actions()
	send := make(chan workbench.TemporaryRun, 1)
	actions.RunOnce = func(_ context.Context, req workbench.TemporaryRun, _ func(string)) error { send <- req; return nil }
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(360, 600)
	click(t, tt, "临时运行")
	click(t, tt, "清空选择")
	click(t, tt, "添加任务")
	if err := tt.ChooseMenuItem("搜索任务…"); err != nil {
		t.Fatal(err)
	}
	replace(t, tt, "搜索任务", "Roguelike")
	click(t, tt, "添加集成战略")
	r := a.temporary.Peek()
	if r == nil || r.q.current().task.Kind != "Roguelike" || r.q.current().enabled.Peek() {
		t.Fatal("wrong temporary node")
	}
	id := r.q.current().task.ID
	click(t, tt, "启用任务")
	click(t, tt, "运行一次")
	waitForCheck(t, a, tt)
	select {
	case req := <-send:
		if len(req.Tasks) != 1 || req.Tasks[0].ID != id || !req.StopAt.IsZero() || len(req.AfterQueue) != 0 {
			t.Fatalf("unexpected submission: %+v", req)
		}
	default:
		t.Fatal("no submission")
	}
	if a.doc.Peek().changed() || a.doc.Peek().queue().taskCount() != 7 || b.settings.Profiles[0].TaskIndex(id) != -1 {
		t.Fatal("task added to original queue")
	}
}

func TestTemporaryPowerConfirmationAndReset(t *testing.T) {
	b := newService()
	b.settings.Profiles[0].AfterQueue = model.Actions{"shutdown"}
	actions := b.actions()
	send := make(chan workbench.TemporaryRun, 1)
	actions.RunOnce = func(_ context.Context, req workbench.TemporaryRun, _ func(string)) error { send <- req; return nil }
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(360, 600)
	click(t, tt, "临时运行")
	if !tt.HasText("结束后 · 无操作") {
		t.Fatal("inherited saved actions")
	}
	click(t, tt, "本次结束后")
	click(t, tt, "关闭游戏")
	click(t, tt, "关闭模拟器")
	click(t, tt, "睡眠")
	if tt.HasText("允许定时队列执行该电源操作") {
		t.Fatal("scheduled power setting exposed")
	}
	checkWidth(t, tt, 360)
	click(t, tt, "完成")
	checkWidth(t, tt, 360)
	click(t, tt, "运行一次")
	find(t, tt, "确认运行")
	click(t, tt, "取消")
	if a.temporary.Peek() == nil || len(send) != 0 {
		t.Fatal("canceling confirmation should return to the temporary draft")
	}
	click(t, tt, "运行一次")
	click(t, tt, "确认运行")
	waitForCheck(t, a, tt)
	select {
	case req := <-send:
		if !slices.Equal(req.AfterQueue, model.Actions{"close_game", "close_emulator", "sleep"}) {
			t.Fatal(req.AfterQueue)
		}
	default:
		t.Fatal("missing confirmed request")
	}
	if a.doc.Peek().changed() || !slices.Equal(b.settings.Profiles[0].AfterQueue, model.Actions{"shutdown"}) {
		t.Fatal("temporary actions changed saved settings")
	}
	click(t, tt, "临时运行")
	if !tt.HasText("结束后 · 无操作") {
		t.Fatal("temporary actions carried over")
	}
}

func TestTemporaryHeaderWithDraftAndMaintenance(t *testing.T) {
	b := newService()
	actions := b.actions()
	actions.RunOnce = func(context.Context, workbench.TemporaryRun, func(string)) error { return nil }
	a, tt := mount(t, b.snapshot(), actions)
	tt.SetTitleBar(ui.TitleBar{Left: 80, Height: 66})
	click(t, tt, "启用第 1 项")
	a.live.Set(workbench.Status{Busy: true, Automatic: true, Title: "正在更新资源"})
	for _, width := range []float32{360, 900, 1160} {
		tt.Resize(width, 660)
		checkWidth(t, tt, width)
		for _, label := range []string{"保存", "放弃", "停止", "临时运行", "验证队列", "运行队列"} {
			find(t, tt, label)
		}
	}
}
