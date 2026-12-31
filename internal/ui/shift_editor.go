package ui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/shift"
)

type periodFields [2]*ui.Signal[string]

type shiftEditor struct {
	draft    *shift.Draft
	copyName *ui.Signal[string]
	staff    shift.Staffing
	rooms    [][]roomDraft
	roomPlan *ui.Signal[string]
	linked   *ui.Signal[bool]
	plans    []*ui.Signal[[]*periodFields]
	revision *ui.Signal[int]
	problem  *ui.Signal[string]
}

func newPeriodFields(period shift.Period) *periodFields {
	return &periodFields{ui.NewSignal(period[0].String()), ui.NewSignal(period[1].String())}
}

func newShiftEditor(data *shiftDocument, plan int) *shiftEditor {
	d := data.draft.Clone()
	if plan < 0 || plan >= len(d.Table.Plans) {
		plan = 0
	}
	e := &shiftEditor{
		draft: d, copyName: ui.NewSignal(""), staff: data.staff, rooms: newRoomDrafts(data.staff),
		roomPlan: ui.NewSignal(strconv.Itoa(plan)), linked: ui.NewSignal(d.HasPeriods()),
		revision: ui.NewSignal(0), problem: ui.NewSignal(""),
	}
	for _, plan := range d.Table.Plans {
		rows := make([]*periodFields, len(plan.Periods))
		for i, period := range plan.Periods {
			rows[i] = newPeriodFields(period)
		}
		e.plans = append(e.plans, ui.NewSignalFunc(rows, slices.Equal))
	}
	return e
}

func (e *shiftEditor) changed() {
	e.problem.Set("")
	e.revision.Set(e.revision.Peek() + 1)
}

// Only rotate when a complete, valid clock value has changed. Do not overwrite
// another field with unfinished input, even if a linked edit moves its time.
func (e *shiftEditor) change(i int, row *periodFields, side int, text string) {
	j := slices.Index(e.plans[i].Peek(), row)
	t, ok := shift.ParseTime(text, side == 1)
	if j < 0 || !ok || e.draft.Table.Plans[i].Periods[j][side] == t {
		return
	}
	if err := e.draft.Set(i, j, side, t, e.linked.Peek()); err != nil {
		e.problem.Set(err.Error())
		return
	}
	if e.linked.Peek() {
		e.syncTimes()
	}
	e.changed()
}

func (e *shiftEditor) syncTimes() {
	for i, plan := range e.plans {
		for j, row := range plan.Peek() {
			for side, value := range row {
				next := e.draft.Table.Plans[i].Periods[j][side]
				if t, ok := shift.ParseTime(value.Peek(), side == 1); ok && t != next {
					value.Set(next.String())
				}
			}
		}
	}
}

func (e *shiftEditor) validation() string {
	for i, plan := range e.plans {
		for j, row := range plan.Get() {
			for side, text := range row {
				if _, ok := shift.ParseTime(text.Get(), side == 1); !ok {
					return fmt.Sprintf("「%s」时段 %d 的%s时间无效，请按 HH:MM 填写。", e.draft.Table.Plans[i].Name, j+1, [2]string{"开始", "结束"}[side])
				}
			}
		}
	}
	return ""
}

func (e *shiftEditor) offset(minutes int) {
	if e.validation() == "" {
		e.draft.Offset(time.Duration(minutes) * time.Minute)
		e.syncTimes()
		e.changed()
	}
}

func (e *shiftEditor) fillGaps() {
	if e.validation() != "" {
		return
	}
	if err := e.draft.FillDayGaps(); err != nil {
		e.problem.Set(err.Error())
		return
	}
	e.syncTimes()
	e.changed()
}

func (e *shiftEditor) add(i int) {
	if err := e.draft.Add(i); err != nil {
		e.problem.Set(err.Error())
		return
	}
	p := e.draft.Table.Plans[i]
	e.plans[i].Set(append(slices.Clone(e.plans[i].Peek()), newPeriodFields(p.Periods[len(p.Periods)-1])))
	e.changed()
}

func (e *shiftEditor) remove(i int, row *periodFields) {
	rows := e.plans[i].Peek()
	j := slices.Index(rows, row)
	if err := e.draft.Remove(i, j); err != nil {
		e.problem.Set(err.Error())
		return
	}
	e.plans[i].Set(slices.Delete(slices.Clone(rows), j, j+1))
	e.changed()
}

