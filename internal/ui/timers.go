package ui

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/calendar"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/schedule"
)

var weekdays = []string{"一", "二", "三", "四", "五", "六", "日"}

func daySummary(days [7]bool) string {
	var picked []string
	for i, day := range days {
		if day {
			picked = append(picked, weekdays[i])
		}
	}
	if len(picked) == 0 {
		return ""
	}
	if len(picked) == 7 {
		return "每天"
	}
	if days == [7]bool{true, true, true, true, true} {
		return "工作日"
	}
	if days == [7]bool{false, false, false, false, false, true, true} {
		return "周末"
	}
	return "周" + strings.Join(picked, "、")
}

func currentMinute() *ui.Signal[time.Time] {
	ctx := ui.Current()
	now := ui.NewSignal(time.Now().Truncate(time.Minute))
	var cancel func()
	var next func()
	next = func() {
		at := time.Now()
		now.Set(at.Truncate(time.Minute))
		cancel = ctx.After(time.Minute-at.Sub(at.Truncate(time.Minute)), next)
	}
	cancel = ctx.After(time.Until(now.Peek().Add(time.Minute)), next)
	ui.OnCleanup(func() { cancel() })
	return now
}

func timerSummary(p model.Profile, t model.Timer, now time.Time) string {
	label := "全部已启用任务"
	if t.TaskIDs != nil {
		label = fmt.Sprintf("指定 %d 项任务", len(*t.TaskIDs))
	}
	if !t.Enabled {
		return label + " · 已关闭"
	}
	if !schedule.HasTasksFor(p, t) {
		return label + " · 无可执行任务"
	}
	if at, ok := schedule.NextTimer(t, now); ok {
		return label + " · 下次 " + at.Format("01/02 15:04")
	}
	return label
}

// Show only the saved scope. The timer fires in local time, and task
// weekdays are evaluated separately against the server's 04:00 game day.
func timerScope(doc *document, p model.Profile, t model.Timer, now time.Time) string {
	at, scheduled := schedule.NextTimer(t, now)
	client, _ := p.Device["client"].(string)
	day := calendar.Weekday(at, client)
	var tasks []string
	for _, job := range p.Tasks {
		if t.Includes(job) && (!scheduled || job.Days[day]) {
			tasks = append(tasks, cmp.Or(strings.TrimSpace(job.Name), doc.kind(job.Kind).Name))
		}
	}
	if len(tasks) == 0 {
		if scheduled && schedule.HasTasksFor(p, t) {
			return "下次触发时，任务周计划均不匹配。"
		}
		return "范围内没有已启用的任务。"
	}
	if scheduled {
		return "下次符合周计划 · " + strings.Join(tasks, " → ")
	}
	return strings.Join(tasks, " → ")
}

