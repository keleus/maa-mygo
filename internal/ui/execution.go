package ui

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

// Follow admission once. A timer waiting for its turn has no new execution.
// A manual queue can finish before its first change reaches the renderer.
func (a *desktop) followExecution(manual bool) {
	run := a.live.Peek().Execution
	if run == nil || a.followedRun == run.ID || a.editing() || ui.Current().FocusInOverlay() || ui.Current().PopoverMenuOpen() {
		return
	}
	// A completion notification may beat the manual action's UI callback.
	// Let that callback open a short run even if no running frame was drawn.
	if !manual && run.State != model.Running && a.job.Peek() != nil {
		return
	}
	a.followedRun = run.ID
	if manual || run.State == model.Running {
		a.page.Set(executionPage)
	}
}

type executionView struct {
	id               string
	expanded, copied *ui.Signal[int]
	searching        *ui.Signal[bool]
	query            *ui.Signal[string]
	log, flow        *ui.ScrollState
}

func (a *desktop) executionViewFor(id string) *executionView {
	if a.runView == nil || a.runView.id != id {
		a.runView = &executionView{
			id: id, expanded: ui.NewSignal(-1), copied: ui.NewSignal(-1),
			searching: ui.NewSignal(false), query: ui.NewSignal(""),
			log: ui.NewScrollState(), flow: ui.NewScrollState(),
		}
	}
	return a.runView
}

func stateLabel(state model.TaskState) (string, s.Color) {
	switch state {
	case model.Running:
		return "执行中", ink
	case model.Completed:
		return "已完成", ink
	case model.Skipped:
		return "已跳过", s.Palette.TextMuted
	case model.Failed:
		return "执行失败", s.Palette.Danger
	case model.Stopped:
		return "已停止", s.Palette.Warning
	case model.Unstarted:
		return "未执行", s.Palette.TextMuted
	default:
		return "等待中", s.Palette.TextMuted
	}
}

func stateText(state func() model.TaskState) {
	ui.DynamicOn(state, func(value model.TaskState) {
		label, color := stateLabel(value)
		ui.Text(label).Style(muted, s.FontWeight(s.Semibold), s.TextColor(color), s.NoShrink(true))
	})
}

// Only executionView is retained when leaving the page. Actions and timers
// belong to the current document and are rebound on every visit.
type executionPanel struct {
	*executionView
	run  func() *workbench.Execution
	now  func() time.Time
	edit func(model.Task) func()
}

func (a *desktop) executionPage(q *queue, compact bool, editing *ui.Signal[bool]) {
	ui.DynamicOn(func() string {
		if run := a.live.Get().Execution; run != nil {
			return run.ID
		}
		return ""
	}, func(id string) {
		back := func() {
			if run := a.live.Peek().Execution; run != nil && run.CopilotProfile != "" {
				ui.Button("返回自动战斗").Style(smallButton).OnClick(func() { a.page.Set(battlePage) })
				return
			}
			ui.Button("返回任务队列").Style(smallButton).OnClick(func() { a.page.Set(queuePage) })
		}
		if id == "" {
			a.runView = nil
			ui.Column().Style(panel, flex, s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
				ui.Icon(stack).Style(s.Width(30), s.Height(30), s.TextColor(ink))
				ui.Text("暂无执行记录").Style(title)
				ui.Text("运行队列或自动战斗后，可在这里查看进度。").Style(muted)
				back()
			})
			return
		}
		view := a.executionViewFor(id)
		initial := a.live.Peek().Execution
		run := func() *workbench.Execution {
			if live := a.live.Get().Execution; live != nil && live.ID == id {
				return live
			}
			return initial
		}
		panel := executionPanel{executionView: view, run: run, now: executionClock(run)}
		if initial.CopilotProfile == "" && initial.ProfileID == q.profile.ID {
			panel.edit = func(task model.Task) func() {
				if !slices.ContainsFunc(q.tasks.Peek(), func(d *taskDraft) bool {
					return d.task.ID == task.ID && d.task.Kind == task.Kind
				}) {
					return nil
				}
				return func() {
					q.selected.Set(task.ID)
					editing.Set(true)
					a.page.Set(queuePage)
				}
			}
		}
		ui.Column().Style(flex, s.Gap(10)).Children(func() {
			panel.progressHeader(compact, back)
			body := ui.Row
			if compact {
				body = ui.Column
			}
			body().Style(flex, s.Align(s.Stretch), s.Gap(12)).Children(func() {
				panel.pipeline(initial, compact)
				view.logs(run, compact)
			})
		})
	})
}