func (a *desktop) shiftTimeDialog(req *shiftRequest, panel ui.Element) {
	d := req.task
	key := d.fields["filename"].value.Peek()
	lib := a.actions.Shifts
	panel.Label("编辑排班表").Style(dialogWidth(650), s.Height(640), s.MaxHeight(s.Fill), s.Gap(10), s.Padding(16))
	ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Text("编辑排班表").Style(title, flex)
		ui.Button("取消").Style(smallButton).Disabled(a.picking).OnClick(func() { a.shiftEdit.Set(nil) })
	})
	tab := ui.NewSignal(req.tab)
	taskTabs(tab, "排班表编辑", "班次时段", "房间与干员")
	draft := ui.NewAsync(nil, func(context.Context, struct{}) (*shiftDocument, error) {
		d, err := lib.Open(key)
		if err != nil {
			return nil, err
		}
		return &shiftDocument{draft: d, staff: d.Staffing()}, nil
	})
	ui.Errored(func(err error, retry func()) {
		ui.Text(err.Error()).Style(muted, s.TextColor(s.Palette.Danger))
		ui.Button("重新读取").Style(smallButton).OnClick(retry)
	}, func() {
		ui.Loading(func() { ui.Text("正在打开排班表…").Style(muted) }, func() {
			ui.DynamicOn(draft.Get, func(data *shiftDocument) {
				version := ui.NewSignal(0)
				ui.DynamicOn(version.Get, func(i int) {
					a.shiftEditForm(req, newShiftEditor(data, req.plan), tab, func() { version.Set(i + 1) })
				})
			})
		})
	})
}

func (a *desktop) shiftEditForm(req *shiftRequest, e *shiftEditor, tab *ui.Signal[int], reset func()) {
	timeProblem := ui.NewMemo(e.validation)
	invalid := ui.NewMemo(func() string {
		if err := shift.ValidateCopyLabel(e.copyName.Get()); err != nil {
			return err.Error()
		}
		return timeProblem.Get()
	})
	locked := func() bool { return a.editorLocked() || a.picking.Get() }
	rule := ui.NewSignal(req.rule)
	missingTimes := func() bool {
		e.revision.Get()
		return rule.Get() == "time" && !e.draft.HasPeriods()
	}
	ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Text("副本名").Style(caption)
		name := a.textField(e.copyName).Placeholder(e.draft.Table.Title)
		name.Label("排班表副本名").Tooltip("留空沿用「"+e.draft.Table.Title+"」，仅用于本地文件名").Style(input, flex)
		name.ReadOnly(locked).Invalid(func() bool { return shift.ValidateCopyLabel(e.copyName.Get()) != nil })
		ui.Show(func() bool { return tab.Get() == 0 }, func() {
			ui.Switch(e.linked, "锁定间隔").Disabled(func() bool { e.revision.Get(); return locked() || !e.draft.HasPeriods() }).Tooltip("修改一处起止时间时，将整张表同步平移")
		})
	})
	ui.DynamicOn(tab.Get, func(current int) {
		if current == 1 {
			a.shiftRoomForm(e, locked)
			return
		}
		a.shiftTimeForm(e, timeProblem, locked)
	})
	ui.Text(func() string {
		if text := invalid.Get(); text != "" {
			return text
		}
		if msg := e.problem.Get(); msg != "" {
			return msg
		}
		if missingTimes() {
			return "没有时段，按时段执行会全天跳过基建。请添加时段或更换选班规则。"
		}
		switch rule.Get() {
		case "cycle":
			return "副本从设定的起始班次重新轮换。保存配置后生效，原表不变。"
		case "fixed":
			return "当前使用固定方案。要根据时间换班，请在下方选择「按时段」。"
		default:
			return "按队列启动时的本机时间选班。保存配置后生效，原表不变。"
		}
	}).Style(muted, s.NoShrink(true), s.MaxLines(3), s.When(missingTimes, s.TextColor(s.Palette.Warning)), s.When(func() bool { return invalid.Get() != "" || e.problem.Get() != "" }, s.TextColor(s.Palette.Danger)))
	ui.Row().Style(s.NoShrink(true), s.Gap(6)).Children(func() {
		ui.SelectNamed(rule, []string{"fixed", "time", "cycle"}, func(key string) string {
			for _, item := range shiftRules {
				if key == item.value {
					return item.name
				}
			}
			return key
		}).Label("另存后选班规则").Tooltip("选择当前任务使用副本时的选班规则").Style(input, s.Width(112), s.MinWidth(0), s.Padding(0, 6)).Disabled(locked)
		ui.Spacer()
		ui.Button("重置").Style(control, s.Padding(0, 10)).Tooltip("恢复打开时的时段、房间和选班规则").Disabled(locked).OnClick(reset)
		ui.PrimaryButton("另存并使用").Style(control).Disabled(func() bool { return locked() || invalid.Get() != "" }).
			OnClick(func() { a.saveShift(req, e, rule.Peek()) })
	})
}