func (a *desktop) timers(doc *document, q *queue) {
	p := doc.base.Settings.Profiles[doc.current.Peek()]
	f := doc.settings.profiles[p.ID]
	now := currentMinute()
	settingsPanel("定时计划", func() {
		ui.Button("添加定时").Style(smallButton).Disabled(a.cannotConfigure).OnClick(func() { a.editTimer(p.ID, "") })
	}, func() {
		ui.Text("本机时间 · "+p.Name).Style(muted, s.SingleLine(true))
		ui.Show(q.changed, func() {
			ui.Text("下方按已保存的任务显示。编辑定时前会先保存队列更改。").Style(muted, s.TextColor(s.Palette.Warning))
		})
		if len(p.Timers) == 0 {
			ui.Text("还没有定时。点击「添加定时」选择时间、星期和任务范围。").Style(muted)
		}
		for i, t := range p.Timers {
			ui.Column().Style(s.NoShrink(true), s.Radius(10), s.Background(tint), s.Padding(13), s.Gap(9)).Children(func() {
				ui.Row().Style(s.Gap(7)).Children(func() {
					ui.Text(t.Time).Style(s.FontSize(19), s.FontWeight(s.Semibold), s.When(func() bool { return t.Enabled }, s.TextColor(ink)))
					repeat := "每周重复"
					if t.Once {
						repeat = "仅下次"
					}
					ui.Text(repeat).Style(muted)
					ui.Spacer()
					label := "启用"
					if t.Enabled {
						label = "停用"
					}
					ui.Button(label).Label(fmt.Sprintf("%s第 %d 个定时", label, i+1)).Style(smallButton).Disabled(a.cannotConfigure).
						OnClick(func() { a.toggleTimer(p.ID, t.ID, !t.Enabled) })
					ui.Button("编辑").Label(fmt.Sprintf("编辑第 %d 个定时", i+1)).Style(smallButton).Disabled(a.cannotConfigure).
						OnClick(func() { a.editTimer(p.ID, t.ID) })
					iconButton(fmt.Sprintf("删除第 %d 个定时", i+1), trash, func() { a.deleteTimer(p.ID, t) }).Disabled(a.cannotConfigure)
				})
				ui.Text(daySummary(t.Days)).Style(caption)
				ui.Text(func() string { return timerSummary(p, t, now.Get()) }).Style(muted, s.When(func() bool { return t.Enabled }, s.TextColor(ink)))
				scope := ui.NewMemo(func() string { return timerScope(doc, p, t, now.Get()) })
				ui.Text(scope.Get).Style(muted, s.MaxLines(3)).Tooltip(scope.Get)
			})
		}
	})
	settingsPanel("执行策略", nil, func() {
		a.choices(f.text["scheduled_start"], "到点时已有任务", choice{"queue", "排队等待"}, choice{"skip", "跳过本次"}, choice{"interrupt", "中断当前任务并优先执行"})
		a.numberOption(f.text["reminder"], "提前提醒", "0 至 120 分钟，填 0 关闭")
		ui.Text("定时按本机时间触发。任务周计划按游戏区服凌晨 4 点换日。同一配置的定时同时触发时，合并后按队列顺序执行。").Style(muted)
		section("运行条件")
		ui.Text("请保持 " + appName + " 正在运行。可在配置与偏好中开启菜单栏驻留，关窗后继续执行定时。").Style(muted)
		ui.Show(func() bool { return f.text["power"].Get() != "none" }, func() {
			a.flag(f.flag["scheduled_power"], "允许定时队列执行电源操作")
		})
		ui.Row().Children(func() {
			ui.Button("配置与偏好设置").Style(smallButton).OnClick(func() { a.page.Set(preferencesPage) })
		})
	})
}

type timerTask struct {
	id, label string
	enabled   bool
	selected  *ui.Signal[bool]
}

type timerDialog struct {
	profileID             string
	original              model.Timer
	new                   bool
	clock, problem        *ui.Signal[string]
	days                  *ui.Signal[[7]bool]
	once, enabled, custom *ui.Signal[bool]
	tasks                 []timerTask
}

func timerIndex(p *model.Profile, id string) (int, error) {
	i := slices.IndexFunc(p.Timers, func(t model.Timer) bool { return t.ID == id })
	if i < 0 {
		return 0, errors.New("定时已被移除，请重新选择")
	}
	return i, nil
}

func (a *desktop) editTimer(profileID, timerID string) {
	// A scope refers to persisted task UUIDs. Re-read them after queue save.
	if a.cannotConfigure() || !a.savePending() {
		return
	}
	doc := a.doc.Peek()
	p, err := profileByID(doc.base.Settings, profileID)
	if err != nil {
		a.fail(err)
		return
	}
	var t model.Timer
	if timerID == "" {
		t = model.NewTimer("08:00")
	} else {
		i, err := timerIndex(p, timerID)
		if err != nil {
			a.fail(err)
			return
		}
		t = p.Timers[i]
	}
	d := &timerDialog{
		profileID: profileID, original: t, new: timerID == "", clock: ui.NewSignal(t.Time), problem: ui.NewSignal(""),
		days: ui.NewSignal(t.Days), once: ui.NewSignal(t.Once), enabled: ui.NewSignal(t.Enabled), custom: ui.NewSignal(t.TaskIDs != nil),
	}
	for i, task := range p.Tasks {
		name := strings.TrimSpace(task.Name)
		if name == "" {
			name = doc.kind(task.Kind).Name
		}
		if !task.Enabled {
			name += " · 未启用"
		}
		selected := task.Enabled
		if t.TaskIDs != nil {
			selected = slices.Contains(*t.TaskIDs, task.ID)
		}
		d.tasks = append(d.tasks, timerTask{task.ID, fmt.Sprintf("%02d  %s", i+1, name), task.Enabled, ui.NewSignal(selected)})
	}
	a.timerEdit.Set(d)
}