func (v executionPanel) pipeline(initial *workbench.Execution, compact bool) {
	run := v.run
	left := ui.Column().Style(panel)
	if compact {
		left.Style(s.Height(s.Percent(44)), s.NoShrink(true))
	} else {
		left.Style(s.Width(s.Percent(40)), s.MinWidth(314), s.MaxWidth(480))
	}
	left.Children(func() {
		var headers []ui.Element
		target := ui.NewMemo(func() int {
			return slices.IndexFunc(run().Nodes, func(n workbench.Node) bool { return n.State == model.Running || n.State == model.Failed })
		})
		ui.Row().Style(panelHead, s.Height(48), s.Gap(6), s.Padding(0, 12)).Children(func() {
			ui.Text("执行流程").Style(title)
			ui.Spacer()
			ui.Text(func() string {
				p := progressOf(run())
				label := fmt.Sprintf("完成 %d / %d", p.completed, p.total)
				if p.skipped > 0 {
					label += fmt.Sprintf(" · 跳过 %d", p.skipped)
				}
				return label
			}).Style(muted, s.TextColor(ink), s.FontWeight(s.Medium), s.MinWidth(0), s.SingleLine(true))
			ui.Show(func() bool { return target.Get() >= 0 }, func() {
				iconButton("定位当前或失败步骤", locate, func() {
					if index := target.Peek(); index >= 0 && index < len(headers) {
						v.expanded.Set(-1)
						headers[index].ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center, NearestContainer: true})
					}
				})
			})
		})
		ui.ScrollView().TrackScroll(v.flow).Style(flex, s.Padding(6, 10)).Children(func() {
			for i, node := range initial.Nodes {
				header := v.node(i, node, i == len(initial.Nodes)-1, func() workbench.Node { return run().Nodes[i] })
				headers = append(headers, header)
			}
			if len(initial.Nodes) == 0 {
				ui.Text("没有启用的任务").Style(muted)
			}
		})
		if !compact {
			ui.Row().Style(panelFoot, s.Height(39)).Children(func() { ui.Text("点击步骤查看本次配置").Style(muted) })
		}
	})

}

const nodeHeight = 62

func (v executionPanel) node(i int, node workbench.Node, last bool, live func() workbench.Node) ui.Element {
	var header ui.Element
	state := func() model.TaskState { return live().State }
	task := node.Task
	spec, _ := catalog.Lookup(task.Kind)
	name := nodeName(node)
	summary := cmp.Or(node.Summary, taskSummary(task.Kind, func(key string) string {
		return paramValue(task.Params, key)
	}), spec.Hint, task.Kind)
	detail := func() string {
		n := live()
		label := summary
		if n.ShiftNumber > 0 {
			label = fmt.Sprintf("本次第 %d 班", n.ShiftNumber)
			if task.Params["plan_by_time"] == true || task.Params["cycle_plan"] == true {
				label += " · " + strings.TrimPrefix(summary, "排班表 · ")
			}
		}
		if !n.Started.IsZero() {
			if !n.Ended.IsZero() {
				return durationText(n.Ended.Sub(n.Started)) + " · " + label
			}
			if n.State == model.Running {
				return durationText(v.now().Sub(n.Started)) + " · " + label
			}
		}
		return label
	}
	expanded := func() bool { return v.expanded.Get() == i }
	toggle := func() {
		if v.expanded.Peek() == i {
			v.expanded.Set(-1)
			return
		}
		v.expanded.Set(i)
	}
	ui.Row().Style(s.NoShrink(true), s.Align(s.Stretch), s.Gap(6)).Children(func() {
		ui.Column().Style(s.Width(32), s.Align(s.Center)).Children(func() {
			rail := func(show bool) ui.Element {
				el := ui.Box().Style(s.Width(2))
				if show {
					el.Style(s.Background(line))
				}
				return el
			}
			rail(i > 0).Style(s.Height(18), s.NoShrink(true))
			ui.DynamicOn(state, func(value model.TaskState) {
				_, color := stateLabel(value)
				bg, mark := tint, fmt.Sprint(i+1)
				switch value {
				case model.Running:
					bg, color = s.Palette.Accent, s.Palette.AccentText
				case model.Completed:
					bg, mark = soft, "✓"
				case model.Failed:
					mark = "×"
				case model.Skipped:
					mark = "–"
				}
				ui.Button(mark).Label(fmt.Sprintf("节点 %d", i+1)).Style(s.Width(26), s.Height(26), s.NoShrink(true), s.Radius(13), s.Padding(0), s.Background(bg), s.BorderWidth(0), s.TextColor(color), s.FontSize(13), s.FontWeight(s.Semibold)).OnClick(toggle)
			})
			rail(!last).Style(s.Grow(1))
		})
		ui.Column().Style(flex, s.Basis(0)).Children(func() {
			header = ui.Column().Style(s.Height(nodeHeight), s.NoShrink(true), s.Justify(s.Center))
			ui.Watch(func() bool { return v.expanded.Get() < 0 && state() == model.Running }, func(follow, _ bool) {
				if follow {
					header.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
				}
			})
			ui.Watch(expanded, func(open, _ bool) {
				if open {
					header.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start, NearestContainer: true})
				}
			})
			header.Children(func() {
				ui.Button("").Label(fmt.Sprintf("第 %d 个节点 · %s", i+1, name)).Style(
					s.Height(54), s.Gap(7), s.Padding(0, 9), s.Radius(9), s.BorderWidth(0), s.Background(s.Transparent),
					s.Hover(s.Background(tint)), s.When(expanded, s.Background(tint)),
					s.When(func() bool { return state() == model.Running }, s.Background(soft))).OnClick(toggle).Children(func() {
					ui.Column().Style(flex, s.Gap(4)).Children(func() {
						ui.Text(name).Style(caption, s.SingleLine(true))
						ui.Text(detail).Style(muted, s.SingleLine(true)).Tooltip(detail)
					})
					stateText(state)
					ui.Text(func() string {
						if expanded() {
							return "⌄"
						}
						return "›"
					}).Style(muted, s.FontSize(16))
				})
			})
			ui.Show(expanded, func() { v.nodeConfiguration(node, spec, live) })
		})
	})
	return header
}

