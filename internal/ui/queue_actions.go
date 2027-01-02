package ui

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func (a *desktop) moveToEdge(q *queue, d *taskDraft, last bool) {
	items := q.tasks.Peek()
	i := slices.Index(items, d)
	if i < 0 || a.editorLocked() {
		return
	}
	to := 0
	if last {
		to = len(items)
	}
	q.tasks.Set(ui.MoveItems(items, []int{i}, to))
	q.selected.Set(d.task.ID)
}

func (a *desktop) taskLibrary(panel ui.Element, editing *ui.Signal[bool]) {
	doc := a.doc.Peek()
	q := a.editQueue()
	if run := a.temporary.Peek(); run != nil {
		editing = run.editing
	}
	query := ui.NewSignal("")
	panel.Label("任务库").Style(dialogWidth(500), s.Height(490), s.MaxHeight(s.Fill), s.Gap(12))
	ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Text("添加任务").Style(title, flex)
		ui.Button("取消").Style(smallButton).OnClick(func() { a.taskPicker.Set(false) })
	})
	kinds := ui.NewMemoFunc(func() []workbench.Kind {
		needle := strings.ToLower(strings.TrimSpace(query.Get()))
		var result []workbench.Kind
		for _, k := range doc.base.Kinds {
			if strings.Contains(strings.ToLower(k.ID+" "+k.Name+" "+k.Description), needle) {
				result = append(result, k)
			}
		}
		return result
	}, func(a, b []workbench.Kind) bool {
		return slices.EqualFunc(a, b, func(x, y workbench.Kind) bool { return x.ID == y.ID })
	})
	add := func(k workbench.Kind) {
		before := q.selected.Peek()
		a.create(q, k)
		if q.selected.Peek() != before {
			a.taskPicker.Set(false)
			editing.Set(ui.Current().Size().Peek().Width < compactWidth)
		}
	}
	search := ui.SearchField(query).Placeholder("搜索名称、用途或英文 ID")
	search.Label("搜索任务").AutoFocus().Style(searchInput, s.NoShrink(true))
	search.OnSubmit(func() {
		if items := kinds.Peek(); len(items) == 1 {
			add(items[0])
		}
	})
	ui.List(kinds, func(k workbench.Kind) string { return k.ID }, func(k workbench.Kind, _ ui.ListRow) {
		ui.Button("").Label("添加"+k.Name).Disabled(a.editorLocked).Style(
			s.Height(54), s.Gap(10), s.Padding(0, 12), s.Background(tint), s.BorderWidth(0), s.Hover(s.Background(soft)),
		).OnClick(func() { add(k) }).Children(func() {
			ui.Column().Style(flex, s.Gap(4)).Children(func() {
				ui.Text(k.Name).Style(caption, s.SingleLine(true))
				ui.Text(k.Description).Style(muted, s.SingleLine(true))
			})
			ui.Text(k.ID).Style(muted, s.MaxWidth(s.Percent(38)), s.SingleLine(true))
			ui.Text("＋").Style(s.FontSize(17), s.TextColor(ink))
		})
	}).RowHeight(58).Label("匹配的任务").Style(flex).Children(func() {
		ui.Text("没有匹配的任务").Style(muted, s.Padding(12))
	})
	ui.Text("新任务会添加到队尾，配置完成后请手动启用。").Style(muted, s.NoShrink(true))
}

func (a *desktop) afterQueueButton(f *form[model.Profile]) {
	label, prefix, heading := "队列完成后", "完成后 · ", "完整队列结束后"
	disabled := a.cannotConfigure
	if f.flag["scheduled_power"] == nil {
		label, prefix, heading = "本次结束后", "结束后 · ", "本次完成或到点停止后"
		disabled = a.queueBlocked
	}
	open := ui.NewSignal(false)
	summary := func() string {
		var labels []string
		if f.flag["close_game"].Get() {
			labels = append(labels, "关闭游戏")
		}
		if f.flag["close_emulator"].Get() {
			labels = append(labels, "关闭模拟器")
		}
		switch f.text["power"].Get() {
		case "sleep":
			labels = append(labels, "睡眠")
		case "shutdown":
			labels = append(labels, "关机")
		}
		if len(labels) == 0 {
			return prefix + "无操作"
		}
		return prefix + strings.Join(labels, "、")
	}
	button := ui.Button("").Label(label).Tooltip(summary).Style(smallButton, s.Padding(0, 9), s.Gap(4), s.MinWidth(0),
		s.When(func() bool { return f.text["power"].Get() != "none" }, s.TextColor(s.Palette.Warning))).
		Disabled(disabled).OnClick(func() { open.Set(!open.Peek()) }).Children(func() {
		ui.Text(summary).Style(s.MinWidth(0), s.SingleLine(true))
		ui.Icon(chevron).Style(s.Width(13), s.Height(13))
	})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Label("结束操作").Style(s.Width(288), s.Padding(16), s.Gap(12))
		ui.Text(heading).Style(caption, s.TextColor(ink))
		a.afterQueueControls(f)
		ui.Button("完成").Style(smallButton).OnClick(func() { open.Set(false) })
	})
}