func (a *desktop) timerDialog(d *timerDialog, panel ui.Element) {
	name := "编辑定时"
	if d.new {
		name = "添加定时"
	}
	panel.Label(name).Style(dialogWidth(490), s.MaxHeight(s.Percent(96)), s.Gap(11), s.Padding(16))
	ui.Text(name).Style(title)
	ui.Row().Style(s.NoShrink(true), s.Wrap(true), s.Gap(10), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Row().Style(s.Gap(12)).Children(func() {
			ui.Text("本地时间").Style(caption)
			a.textField(d.clock).Placeholder("08:00").Label("定时时间").Style(input, s.Width(82))
			for _, step := range []int{-15, 15} {
				label := "−15"
				if step > 0 {
					label = "+15"
				}
				ui.Button(label).Style(smallButton, s.Padding(0, 7)).Label("定时" + label + "分钟").Disabled(a.queueBlocked).OnClick(func() {
					clock, err := time.Parse("15:04", timerClock(d.clock.Peek()))
					if err != nil {
						d.problem.Set("时间请写作 HH:MM")
						return
					}
					d.clock.Set(clock.Add(time.Duration(step) * time.Minute).Format("15:04"))
					d.problem.Set("")
				})
			}
		})
		ui.Row().Style(s.Gap(12)).Children(func() {
			ui.Switch(d.once, "仅下次").Disabled(a.queueBlocked)
			ui.Switch(d.enabled, "启用定时").Disabled(a.queueBlocked)
		})
	})
	ui.Row().Style(s.NoShrink(true), s.Wrap(true), s.Gap(8), s.Justify(s.SpaceBetween)).Children(func() {
		ui.Row().Style(s.Gap(5)).Children(func() {
			for i, label := range weekdays {
				ui.Button(label).Label("定时周"+label).Checked(func() bool { return d.days.Get()[i] }).
					Style(s.Width(34), s.Height(32), s.Padding(0), s.Checked(s.Background(soft), s.TextColor(ink), s.BorderColor(ink))).
					Disabled(a.queueBlocked).OnClick(func() {
					days := d.days.Peek()
					days[i] = !days[i]
					if slices.Contains(days[:], true) {
						d.days.Set(days)
					}
				})
			}
		})
		ui.Row().Style(s.Gap(6)).Children(func() {
			dayPresets(d.days, a.queueBlocked)
		})
	})
	a.flag(d.custom, "只运行指定任务")
	ui.Show(d.custom, func() {
		ui.Row().Style(s.NoShrink(true), s.Gap(5)).Children(func() {
			ui.Text(func() string {
				n := 0
				for _, row := range d.tasks {
					if row.selected.Get() {
						n++
					}
				}
				return fmt.Sprintf("已选 %d / %d", n, len(d.tasks))
			}).Style(muted, s.TextColor(ink), flex)
			for _, label := range []string{"全选", "仅已启用", "清空"} {
				ui.Button(label).Style(smallButton, s.Padding(0, 7)).Disabled(a.queueBlocked).OnClick(func() {
					for _, row := range d.tasks {
						row.selected.Set(label == "全选" || label == "仅已启用" && row.enabled)
					}
				})
			}
		})
		ui.ScrollView().Style(s.MaxHeight(168), s.MinHeight(44), s.Padding(8), s.Gap(10), s.Radius(8), s.Background(tint)).Children(func() {
			if len(d.tasks) == 0 {
				ui.Text("请先在队列中添加任务").Style(muted)
			}
			for _, t := range d.tasks {
				ui.Checkbox(t.selected, t.label).Disabled(a.queueBlocked).Style(s.NoShrink(true), s.MinWidth(0)).Tooltip(t.label)
			}
		})
		ui.Text("未启用的任务不会执行。之后添加的任务需在这里单独勾选。").Style(muted)
	}, func() {
		ui.Text("按队列顺序运行全部已启用任务，包括之后新增并启用的任务。").Style(muted)
	})
	a.dialogActions(d.problem, "保存定时", func() { a.timerEdit.Set(nil) }, func() {
		if a.composing != nil {
			return
		}
		if a.configure("定时已保存", d.apply) {
			a.timerEdit.Set(nil)
		} else {
			d.problem.Set(a.status.Peek().text)
		}
	})
}