func (v executionPanel) nodeConfiguration(node workbench.Node, spec catalog.Spec, live func() workbench.Node) {
	task := node.Task
	ui.Column().Style(s.NoShrink(true), s.Padding(10, 10, 15, 10), s.Gap(9)).Children(func() {
		ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Wrap(true)).Children(func() {
			ui.Text(spec.Title+" · 本次配置（只读）").Style(caption, s.TextColor(ink))
			if v.edit != nil {
				if open := v.edit(task); open != nil {
					ui.Spacer()
					ui.Button("去队列编辑").Style(smallButton, s.Padding(0, 7)).Tooltip("编辑下次运行的配置，本次执行不受影响").OnClick(open)
				}
			}
		})
		field := func(name, value string) {
			ui.Row().Style(s.Align(s.Start), s.Gap(8), s.NoShrink(true)).Children(func() {
				ui.Text(name).Style(muted, s.Width(s.Percent(43)))
				ui.Text(cmp.Or(value, "—")).Selectable().Style(s.FontSize(12), flex, s.Basis(0))
			})
		}
		if node.Summary != "" {
			field("关卡", node.Summary)
		} else {
			field("周计划", daySummary(task.Days))
		}
		if task.Kind == "Infrast" {
			ui.DynamicOn(func() int { return live().ShiftNumber }, func(number int) {
				if number > 0 {
					field("本次选中", fmt.Sprintf("第 %d 班", number))
				}
			})
		}
		other := maps.Clone(task.Params)
		for _, f := range spec.Fields {
			value, ok := task.Params[f.Key]
			if !ok {
				continue
			}
			delete(other, f.Key)
			text := catalog.Display(f, value)
			switch {
			case f.Type == "bool":
				if b, ok := value.(bool); ok {
					text = "关闭"
					if b {
						text = "开启"
					}
				}
			case f.Key == "facility":
				rooms := listValues(text)
				for i, room := range rooms {
					rooms[i] = facilityName(room)
				}
				text = strings.Join(rooms, "、")
			case f.Key == "plan_index":
				if task.Params["plan_by_time"] == true {
					continue
				}
				if task.Params["cycle_plan"] == true {
					f.Title = "轮换起始班次"
				}
				if i, err := strconv.ParseInt(text, 10, 32); err == nil && i >= 0 {
					text = fmt.Sprintf("第 %d 班", i+1)
				}
			case f.Type == "int" || f.Type == "text":
				text = optionName(task.Kind, f.Key, func(key string) string { return paramValue(task.Params, key) })
			}
			field(f.Title, text)
		}
		for _, key := range slices.Sorted(maps.Keys(other)) {
			field(key, catalog.Display(catalog.Field{}, other[key]))
		}
	})
}

