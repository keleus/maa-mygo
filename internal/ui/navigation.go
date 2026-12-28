package ui

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *desktop) view() {
	c := ui.Current()
	a.post = c.Post
	a.observeStatus(c)
	ui.OnCleanup(func() {
		if job := a.job.Peek(); job != nil {
			job.cancel()
			a.job.Set(nil)
			a.stopping.Set(false)
		}
		a.post = nil
		if a.actions.Editing != nil {
			a.actions.Editing(false)
		}
		a.closeAfterStop = false
	})
	a.shortcutActions()
	ui.DynamicOn(a.doc.Get, func(doc *document) {
		ui.Watch(doc.dark.Get, func(dark, _ bool) { c.SetTheme(theme(dark)) })
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
			a.header(doc)
			if doc.settings != nil {
				a.navigation()
			}
			ui.DynamicOn(doc.queue, func(q *queue) {
				if q == nil {
					ui.Column().Style(flex, s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
						ui.Text("没有可用的配置").Style(title)
						ui.Button("新建配置").Disabled(a.actions.Configure == nil).OnClick(func() { a.editProfile("new") })
					})
					return
				}
				ui.DynamicOn(a.page.Get, func(where page) {
					ui.Row().Style(flex, s.Align(s.Stretch), s.Gap(16), s.Padding(0, 20)).Children(func() {
						if doc.settings != nil {
							switch where {
							case battlePage:
								a.battle(doc, q)
								return
							case resultsPage:
								a.results(doc, q)
								return
							case timersPage:
								a.timers(doc, q)
								return
							case historyPage:
								a.history()
								return
							case devicePage:
								a.device(doc, q)
								return
							case preferencesPage:
								a.preferences(doc, q)
								return
							case updatesPage:
								a.updates(doc)
								return
							}
						}
						a.list(doc, q)
						ui.Column().Style(flex, panel).Children(func() {
							ui.DynamicOn(q.current, func(d *taskDraft) {
								if d == nil {
									a.empty(doc, q)
								} else {
									a.inspector(doc, q, d)
								}
							})
						})
					})
				})
			})
			a.footer(doc)
		})
	})
	a.dialogs()
	a.messageDialogs()
}

func (a *desktop) navigation() {
	ui.Row().Style(s.Height(44), s.NoShrink(true), s.Gap(4), s.Padding(0, 20, 10, 20)).Children(func() {
		for _, p := range pages {
			on := func() bool { return a.page.Get() == p.id }
			ui.Button(p.label).Checked(on).Tooltip(ui.ShortcutText(ui.Cmd, p.key)).
				Style(control, s.Padding(0, 10), s.NoShrink(true), s.BorderWidth(0), s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted),
					s.Hover(s.Background(s.Palette.SurfaceHover)), s.Checked(s.Background(soft), s.TextColor(ink), s.FontWeight(s.Semibold))).
				OnClick(func() { a.page.Set(p.id) })
		}
		ui.Spacer()
		ui.Text(func() string {
			st := a.live.Get()
			if st.Busy {
				return st.Title
			}
			return st.Next
		}).Style(muted, s.MinWidth(0), s.MaxWidth(s.Percent(25)), s.SingleLine(true))
	})
}

func queueEnabled(q *queue) bool {
	return q != nil && slices.ContainsFunc(q.tasks.Get(), func(d *taskDraft) bool { return d.enabled.Get() })
}

func (a *desktop) runQueue(action, taskID string) {
	if a.queueBlocked() || a.actions.Perform == nil || a.composing != nil {
		return
	}
	doc := a.doc.Peek()
	q := doc.queue()
	if q == nil || !doc.base.CoreReady {
		return
	}
	if action == "run" && !queueEnabled(q) {
		a.status.Set(message{text: "请先启用要运行的任务", failed: true})
		return
	}
	if action == "run" && doc.settings != nil {
		if f := doc.settings.profiles[q.profile.ID]; f != nil {
			power := f.text["power"].Peek()
			if power == "sleep" || power == "shutdown" {
				label := map[string]string{"sleep": "睡眠", "shutdown": "关机"}[power]
				a.ask("确认运行任务？", fmt.Sprintf("「%s」已设置任务完成后%s。请先保存其他应用中的工作。", q.profile.Name, label),
					"确认运行", func() { a.perform(action, taskID) })
				return
			}
		}
	}
	a.perform(action, taskID)
}

func (a *desktop) history() {
	ui.Column().Style(flex, panel).Children(func() {
		query := a.historyQuery
		filtered := ui.NewMemo(func() string {
			q := strings.ToLower(strings.TrimSpace(query.Get()))
			state := a.live.Get()
			var lines []string
			for _, line := range state.Lines {
				if q == "" || strings.Contains(strings.ToLower(line), q) {
					lines = append(lines, line)
				}
			}
			return strings.Join(lines, "\n")
		})
		ui.Row().Style(panelHead).Children(func() {
			ui.Text("运行记录").Style(title)
			ui.SearchField(query).Label("搜索记录").Placeholder("搜索记录").Style(s.Height(31), s.MaxWidth(320), flex)
			ui.Spacer()
			ui.MenuButton("运行统计", func(m *ui.Menu) {
				for _, n := range []int{1, 7, 30} {
					m.Item(fmt.Sprintf("最近 %d 天", n)).OnClick(func() { a.perform("daily", fmt.Sprint(n)) })
				}
				m.Separator()
				m.Item("导入日报…").OnClick(func() {
					a.pickFile("导入日报", false, []string{"json"}, func(path string) { a.perform("import-daily", path) })
				})
			}).Style(smallButton).Disabled(a.noAction)
			ui.Button("复制记录").Style(smallButton).Disabled(func() bool { return filtered.Get() == "" }).OnClick(func() {
				ui.Current().WriteClipboard(filtered.Peek())
				a.status.Set(message{text: "已复制当前显示的记录"})
			})
		})
		scroll := ui.NewScrollState()
		ui.ScrollView().FollowEnd().TrackScroll(scroll).Style(flex, s.Padding(18, 22), s.Gap(8)).Children(func() {
			ui.Text(func() string {
				if v := filtered.Get(); v != "" {
					return v
				}
				if strings.TrimSpace(query.Get()) != "" {
					return "没有匹配的记录"
				}
				return "暂无运行记录"
			}).Selectable().Style(s.FontSize(13), s.NoShrink(true))
		})
		ui.Row().Style(panelFoot).Children(func() {
			ui.Text(func() string {
				if a.busy() {
					if v := a.live.Get().Title; v != "" {
						return v
					}
					return "正在运行"
				}
				return fmt.Sprintf("共 %d 行", len(a.live.Get().Lines))
			}).Style(muted, s.TextColor(ink), s.SingleLine(true), flex)
			ui.Button("清空记录").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.ask("清空运行记录？", "将删除已保存的客户端运行历史，操作无法撤销。", "确认清空", func() { a.historyQuery.Set(""); a.perform("clear-history", "") })
			})
			ui.Button("回到最新").Style(smallButton).OnClick(func() { scroll.ScrollTo(0, scroll.MaxY()) })
		})
	})
}