func timerClock(input string) string {
	text := strings.ReplaceAll(strings.TrimSpace(input), "：", ":")
	if (len(text) == 3 || len(text) == 4) && !strings.Contains(text, ":") {
		text = text[:len(text)-2] + ":" + text[len(text)-2:]
	}
	if clock, err := time.Parse("15:04", text); err == nil {
		return clock.Format("15:04")
	}
	return text
}

func dayPresets(days *ui.Signal[[7]bool], disabled func() bool) {
	for _, set := range [][7]bool{
		{true, true, true, true, true},
		{false, false, false, false, false, true, true},
		{true, true, true, true, true, true, true},
	} {
		ui.Button(daySummary(set)).Style(chip).Checked(func() bool { return days.Get() == set }).
			Disabled(disabled).OnClick(func() { days.Set(set) })
	}
}

func (d *timerDialog) apply(s *model.Settings) error {
	p, err := profileByID(s, d.profileID)
	if err != nil {
		return err
	}
	t := d.original
	index := -1
	if !d.new {
		index, err = timerIndex(p, d.original.ID)
		if err != nil {
			return err
		}
		// Preserve the latest claim date and the scheduler's automatic
		// deactivation of a one-shot timer while its editor was open.
		t = p.Timers[index]
	}
	if d.new || d.enabled.Peek() != d.original.Enabled {
		t.Enabled = d.enabled.Peek()
	}
	t.Time, t.Days, t.Once = timerClock(d.clock.Peek()), d.days.Peek(), d.once.Peek()
	t.TaskIDs = nil
	if d.custom.Peek() {
		ids := []string{}
		for _, task := range d.tasks {
			if task.selected.Peek() && p.TaskIndex(task.id) >= 0 {
				ids = append(ids, task.id)
			}
		}
		if len(ids) == 0 {
			return errors.New("请至少选择一项任务，或关闭指定任务范围")
		}
		t.TaskIDs = &ids
	}
	if err := t.Validate(); err != nil {
		return err
	}
	if t.Enabled && !schedule.HasTasksFor(*p, t) {
		return errors.New("定时范围内没有已启用任务，请先启用任务")
	}
	if d.new {
		p.Timers = append(p.Timers, t)
	} else {
		p.Timers[index] = t
	}
	return nil
}

func (a *desktop) toggleTimer(profileID, id string, enabled bool) {
	a.configure("定时状态已保存", func(s *model.Settings) error {
		p, err := profileByID(s, profileID)
		if err != nil {
			return err
		}
		i, err := timerIndex(p, id)
		if err != nil {
			return err
		}
		if enabled && !schedule.HasTasksFor(*p, p.Timers[i]) {
			return errors.New("定时范围内没有已启用任务，请先启用任务")
		}
		p.Timers[i].Enabled = enabled
		return nil
	})
}

func (a *desktop) deleteTimer(profileID string, t model.Timer) {
	a.ask("删除 "+t.Time+" 的定时？", "只删除这条定时计划，保留队列中的所有任务。", "确认删除", func() {
		a.configure("定时已删除", func(s *model.Settings) error {
			p, err := profileByID(s, profileID)
			if err != nil {
				return err
			}
			i, err := timerIndex(p, t.ID)
			if err != nil {
				return err
			}
			p.Timers = slices.Delete(p.Timers, i, i+1)
			return nil
		})
	})
}
