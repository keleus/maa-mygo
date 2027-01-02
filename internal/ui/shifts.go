package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/shift"
	"github.com/keleus/maa-mygo/internal/workbench"
)

var shiftRules = []choice{{"fixed", "固定方案"}, {"time", "按时段"}, {"cycle", "成功后轮换"}}

func shiftStrategy(d *taskDraft) string {
	if d.fields["plan_by_time"].flag.Get() {
		return "time"
	}
	if d.fields["cycle_plan"].flag.Get() {
		return "cycle"
	}
	return "fixed"
}

func setShiftStrategy(d *taskDraft, rule string) {
	d.fields["plan_by_time"].flag.Set(rule == "time")
	d.fields["cycle_plan"].flag.Set(rule == "cycle")
}

func selectShift(d *taskDraft, key string) {
	f := d.fields
	if f["filename"].value.Peek() != key {
		f["filename"].value.Set(key)
		f["plan_index"].value.Set("0")
	}
}

func shiftSource(key string) string {
	if strings.HasPrefix(key, "builtin://") {
		return "内置"
	}
	return "本地"
}

func (a *desktop) shiftSettings(d *taskDraft) {
	key := d.fields["filename"].value
	lib := a.actions.Shifts
	if lib == nil {
		a.field(d, d.fields["filename"], false)
		a.field(d, d.fields["plan_index"], false)
	} else {
		ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Button("选择排班表").Style(control, s.Background(soft), s.TextColor(ink), s.BorderWidth(0)).
				Disabled(func() bool { return a.editorLocked() || a.picking.Get() }).OnClick(func() { a.shiftPicker.Set(d) })
			ui.Button("导入 JSON…").Style(control).Disabled(func() bool { return a.editorLocked() || a.picking.Get() }).OnClick(func() {
				a.pickFile("导入排班表", false, []string{"json"}, func(path string) { a.importShift(d, path, nil) })
			})
			ui.Spacer()
			ui.Show(func() bool { return key.Get() != "" }, func() {
				iconButton("取消选择排班表", trash, func() { selectShift(d, "") }).Disabled(a.editorLocked)
			})
		})
	}
	strategy := func() string { return shiftStrategy(d) }
	selector := func() {
		a.modeBar("选班规则", shiftRules, strategy, func(value string) { setShiftStrategy(d, value) })
	}
	if lib == nil {
		selector()
		return
	}
	ui.DynamicOn(key.Get, func(ref string) {
		if ref == "" {
			ui.Text("选择资源自带的排班表，或导入本地 JSON。导入会保留原文件。").Style(muted)
			return
		}
		preview := ui.NewAsync(nil, func(context.Context, struct{}) (*shift.Table, error) { return lib.Preview(ref) })
		ui.Errored(func(err error, retry func()) {
			ui.Text(filepath.Base(ref)+" · "+err.Error()).Style(muted, s.TextColor(s.Palette.Danger))
			ui.Button("重新读取").Style(smallButton).OnClick(retry)
		}, func() {
			ui.Loading(func() { ui.Text("正在读取排班表…").Style(muted) }, func() {
				ui.DynamicOn(preview.Get, func(table *shift.Table) {
					ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
						ui.Text(shiftSource(ref)).Style(muted, s.TextColor(ink), s.FontWeight(s.Medium))
						ui.Text(table.Title).Style(caption, flex, s.SingleLine(true)).Tooltip(ref)
						for tab, label := range []string{"编辑时段", "房间干员"} {
							ui.Button(label).Style(smallButton, s.TextColor(ink), s.Padding(0, 8)).Disabled(a.editorLocked).OnClick(func() {
								index, _ := strconv.Atoi(d.fields["plan_index"].value.Peek())
								rule := shiftStrategy(d)
								if rule == "time" {
									index, _ = table.Select(time.Now())
								}
								a.shiftEdit.Set(&shiftRequest{task: d, rule: rule, tab: tab, plan: max(index, 0)})
							})
						}
					})
					selector()
					a.shiftPlans(d, table, strategy)
				})
			})
		})
	})
}

