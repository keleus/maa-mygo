package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/calendar"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

type temporaryRun struct {
	q              *queue
	today          map[string]bool
	after          *form[model.Profile]
	editing        *ui.Signal[bool]
	clock, problem *ui.Signal[string]
}

// Shared child dialogs (remove, task library, shift import) must target
// whichever queue opened them, including when IDs match the saved queue.
func (a *desktop) editQueue() *queue {
	if r := a.temporary.Peek(); r != nil {
		return r.q
	}
	return ui.Untrack(a.doc.Peek().queue)
}

func (a *desktop) openTemporary() {
	doc := a.doc.Peek()
	src := doc.queue()
	if a.queueBlocked() || a.actions.RunOnce == nil || a.composing != nil || src == nil || !doc.base.CoreReady {
		return
	}
	client := "Official"
	if doc.base.Settings != nil {
		p, err := profileByID(doc.base.Settings, src.profile.ID)
		if err != nil {
			a.fail(err)
			return
		}
		client, _ = p.Device["client"].(string)
	}
	day := calendar.Weekday(time.Now(), client)
	q := &queue{temporary: true, profile: src.profile, selected: ui.NewSignal(src.selected.Peek())}
	r := &temporaryRun{
		q: q, after: newForm[model.Profile](), today: map[string]bool{},
		editing: ui.NewSignal(false), clock: ui.NewSignal(""), problem: ui.NewSignal(""),
	}
	bindAfterQueue(r.after, nil)
	tasks := make([]*taskDraft, 0, len(src.tasks.Peek()))
	for _, d := range src.tasks.Peek() {
		t, err := d.edited()
		if err != nil {
			src.selected.Set(d.task.ID)
			a.fail(fmt.Errorf("%s · %w", d.title(), err))
			return
		}
		t.Enabled = t.Enabled && t.Days[day]
		r.today[t.ID] = t.Enabled
		for i := range t.Days {
			t.Days[i] = true
		}
		tasks = append(tasks, newDraft(t, d.kind))
	}
	q.tasks = ui.NewSignalFunc(tasks, slices.Equal)
	a.temporary.Set(r)
}

func (r *temporaryRun) selectTasks(today bool) {
	for _, d := range r.q.tasks.Peek() {
		d.enabled.Set(today && r.today[d.task.ID])
	}
}

func temporaryStop(text string, now time.Time) (time.Time, error) {
	clock := timerClock(text)
	if clock == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse("15:04", clock)
	if err != nil {
		return time.Time{}, errors.New("停止时间请填 HH:mm，例如 03:30")
	}
	at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at, nil
}

func (a *desktop) submitTemporary(r *temporaryRun) {
	run := a.actions.RunOnce
	if run == nil || a.queueBlocked() || a.composing != nil || a.temporary.Peek() != r {
		return
	}
	at, err := temporaryStop(r.clock.Peek(), time.Now())
	if err != nil {
		r.problem.Set(err.Error())
		return
	}
	var options model.Profile
	if err := r.after.apply(&options); err != nil {
		r.problem.Set(err.Error())
		return
	}
	req := workbench.TemporaryRun{ProfileID: r.q.profile.ID, StopAt: at, AfterQueue: options.AfterQueue}
	for _, d := range r.q.tasks.Peek() {
		if !d.enabled.Peek() {
			continue
		}
		t, err := d.edited()
		if err == nil {
			err = catalog.Validate(t.Kind, t.Params)
		}
		if err != nil {
			r.q.selected.Set(t.ID)
			r.editing.Set(true)
			r.problem.Set(fmt.Sprintf("%s · %s", d.title(), err))
			return
		}
		task := model.Task{ID: t.ID, Kind: t.Kind, Name: t.Name, Enabled: true, Days: t.Days, Params: t.Params}
		req.Tasks = append(req.Tasks, task.Clone())
	}
	if len(req.Tasks) == 0 {
		r.problem.Set("请至少选择一个任务")
		return
	}
	start := func() {
		if a.temporary.Peek() != r || a.queueBlocked() {
			return
		}
		if !at.IsZero() && !at.After(time.Now()) {
			r.problem.Set("已到停止时间，请重新设置")
			return
		}
		a.temporary.Set(nil)
		a.start("run-once", "正在临时运行…", "临时运行完成", func(ctx context.Context, log func(string)) error {
			return run(ctx, req, log)
		})
	}
	if power := r.after.text["power"].Peek(); power != "none" {
		label := map[string]string{"sleep": "睡眠", "shutdown": "关机"}[power]
		a.ask("确认临时运行？", "本次任务完成或到点停止后将"+label+"。请先保存其他应用中的工作。", "确认运行", start)
		return
	}
	start()
}