func (v *executionView) logs(run func() *workbench.Execution, compact bool) {
	ui.Column().Style(panel, flex, s.Basis(0)).Children(func() {
		searching, query := v.searching, v.query
		last := query.Peek()
		ui.Watch(query.Get, func(next, _ string) {
			if next != last {
				v.log.ScrollTo(0, 0)
				last = next
			}
		})
		// Keys are chronological positions. New rows at the top leave a
		// scrolled reader anchored even for identical messages and timestamps.
		count := ui.NewMemo(func() int { return len(run().Lines) })
		var ids []int
		rows := ui.NewMemoFunc(func() []int {
			n := count.Get()
			if needle := strings.ToLower(strings.TrimSpace(query.Get())); needle != "" {
				lines := ui.Untrack(run).Lines
				var matches []int
				for i := n - 1; i >= 0; i-- {
					if strings.Contains(strings.ToLower(lines[i]), needle) {
						matches = append(matches, i)
					}
				}
				return matches
			}
			// Grow at the front without reversing the whole log on every update.
			if n > len(ids) {
				ids = make([]int, max(n, 2*len(ids), 64))
				for i := range ids {
					ids[i] = len(ids) - 1 - i
				}
			}
			return ids[len(ids)-n:]
		}, slices.Equal)
		ui.Row().Style(panelHead, s.Height(48), s.Padding(0, 10), s.Gap(5)).Children(func() {
			ui.Show(searching, func() {
				ui.SearchField(query).Placeholder("搜索本次日志").Label("筛选日志").AutoFocus().Style(searchInput, flex)
				ui.Text(func() string { return fmt.Sprintf("%d 条", len(rows.Get())) }).Style(muted)
				ui.Button("完成").Label("退出日志搜索").Style(smallButton).OnClick(func() { query.Set(""); searching.Set(false) })
			}, func() {
				label := ui.Text("运行日志").Style(title, s.SingleLine(true))
				button := smallButton
				if compact {
					label.Style(s.FontSize(14))
					button = s.Of(smallButton, s.Padding(0, 6))
				}
				if !compact {
					ui.Text(func() string { return fmt.Sprintf("本次共 %d 条", len(run().Lines)) }).Style(muted)
				}
				ui.Spacer()
				iconButton("搜索本次日志", magnify, func() { searching.Set(true) })
				ui.Button("回到最新").Style(button).OnClick(func() { v.log.ScrollTo(0, 0) })
				ui.Button(func() string {
					if v.copied.Get() == len(run().Lines) {
						return "已复制"
					}
					return "复制全部"
				}).Style(button).Disabled(func() bool { return len(run().Lines) == 0 }).OnClick(func() {
					lines := run().Lines
					ui.Current().WriteClipboard(strings.Join(lines, "\n"))
					v.copied.Set(len(lines))
				})
			})
		})
		ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) {
			line := ui.Untrack(run).Lines[i]
			stamp, text, ok := strings.Cut(line, "\t")
			if !ok {
				stamp, text = "", line
			} else if len(stamp) > 8 {
				stamp = stamp[len(stamp)-8:]
			}
			ui.Row().Style(s.Padding(7, 14), s.Gap(12), s.Align(s.Start)).Children(func() {
				if stamp != "" {
					ui.Text(stamp).Style(muted, s.Width(60), s.NoShrink(true))
				}
				message := ui.Text(text).Selectable().Style(s.FontSize(13), flex, s.Basis(0))
				switch {
				case strings.Contains(text, "失败"), strings.HasPrefix(text, "错误"):
					message.Style(s.TextColor(s.Palette.Danger))
				case strings.Contains(text, "跳过"), strings.Contains(text, "已停止"):
					message.Style(s.TextColor(s.Palette.Warning))
				case strings.HasPrefix(text, "执行完成"), strings.Contains(text, " · 结束 · 耗时"):
					message.Style(s.TextColor(ink))
				}
			})
		}).EstimatedRowHeight(32).KeepOffset(func() bool { return v.log.Y() == 0 }).TrackScroll(v.log).Label("本次执行日志").Style(flex).Children(func() {
			ui.Text(func() string {
				if strings.TrimSpace(query.Get()) != "" {
					return "没有匹配的日志"
				}
				if run().State == model.Running {
					return "等待执行日志…"
				}
				return "本次没有日志"
			}).Style(muted, s.Padding(12))
		})
	})
}