func (a *desktop) shiftLibraryDialog(d *taskDraft, panel ui.Element) {
	panel.Label("选择排班表").Style(dialogWidth(560), s.Height(510), s.MaxHeight(s.Fill), s.Gap(12))
	query, path, problem := ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	source := ui.NewSignal(0)
	lib := a.actions.Shifts
	rows := ui.NewAsync(nil, func(ctx context.Context, _ struct{}) ([]workbench.Result, error) { return lib.List(ctx), nil })
	ui.Text("选择排班表").Style(title)
	segments(source, "排班表来源", "全部", "内置", "本地副本")
	filtered := ui.NewMemoFunc(func() []workbench.Result {
		needle, tab := strings.ToLower(strings.TrimSpace(query.Get())), source.Get()
		var out []workbench.Result
		for _, r := range rows.Get() {
			builtin := strings.HasPrefix(r.Path, "builtin://")
			if tab == 1 && !builtin || tab == 2 && builtin {
				continue
			}
			if strings.Contains(strings.ToLower(r.Name+" "+r.Summary+" "+filepath.Base(r.Path)), needle) {
				out = append(out, r)
			}
		}
		return out
	}, slices.Equal)
	choose := func(key string) {
		if !a.editorLocked() && !a.picking.Peek() {
			selectShift(d, key)
			a.shiftPicker.Set(nil)
		}
	}
	search := ui.SearchField(query).Placeholder("搜索表名或文件名")
	search.Label("搜索排班表").AutoFocus().Style(searchInput, s.NoShrink(true))
	search.OnSubmit(func() {
		if items := filtered.Peek(); len(items) == 1 {
			choose(items[0].Path)
		}
	})
	ui.Loading(func() { ui.Text("正在查找排班表…").Style(muted, flex) }, func() {
		ui.List(filtered, func(r workbench.Result) string { return r.Path }, func(r workbench.Result, row ui.ListRow) {
			ui.Button("").Label("使用排班表 "+r.Name).Tooltip(r.Path).Checked(d.fields["filename"].value.Peek() == r.Path).
				Style(s.Height(52), s.Gap(10), s.Padding(0, 12), s.Background(tint), s.BorderWidth(0), s.Checked(s.Background(soft)), s.Hover(s.Background(soft))).
				OnClick(func() { choose(r.Path) }).Children(func() {
				ui.Column().Style(flex, s.Gap(3)).Children(func() {
					ui.Text(r.Name).Style(caption, s.SingleLine(true))
					ui.Text(r.Summary).Style(muted, s.SingleLine(true))
				})
				ui.Text(shiftSource(r.Path)).Style(muted, s.TextColor(ink))
			})
		}).RowHeight(56).Label("可用排班表").Style(flex).Children(func() {
			ui.Text("没有匹配的排班表。可导入本地文件，或在更新中心同步资源。").Style(muted, s.Padding(12))
		})
	})
	ui.Text("导入后使用独立副本，原文件保持不变。").Style(muted)
	ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
		a.textField(path).Label("排班表路径").Placeholder("粘贴 JSON 文件路径").Style(input, flex)
		ui.Button("导入").Style(smallButton).Disabled(func() bool { return a.picking.Get() || strings.TrimSpace(path.Get()) == "" || a.editorLocked() }).
			OnClick(func() { a.importShift(d, strings.TrimSpace(path.Peek()), problem) })
	})
	ui.Show(func() bool { return problem.Get() != "" }, func() { ui.Text(problem).Style(muted, s.TextColor(s.Palette.Danger), s.MaxLines(2)) })
	ui.Row().Style(s.Justify(s.End), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Button("取消").Style(control).Disabled(a.picking).OnClick(func() { a.shiftPicker.Set(nil) })
		ui.Button("选择本地文件…").Style(control).Disabled(a.picking).OnClick(func() {
			a.pickFile("导入排班表", false, []string{"json"}, func(path string) { a.importShift(d, path, problem) })
		})
	})
}

// Keep file work out of rendering, including large JSON imports. A dismissed
// dialog's late result must never change another task or supersede later edits.
func (a *desktop) importShift(d *taskDraft, path string, problem *ui.Signal[string]) {
	lib := a.actions.Shifts
	if a.picking.Peek() || a.editorLocked() || lib == nil || a.composing != nil {
		return
	}
	a.picking.Set(true)
	doc, post := a.doc.Peek(), ui.Current().Post
	prior := d.fields["filename"].value.Peek()
	go func() {
		saved, err := lib.Import(path)
		post(func() {
			a.picking.Set(false)
			if a.doc.Peek() != doc || a.editQueue().current() != d || d.fields["filename"].value.Peek() != prior || problem != nil && a.shiftPicker.Peek() != d {
				return
			}
			if err != nil {
				if problem != nil {
					problem.Set(err.Error())
				} else {
					a.fail(err)
				}
				return
			}
			selectShift(d, saved)
			a.shiftPicker.Set(nil)
			a.status.Set(message{text: "已导入排班表副本，保存配置后生效", draft: true})
		})
	}()
}