func (a *desktop) temporaryDialog(r *temporaryRun, box ui.Element) {
	doc, q := a.doc.Peek(), r.q
	box.Label("本次任务设置").Style(dialogWidth(1040), s.Height(730), s.MaxHeight(s.Fill), s.Gap(10), s.Padding(12))
	ui.Row().Style(s.NoShrink(true), s.Gap(6)).Children(func() {
		ui.Text("临时运行").Style(title)
		ui.Spacer()
		ui.Button("按今日计划").Style(smallButton).OnClick(func() { r.selectTasks(true) })
		ui.Button("清空选择").Style(smallButton).OnClick(func() { r.selectTasks(false) })
	})
	ui.Text("使用「"+q.profile.Name+"」已保存的设备设置。仅运行勾选项，本次更改不会保存。").Style(muted, s.NoShrink(true))
	size := ui.Current().Size()
	ui.Row().Style(flex, s.Align(s.Stretch), s.Gap(10)).Children(func() {
		ui.DynamicOn(func() bool { return size.Get().Width < compactWidth }, func(compact bool) {
			a.queuePanels(doc, q, compact, r.editing)
		})
	})
	ui.Show(func() bool { return r.problem.Get() != "" }, func() {
		ui.Text(r.problem).Style(muted, s.TextColor(s.Palette.Danger), s.MaxLines(2), s.NoShrink(true)).Tooltip(r.problem.Get)
	})
	now := currentMinute()
	stopTime := func() {
		ui.MenuButton("停止时间", func(m *ui.Menu) {
			m.Item("不设停止时间").OnClick(func() { r.clock.Set("") })
			m.Separator()
			for _, preset := range []struct {
				label string
				delay time.Duration
			}{{"30 分钟后", 30 * time.Minute}, {"1 小时后", time.Hour}, {"2 小时后", 2 * time.Hour}} {
				m.Item(preset.label).OnClick(func() {
					r.clock.Set(time.Now().Add(preset.delay).Format("15:04"))
				})
			}
		}).Style(smallButton).Tooltip("选择快捷时间，或在右侧输入具体时刻")
		a.textField(r.clock).Label("本次停止时间").Placeholder("HH:mm").Style(input, s.Width(79))
		ui.Text(func() string {
			at, err := temporaryStop(r.clock.Get(), now.Get())
			if err != nil {
				return "格式有误"
			}
			if at.IsZero() {
				return "可留空"
			}
			return at.Format("01/02 15:04 停止")
		}).Style(muted, flex, s.SingleLine(true)).Tooltip("按本机时间计算，到点会中断当前任务")
	}
	ui.DynamicOn(func() bool { return size.Get().Width < 700 }, func(narrow bool) {
		if narrow {
			ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(stopTime)
		}
		ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
			if !narrow {
				stopTime()
			}
			a.afterQueueButton(r.after)
			if narrow {
				ui.Spacer()
			}
			ui.Button("取消").Style(control).OnClick(func() { a.temporary.Set(nil) })
			ui.PrimaryButton("运行一次").Style(control).Disabled(func() bool { return a.queueBlocked() || !queueEnabled(q) }).OnClick(func() { a.submitTemporary(r) })
		})
	})
}
