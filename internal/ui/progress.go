package ui

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

// Progress counts queue entries, never seconds or individual MaaCore steps.
// Skipped entries advance the cursor without being counted as successes.
type runProgress struct {
	total, completed, skipped, failed, stopped, unstarted, waiting int
	current                                                        int
	name, next, failure                                            string
}

func nodeName(n workbench.Node) string {
	if n.Task.Name != "" {
		return n.Task.Name
	}
	spec, _ := catalog.Lookup(n.Task.Kind)
	return cmp.Or(spec.Title, n.Task.Kind)
}

func progressOf(run *workbench.Execution) runProgress {
	p := runProgress{total: len(run.Nodes)}
	for i, n := range run.Nodes {
		switch n.State {
		case model.Completed:
			p.completed++
		case model.Skipped:
			p.skipped++
		case model.Failed:
			p.failed++
			p.failure = nodeName(n)
		case model.Stopped:
			p.stopped++
		case model.Unstarted:
			p.unstarted++
		case model.Running:
			p.current, p.name = i+1, nodeName(n)
		default:
			p.waiting++
			if p.next == "" {
				p.next = nodeName(n)
			}
		}
	}
	return p
}

func (p runProgress) processed() int { return p.completed + p.skipped + p.failed + p.stopped }

func (p runProgress) headline(state model.TaskState) string {
	if state == model.Running {
		if p.name != "" {
			return fmt.Sprintf("%02d / %02d  %s", p.current, p.total, p.name)
		}
		if p.waiting > 0 {
			return "正在准备任务"
		}
		return "正在收尾"
	}
	if p.failure != "" {
		return p.failure + " · 执行失败"
	}
	var parts []string
	for _, item := range []struct {
		n    int
		name string
	}{{p.completed, "完成"}, {p.skipped, "跳过"}, {p.failed, "失败"}, {p.stopped, "停止"}, {p.unstarted, "未执行"}} {
		if item.n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d 项", item.name, item.n))
		}
	}
	return cmp.Or(strings.Join(parts, " · "), "没有可执行的任务")
}

func durationText(d time.Duration) string {
	seconds := max(int64(d/time.Second), 0)
	if seconds >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	}
	return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
}

// The visible run and its active node share a single timer. It is removed
// when the execution page unmounts or the run reaches a terminal state.
func executionClock(run func() *workbench.Execution) func() time.Time {
	now := ui.NewSignal(time.Now())
	ctx := ui.Current()
	ui.Watch(func() bool { return run().State == model.Running }, func(active, _ bool) {
		if !active {
			return
		}
		var cancel func()
		var tick func()
		tick = func() { now.Set(time.Now()); cancel = ctx.After(time.Second, tick) }
		cancel = ctx.After(time.Second, tick)
		ui.OnCleanup(func() { cancel() })
	})
	return now.Get
}

func (v executionPanel) elapsed() {
	ui.Text(func() string {
		r := v.run()
		switch {
		case r.Started.IsZero():
			return ""
		case !r.Ended.IsZero():
			return "用时 " + durationText(r.Ended.Sub(r.Started))
		case r.State == model.Running:
			return "已用 " + durationText(v.now().Sub(r.Started))
		default:
			return ""
		}
	}).Style(caption, s.NoShrink(true))
}