func (a *desktop) saveShift(req *shiftRequest, e *shiftEditor, rule string) {
	d := req.task
	label := strings.TrimSpace(e.copyName.Peek())
	if a.picking.Peek() || a.editorLocked() || a.composing != nil || e.validation() != "" || shift.ValidateCopyLabel(label) != nil {
		return
	}
	a.picking.Set(true)
	lib, post := a.actions.Shifts, ui.Current().Post
	doc, snapshot := a.doc.Peek(), e.draft.Clone()
	if label != "" {
		snapshot.Table.Title = label
	}
	rooms := e.editedRooms()
	go func() {
		path, err := lib.SaveCopy(snapshot, rooms...)
		post(func() {
			a.picking.Set(false)
			if a.doc.Peek() != doc || a.shiftEdit.Peek() != req {
				return
			}
			if err != nil {
				e.problem.Set(err.Error())
				return
			}
			// The plan order is unchanged, so preserve its starting index.
			if rule != req.rule {
				setShiftStrategy(d, rule)
			}
			d.fields["filename"].value.Set(path)
			a.shiftEdit.Set(nil)
			a.status.Set(message{text: "已另存排班表，保存配置后生效", draft: true})
		})
	}()
}

func (a *desktop) shiftTimeForm(e *shiftEditor, invalid *ui.Memo[string], locked func() bool) {
	now := currentMinute()
	ui.Show(func() bool { e.revision.Get(); return e.draft.HasPeriods() }, func() {
		ui.Row().Style(s.NoShrink(true), s.Gap(5)).Children(func() {
			for _, n := range []int{-60, -15, 15, 60} {
				label := map[int]string{-60: "−1 小时", -15: "−15 分钟", 15: "＋15 分钟", 60: "＋1 小时"}[n]
				ui.Button(label).Style(smallButton, flex, s.Basis(0), s.Padding(0, 2)).Disabled(func() bool {
					e.revision.Get()
					return locked() || invalid.Get() != "" || !e.draft.HasPeriods()
				}).OnClick(func() { e.offset(n) })
			}
		})
		needsFill := func() bool {
			e.revision.Get()
			day := shiftCoverage(&e.draft.Table)
			return day.gaps > 0 || day.overlaps > 0
		}
		ui.Row().Style(s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				if e.linked.Get() {
					return "修改任一时间会同步平移全表。关闭锁定可单独调整。"
				}
				return "独立编辑各时段。结束早于开始表示次日，24:00 表示当天结束。"
			}).Style(muted, flex)
			ui.Button("无缝填满全天").Tooltip("保留各时段开始时间，将结束时间顺延至下一时段开始前，消除全天空档和重叠").
				Style(smallButton, s.NoShrink(true), s.Padding(0, 8), s.When(needsFill, s.Background(soft), s.TextColor(ink), s.BorderWidth(0))).
				Disabled(func() bool {
					e.revision.Get()
					return locked() || invalid.Get() != "" || !e.draft.HasPeriods()
				}).OnClick(e.fillGaps)
		})
		ui.DynamicOn(e.revision.Get, func(_ int) { shiftTimeline(&e.draft.Table, now.Get) })
	}, func() { e.presets(locked) })
	ui.ScrollView().Style(flex, s.Gap(10)).Children(func() {
		for i, plan := range e.draft.Table.Plans {
			ui.Column().Style(s.NoShrink(true), s.Radius(12), s.Padding(10), s.Background(tint), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Gap(8)).Children(func() {
					ui.Box().Style(s.Width(10), s.Height(10), s.Radius(5), s.Background(planColor(i)))
					ui.Text(plan.Name).Style(caption, flex, s.SingleLine(true))
					ui.Button("添加时段").Label(fmt.Sprintf("给第 %d 班添加时段", i+1)).Style(smallButton, s.TextColor(ink)).
						Disabled(locked).OnClick(func() { e.add(i) })
				})
				ui.Show(func() bool { return len(e.plans[i].Get()) == 0 }, func() { ui.Text("未设时段").Style(muted) })
				ui.For(e.plans[i], func(r *periodFields) *periodFields { return r }, func(r *periodFields) {
					number := func() int { return slices.Index(e.plans[i].Get(), r) + 1 }
					ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
						for side, value := range r {
							if side == 1 {
								ui.Text(func() string {
									start, ok := shift.ParseTime(r[0].Get(), false)
									end, valid := shift.ParseTime(r[1].Get(), true)
									if ok && valid && (shift.Period{start, end}).CrossesMidnight() {
										return "次日"
									}
									return "至"
								}).Style(muted, s.Width(26))
							}
							ui.Watch(value.Get, func(text, _ string) { e.change(i, r, side, text) })
							bad := func() bool { _, ok := shift.ParseTime(value.Get(), side == 1); return !ok }
							field := a.textField(value).Placeholder("HH:MM")
							field.ReadOnly(locked).Label(func() string {
								return fmt.Sprintf("第 %d 班时段 %d %s", i+1, number(), [2]string{"开始", "结束"}[side])
							}).
								Invalid(bad).Style(input, flex, s.Basis(0), s.Padding(0, 7), s.When(bad, s.BorderColor(s.Palette.Danger)))
						}
						iconButton("删除时段", trash, func() { e.remove(i, r) }).Label(func() string { return fmt.Sprintf("删除第 %d 班时段 %d", i+1, number()) }).Disabled(locked)
					})
				})
			})
		}
	})
}
