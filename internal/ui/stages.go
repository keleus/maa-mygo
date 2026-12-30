package ui

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/calendar"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func (a *desktop) stageClient() string {
	doc := a.doc.Peek()
	if doc.settings == nil {
		return ""
	}
	q := doc.queues[doc.current.Peek()]
	return doc.settings.profiles[q.profile.ID].text["client"].Peek()
}

func stageLabel(code string) string {
	if code == "" {
		return "当前 / 上次"
	}
	if name, ok := calendar.AnnihilationName(code); ok {
		return name
	}
	return code
}

const stageRowHeight = 42

func (a *desktop) stageEditor(plan *stagePlan) {
	ui.Column().Style(flex, s.Basis(0), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Height(16), s.Gap(6)).Children(func() {
			ui.Text("作战关卡").Style(caption)
			ui.Show(plan.alternate, func() {
				ui.Text("拖动排序").Style(muted)
				ui.Spacer()
				ui.Button("添加关卡").Style(smallButton, s.Height(22), s.TextColor(ink)).Disabled(a.editorLocked).OnClick(func() {
					plan.rows.Set(append(slices.Clone(plan.rows.Peek()), ui.NewSignal("")))
				})
			})
		})
		ui.DynamicOn(plan.alternate.Get, func(alternate bool) {
			if alternate {
				a.stageList(plan.rows)
				return
			}
			a.stageRow(plan.rows.Peek()[0], nil, nil)
			ui.Text("可搜索材料或手动输入编号").Style(muted)
		})
	})
}

// Reserve the same space for actions in either mode so the first selector
// stays aligned with the other fields when the list expands.
func (a *desktop) stageRow(value *ui.Signal[string], rowLabel func() string, controls func()) {
	ui.Row().Style(s.Height(stageRowHeight), s.Gap(6)).Children(func() {
		var field ui.Element
		if a.actions.Stages == nil {
			field = a.textField(value).Placeholder("当前 / 上次").Style(input, flex)
		} else {
			field = a.stageSelect(value)
		}
		text := "搜索关卡"
		searchLabel := func() string { return "选关" }
		if rowLabel != nil {
			field.Label(func() string { return "选择" + rowLabel() })
			text = "搜索"
			searchLabel = func() string { return "搜索" + rowLabel() }
		} else {
			field.Label("作战关卡")
		}
		ui.Row().Style(s.Width(108), s.Height(s.Fill), s.Gap(2)).Children(func() {
			if a.actions.Stages != nil {
				ui.Button(text).Label(searchLabel).Style(smallButton, flex, s.Padding(0, 3)).
					Tooltip("按名称、材料搜索或手动输入关卡编号").Disabled(a.editorLocked).
					OnClick(func() { a.stageValue.Set(value) })
			}
			if controls != nil {
				controls()
			}
		})
	})
}

// Build the catalog only on opening. The virtual list keeps the full story
// index keyboard-accessible without mounting hundreds of rows on each edit.
func (a *desktop) stageSelect(value *ui.Signal[string]) ui.Element {
	sel := ui.SelectBase(value)
	sel.Trigger.Tooltip(func() string { return stageLabel(value.Get()) })
	sel.Trigger.Style(input, flex, s.Basis(0), s.Gap(6), s.Hover(s.Background(tint))).Disabled(a.editorLocked).Children(func() {
		ui.Text(func() string { return stageLabel(value.Get()) }).Style(flex, s.SingleLine(true))
		ui.Icon(chevron).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(s.Width(330), s.MaxWidth(s.Fill), s.MaxHeight(340), s.Background(paper), s.Padding(4), s.Radius(9),
			s.BorderWidth(1), s.BorderColor(line), s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, 0.16)}))
		rows := a.actions.Stages(a.stageClient(), "", false)
		codes := make([]string, 0, len(rows))
		byCode := make(map[string]workbench.Stage, len(rows))
		for _, row := range rows {
			codes = append(codes, row.Code)
			byCode[row.Code] = row
		}
		sel.Items(codes, func(code string, item ui.Element) {
			stage := byCode[code]
			detail := stage.Detail
			if detail == "" {
				detail = stage.Name
			}
			if name, ok := calendar.AnnihilationName(code); ok && detail == name {
				detail = "剿灭作战"
			}
			item.Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(0, 8), s.Radius(5),
				s.Checked(s.Background(soft), s.TextColor(ink)), s.Focused(s.Background(ink), s.TextColor(paper))).Children(func() {
				ui.Text(stageLabel(code)).Style(caption, s.SingleLine(true), s.MaxWidth(125))
				ui.Text(detail).Style(flex, s.SingleLine(true), s.FontSize(12)).Tooltip(stage.Name + " " + stage.Detail)
				if !stage.Open {
					ui.Text("未开放").Style(s.FontSize(12))
				}
			})
		}).RowHeight(32).ItemLabel(stageLabel)
	})
	return sel.Trigger
}

var stageGrip = glyph("M8 5h1 M15 5h1 M8 12h1 M15 12h1 M8 19h1 M15 19h1")