func (a *desktop) shiftPlans(d *taskDraft, table *shift.Table, strategy func() string) {
	index := d.fields["plan_index"].value
	selected := func() int {
		if index.Get() == "" {
			return 0
		}
		n, err := strconv.Atoi(index.Get())
		if err != nil || n < 0 || n >= len(table.Plans) {
			return -1
		}
		return n
	}
	now := currentMinute()
	auto := func() bool { return strategy() == "time" }
	current := ui.NewMemo(func() int {
		if auto() {
			i, _ := table.Select(now.Get())
			return i
		}
		return selected()
	})
	ui.DynamicOn(strategy, func(rule string) {
		switch rule {
		case "time":
			if !table.HasPeriods() {
				ui.Text("这张表没有时段，按时段运行会跳过基建。请点「编辑时段」生成，或改用固定方案、成功后轮换。").Style(muted, s.TextColor(s.Palette.Warning))
				return
			}
			shiftTimeline(table, now.Get)
			ui.Text(func() string {
				clock := now.Get().Format("15:04")
				if i := current.Get(); i >= 0 {
					return "本机 " + clock + " · 当前匹配「" + table.Plans[i].Name + "」"
				}
				return "本机 " + clock + " · 无匹配时段，此刻启动队列会跳过基建，继续后续任务。"
			}).Style(muted, s.TextColor(ink), s.When(func() bool { return current.Get() < 0 }, s.TextColor(s.Palette.Warning)))
		case "cycle":
			doc := a.doc.Peek()
			lib, profileID := a.actions.Shifts, doc.queues[doc.current.Peek()].profile.ID
			type cursor struct {
				initial   int
				completed uint64
			}
			next := ui.NewAsync(func() cursor { return cursor{selected(), a.live.Get().Completed} }, func(_ context.Context, at cursor) (int, error) {
				return lib.Next(profileID, table.Key, at.initial, len(table.Plans)), nil
			})
			ui.Loading(func() { ui.Text("正在读取轮换进度…").Style(muted) }, func() {
				ui.Text(func() string {
					if i := next.Get(); i >= 0 {
						return "下一班「" + table.Plans[i].Name + "」· 下方选择起始班次，成功后依次轮换。"
					}
					return "请选择起始班次。"
				}).Style(muted, s.TextColor(ink))
			})
		default:
			ui.Text("每次使用下方选中的方案。").Style(muted)
		}
	})
	ui.Show(func() bool { return selected() < 0 }, func() {
		ui.Button("原方案不存在 · 恢复第一班").Style(smallButton, s.TextColor(s.Palette.Danger)).
			Disabled(a.editorLocked).OnClick(func() { index.Set("0") })
	})
	ui.DynamicOn(auto, func(readOnly bool) {
		ui.Column().Label("排班方案").Style(s.NoShrink(true), s.Gap(5)).Children(func() {
			for i, plan := range table.Plans {
				on := func() bool { return current.Get() == i }
				style := s.Of(s.NoShrink(true), s.MinHeight(42), s.Padding(9, 12), s.Gap(10), s.Radius(9), s.Background(tint), s.BorderWidth(0), s.When(on, s.Background(soft), s.TextColor(ink)))
				label := fmt.Sprintf("方案 %d · %s", i+1, plan.Name)
				contents := func() {
					ui.Box().Style(s.Width(9), s.Height(9), s.Radius(5), s.Background(planColor(i)))
					ui.Text(plan.Name).Style(caption, s.SingleLine(true), flex)
					ui.Text(periodLabel(plan)).Style(muted, s.MaxWidth(s.Percent(55)), s.When(on, s.TextColor(ink)))
					ui.Show(on, func() {
						mark := "✓"
						if readOnly {
							mark = "当前"
						}
						ui.Text(mark).Style(muted, s.TextColor(ink), s.FontWeight(s.Bold), s.NoShrink(true))
					})
				}
				if readOnly {
					ui.Row().Label(label).Tooltip(plan.Label()).Style(style).Children(contents)
				} else {
					ui.Button("").Label(label).Tooltip(plan.Label()).Checked(on).Disabled(a.editorLocked).
						Style(style, s.Hover(s.Background(soft))).OnClick(func() { index.Set(strconv.Itoa(i)) }).Children(contents)
				}
			}
		})
	})
}

func periodLabel(plan shift.Plan) string {
	if len(plan.Periods) == 0 {
		return "未设时段"
	}
	return strings.TrimSpace(strings.TrimPrefix(plan.Label(), plan.Name))
}
