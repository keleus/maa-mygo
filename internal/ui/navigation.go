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
	dirty := ui.NewMemo(func() bool { return a.doc.Get().changed() })
	a.observeStatus(c, dirty)
	ui.OnCleanup(func() {
		if job := a.job.Peek(); job != nil {
			job.cancel()
			a.job.Set(nil)
			a.stopping.Set(false)
		}
		a.post = nil
		a.runView = nil
		if a.actions.Editing != nil {
			a.actions.Editing(false)
		}
		a.closeAfterStop = false
	})
	a.shortcutActions()
	// Saving replaces the document. Keep the compact editor open across saves
	// and resizes, and start at the list when switching profiles.
	editing := ui.NewSignal(false)
	ui.Watch(func() int { return a.doc.Get().current.Get() }, func(next, prev int) {
		if next != prev {
			editing.Set(false)
		}
	})
	// A child editor opened in the wide inspector must still return to that
	// inspector if the window was narrowed while the editor was open.
	ui.Watch(func() bool {
		return a.temporary.Get() == nil && a.page.Get() == queuePage && (a.shiftPicker.Get() != nil || a.shiftEdit.Get() != nil ||
			a.targetEdit.Get() != nil || a.stageValue.Get() != nil)
	}, func(open, _ bool) {
		if open {
			editing.Set(true)
		}
	})
	ui.DynamicOn(a.doc.Get, func(doc *document) {
		ui.Watch(doc.dark.Get, func(dark, _ bool) { c.SetTheme(theme(dark)) })
		size := c.Size()
		// Keep controls mounted through resizes within each layout.
		ui.DynamicOn(func() bool { return size.Get().Width < compactWidth }, func(compact bool) {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
				a.header(doc, compact, dirty)
				ui.Row().Style(flex, s.Align(s.Stretch)).Children(func() {
					if doc.settings != nil && !compact {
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
						ui.Watch(func() bool {
							d := q.current()
							return d != nil && d.reveal.Get() != nil
						}, func(reveal, _ bool) {
							if reveal {
								editing.Set(true)
								a.page.Set(queuePage)
							}
						})
						ui.DynamicOn(a.page.Get, func(where page) {
							a.pageContent(doc, q, where, compact, editing)
						})
					})
				})
				a.footer(doc, compact)
			})
		})
	})
	ui.DialogFor(a.temporary, a.temporaryDialog)
	ui.Dialog(a.taskPicker, func(panel ui.Element) { a.taskLibrary(panel, editing) })
	a.dialogs()
	a.messageDialogs()
}

const compactWidth = 900

func (a *desktop) pageContent(doc *document, q *queue, where page, compact bool, editing *ui.Signal[bool]) {
	var body ui.Element
	if compact && doc.settings != nil && where != queuePage && where != executionPage && where != historyPage {
		// Both settings panels scroll as a single page on small screens.
		body = ui.ScrollView().Style(flex, s.Gap(12), s.Padding(0, 10))
	} else {
		padding := float32(16)
		if compact {
			padding = 10
		}
		body = ui.Row().Style(flex, s.Basis(0), s.Align(s.Stretch), s.Gap(12), s.Padding(0, padding))
		if !compact && doc.settings != nil {
			body.Style(s.Padding(0, padding, 0, 0))
		}
	}
	body.Children(func() {
		if doc.settings != nil {
			switch where {
			case battlePage:
				a.battle(doc, q, compact)
				return
			case resultsPage:
				a.results(doc, q)
				return
			case timersPage:
				a.timers(doc, q)
				return
			case executionPage:
				a.executionPage(q, compact, editing)
				return
			case historyPage:
				a.history(compact)
				return
			case devicePage:
				a.device(doc, q)
				return
			case avdPage:
				a.avdOverview(doc, q)
				return
			case preferencesPage:
				a.preferences(doc, q)
				return
			case updatesPage:
				a.updates(doc)
				return
			}
		}
		a.queuePanels(doc, q, compact, editing)
	})
}

func (a *desktop) queuePanels(doc *document, q *queue, compact bool, editing *ui.Signal[bool]) {
	// The desktop inspector is always visible and needs no back button.
	if !compact {
		editing = nil
	}
	inspect := func() {
		ui.Column().Style(flex, panel).Children(func() {
			ui.DynamicOn(q.current, func(d *taskDraft) {
				if d == nil {
					a.empty(doc, q)
				} else {
					a.inspector(doc, q, d, editing)
				}
			})
		})
	}
	if compact {
		ui.Show(func() bool { return editing.Get() && q.current() != nil }, inspect, func() { a.list(doc, q, editing) })
	} else {
		a.list(doc, q, nil)
		inspect()
	}
}

func (a *desktop) pageMenu() {
	ui.DynamicOn(a.page.Get, func(where page) {
		for _, item := range pages {
			if item.id != where {
				continue
			}
			ui.MenuButton(item.label, func(m *ui.Menu) {
				for _, p := range pages {
					m.Item(p.label).Radio(p.id == where).OnClick(func() { a.page.Set(p.id) })
				}
			}).Label("切换页面").Style(control, s.Padding(0, 9), s.Background(soft), s.TextColor(ink), s.BorderWidth(0), s.NoShrink(true))
			return
		}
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

func (a *desktop) history(compact bool) {
	ui.Column().Style(flex, panel).Children(func() {
		query := a.historyQuery
		const recent = 500
		expanded := ui.NewSignal(false)
		filtered := ui.NewMemo(func() string {
			q := strings.ToLower(strings.TrimSpace(query.Get()))
			all := a.live.Get().Lines
			if q == "" {
				if !expanded.Get() {
					all = all[max(0, len(all)-recent):]
				}
				return strings.Join(all, "\n")
			}
			var lines []string
			for _, line := range all {
				if strings.Contains(strings.ToLower(line), q) {
					lines = append(lines, line)
				}
			}
			return strings.Join(lines, "\n")
		})
		ui.Row().Style(panelHead).Children(func() {
			if !compact {
				ui.Text("运行记录").Style(title)
			}
			ui.SearchField(query).Label("搜索记录").Placeholder("搜索记录").Style(searchInput, s.Height(31), s.MaxWidth(320), flex)
			if !compact {
				ui.Spacer()
			}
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
			ui.Show(func() bool {
				return !expanded.Get() && len(a.live.Get().Lines) > recent && strings.TrimSpace(query.Get()) == ""
			}, func() {
				ui.Button("展开近 3 天全部记录").Style(smallButton).OnClick(func() { expanded.Set(true) })
			})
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
				n := len(a.live.Get().Lines)
				if n > recent && !expanded.Get() && strings.TrimSpace(query.Get()) == "" {
					return fmt.Sprintf("近 3 天共 %d 行 · 显示最近 %d 行", n, recent)
				}
				return fmt.Sprintf("近 3 天共 %d 行", n)
			}).Style(muted, s.TextColor(ink), s.SingleLine(true), flex)
			ui.Button("清空记录").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.ask("清空运行记录？", "将删除已保存的客户端运行历史，操作无法撤销。", "确认清空", func() { a.historyQuery.Set(""); a.perform("clear-history", "") })
			})
			ui.Button("回到最新").Style(smallButton).OnClick(func() { scroll.ScrollTo(0, scroll.MaxY()) })
		})
	})
}