func (a *desktop) stageList(rows *ui.Signal[[]*ui.Signal[string]]) {
	// Values may repeat, particularly when adding new rows. Key by
	// signal identity so a popup or a drag stays with the correct row.
	list := ui.List(rows, func(v *ui.Signal[string]) *ui.Signal[string] { return v }, func(value *ui.Signal[string], row ui.ListRow) {
		label := func() string { return fmt.Sprintf("第 %d 个候选关卡", row.Index()+1) }
		row.Element().Label(label).OnDragMissed(func(ui.Point) {})
		a.stageRow(value, label, func() {
			ui.Row().Label(func() string { return "拖动" + label() }).Style(s.Gap(2), s.Width(38), s.Height(s.Fill)).Children(func() {
				ui.Icon(stageGrip).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string { return fmt.Sprintf("%02d", row.Index()+1) }).Style(muted)
			})
			iconButton("移除关卡", trash, func() {
				items := rows.Peek()
				if i := slices.Index(items, value); i >= 0 && len(items) > 1 {
					rows.Set(slices.Delete(slices.Clone(items), i, i+1))
				}
			}).Label(func() string { return "移除" + label() }).Disabled(func() bool { return a.editorLocked() || len(rows.Get()) == 1 })
		})
	}).RowHeight(stageRowHeight).Label("候选关卡列表").SelectionColor(s.Transparent).
		Reorder(func(indices []int, to int) {
			if !a.editorLocked() {
				rows.Set(ui.MoveItems(rows.Peek(), indices, to))
			}
		}).Style(s.NoShrink(true), s.Height(func() float32 { return float32(min(5, len(rows.Get())) * stageRowHeight) }))
	ui.Watch(func() int { return len(rows.Get()) }, func(count, prev int) {
		if prev > 0 && count > prev {
			list.ScrollTo(count-1, s.End)
		}
	})
	// Warn for known always-open choices. An unknown code may be a
	// limited event, so don't infer permanence from today's availability.
	blocker := ui.NewMemo(func() string {
		items := rows.Get()
		for _, item := range items[:len(items)-1] {
			code := item.Get()
			if _, ok := calendar.AnnihilationName(code); ok {
				return stageLabel(code)
			}
			switch code {
			case "", "1-7", "R8-11", "12-17-HARD", "OF-1", "OF-F3", "LS", "LS-5", "LS-6":
				return stageLabel(code)
			}
		}
		return ""
	})
	ui.Text(func() string {
		if name := blocker.Get(); name != "" {
			return "「" + name + "」每天都可选，排在它后面的关卡不会被选中。"
		}
		return "按顺序只刷当天开放的第一个关卡，全部未开放则跳过。"
	}).Style(muted, s.When(func() bool { return blocker.Get() != "" }, s.TextColor(s.Palette.Warning)))
}

func (a *desktop) stageDialog(value *ui.Signal[string], panel ui.Element) {
	panel.Label("选择作战关卡").Style(dialogWidth(580), s.Height(490), s.Gap(14))
	query, open := ui.NewSignal(""), ui.NewSignal(false)
	requiresCode := a.targetEdit.Peek() != nil
	ui.Row().Style(s.NoShrink(true), s.Gap(12)).Children(func() {
		ui.Text("选择作战关卡").Style(title)
		ui.Spacer()
		ui.Checkbox(open, "仅显示开放关卡")
	})
	choose := func(code string) {
		if !a.editorLocked() {
			value.Set(code)
			a.stageValue.Set(nil)
		}
	}
	search := ui.SearchField(query).Placeholder("搜索名称、材料或输入关卡编号")
	search.Label("搜索关卡").AutoFocus().Style(searchInput, s.NoShrink(true))
	filtered := ui.NewMemoFunc(func() []workbench.Stage {
		stages := a.actions.Stages(a.stageClient(), strings.TrimSpace(query.Get()), open.Get())
		if requiresCode {
			return slices.DeleteFunc(slices.Clone(stages), func(row workbench.Stage) bool { return row.Code == "" })
		}
		return stages
	}, slices.Equal)
	search.OnSubmit(func() {
		if rows := filtered.Get(); len(rows) > 0 {
			choose(rows[0].Code)
		}
	})
	ui.List(filtered, func(stage workbench.Stage) string { return stage.Code }, func(stage workbench.Stage, row ui.ListRow) {
		label := stage.Code
		if label == "" {
			label = stageLabel("")
		}
		ui.Button("").Label("选择 "+label).Style(s.Height(s.Fill), s.Gap(12), s.Padding(0, 12), s.BorderWidth(0), s.Background(tint),
			s.Hover(s.Background(soft))).Disabled(a.editorLocked).OnClick(func() {
			choose(stage.Code)
		}).Children(func() {
			ui.Text(label).Style(caption, s.TextColor(ink), s.Width(100), s.SingleLine(true))
			ui.Column().Style(flex, s.Gap(3)).Children(func() {
				ui.Text(stage.Name).Style(caption, s.SingleLine(true))
				if stage.Detail != "" {
					ui.Text(stage.Detail).Style(muted, s.SingleLine(true)).Tooltip(stage.Detail)
				}
			})
			if !stage.Open {
				ui.Text("未开放").Style(muted)
			}
		})
	}).Style(flex, s.Gap(5)).RowHeight(52).Label("关卡列表").Children(func() {
		ui.Text("没有匹配的关卡，请检查编号或开放筛选。").Style(muted, s.Padding(20))
	})
	ui.Row().Style(s.Justify(s.End), s.Gap(8), s.NoShrink(true)).Children(func() {
		if !requiresCode {
			ui.Button("使用当前关卡").Disabled(a.editorLocked).OnClick(func() { choose("") })
		}
		ui.Button("关闭").OnClick(func() { a.stageValue.Set(nil) })
	})
}