func (v executionPanel) progressHeader(compact bool, back func()) {
	run := v.run
	stats := ui.NewMemo(func() runProgress { return progressOf(run()) })
	headline := func() string { return stats.Get().headline(run().State) }
	detail := func() string {
		r, p := run(), stats.Get()
		s := r.Profile + " · " + r.Action
		if !r.Started.IsZero() {
			s += " · " + r.Started.Format("15:04:05") + " 开始"
		}
		if r.State == model.Running && p.next != "" {
			s += "    下一项 · " + p.next
		}
		return s
	}
	summary := ui.Column().Style(panel, s.NoShrink(true), s.Padding(14, 18), s.Gap(10))
	if compact {
		summary.Style(s.Padding(9, 12), s.Gap(6))
	}
	summary.Children(func() {
		ui.Row().Style(s.Gap(10), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(func() model.TaskState { return run().State }, func(state model.TaskState) {
				label, color := stateLabel(state)
				bg := soft
				if state == model.Failed || state == model.Stopped || state == model.Skipped {
					bg = tint
				}
				ui.Text(label).Style(muted, s.FontWeight(s.Semibold), s.TextColor(color), s.Background(bg), s.Padding(6, 10), s.Radius(16), s.NoShrink(true))
			})
			ui.Column().Style(flex, s.Gap(5)).Children(func() {
				el := ui.Text(headline).Role(ui.RoleStatus).Tooltip(headline).Style(title, s.SingleLine(true))
				if compact {
					el.Style(s.FontSize(13))
				} else {
					ui.Text(detail).Style(muted, s.SingleLine(true)).Tooltip(detail)
				}
			})
			if !compact {
				v.elapsed()
			}
			back()
		})
		if compact {
			ui.Row().Style(s.Gap(8)).Children(func() {
				ui.Text(func() string {
					if p := stats.Get(); run().State == model.Running && p.next != "" {
						return "下一项 · " + p.next
					}
					return detail()
				}).Style(muted, flex, s.SingleLine(true)).Tooltip(detail)
				v.elapsed()
			})
		}
		ui.ProgressBar(func() float64 {
			p := stats.Get()
			if p.total == 0 && run().State == model.Running {
				return -1
			}
			return float64(p.processed()) / float64(max(p.total, 1))
		}).Label(func() string { p := stats.Get(); return fmt.Sprintf("已处理 %d / %d 项", p.processed(), p.total) }).
			Style(s.NoShrink(true), s.Height(6), s.Background(line), s.TextColor(ink),
				s.When(func() bool { return run().State == model.Failed }, s.TextColor(s.Palette.Danger)),
				s.When(func() bool { return run().State == model.Stopped }, s.TextColor(s.Palette.Warning)))
	})
}

func (a *desktop) trackingRun() bool {
	r := a.live.Get().Execution
	return r != nil && r.State == model.Running && a.page.Get() != executionPage
}

// The running snapshot can belong to a scheduled profile different from the
// current editor. Label it with the run's own profile and task.
func (a *desktop) activity(compact bool) {
	ui.Show(a.trackingRun, func() {
		text := func() string {
			r := a.live.Get().Execution
			if r == nil {
				return ""
			}
			p := progressOf(r)
			if compact {
				return p.headline(r.State)
			}
			return r.Profile + " · " + p.headline(r.State)
		}
		button := ui.Button("").Label("查看执行进度").Tooltip(text).Style(control, s.Background(soft), s.TextColor(ink),
			s.BorderWidth(0), s.Radius(18), s.MinWidth(0), s.MaxWidth(310), s.Gap(7), s.Hover(s.Background(s.Palette.SurfacePressed))).
			OnClick(func() { a.page.Set(executionPage) })
		if compact {
			button.Style(flex, s.Padding(0, 10))
		}
		button.Children(func() {
			ui.Icon(pageSymbols[executionPage]).Style(s.Width(17), s.Height(17))
			ui.Text(text).Style(caption, s.SingleLine(true), s.MinWidth(0))
		})
	}, func() {
		if compact {
			return
		}
		ui.Show(a.busy, func() {
			ui.Show(func() bool {
				return a.page.Get() != executionPage || a.live.Get().Execution == nil || a.live.Get().Execution.State != model.Running
			}, func() {
				ui.Column().Style(s.MinWidth(0), s.Gap(6), s.MaxWidth(210)).Children(func() {
					ui.Text(func() string { return cmp.Or(a.live.Get().Title, a.status.Get().text, "正在处理…") }).Style(muted, s.SingleLine(true))
					ui.ProgressBar(-1.0).Label("正在处理").Style(s.Height(4))
				})
			})
		}, func() {
			ui.Show(func() bool { return a.live.Get().Next != "" }, func() {
				ui.Button("").Label("查看定时计划").Tooltip(func() string { return a.live.Get().Next }).Style(smallButton, s.Background(s.Transparent), s.BorderWidth(0),
					s.MinWidth(0), s.MaxWidth(230), s.Gap(6), s.TextColor(s.Palette.TextMuted), s.Hover(s.Background(s.Palette.SurfaceHover))).
					OnClick(func() { a.page.Set(timersPage) }).Children(func() {
					ui.Icon(pageSymbols[timersPage]).Style(s.Width(16), s.Height(16))
					ui.Text(func() string { return a.live.Get().Next }).Style(muted, s.MinWidth(0), s.SingleLine(true))
				})
			})
		})
	})
}
