package ui

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
)

func (a *desktop) header(doc *document, compact bool, dirty *ui.Memo[bool]) {
	bar := ui.Current().TitleBar()
	initialized := false
	ui.Watch(dirty.Get, func(edited, _ bool) {
		if initialized && edited != a.status.Peek().draft && !a.busy() {
			a.status.Set(message{})
		}
		initialized = true
	})
	actionStyle := control
	if compact && a.actions.RunOnce != nil {
		actionStyle = s.Of(control, s.FontSize(12), s.Padding(0, 6))
	}
	actions := func() {
		ui.Show(dirty, func() {
			if !compact {
				ui.Text("未保存").Style(muted)
			}
			ui.Button("放弃").Style(actionStyle).Disabled(a.editorLocked).OnClick(func() { a.confirmDiscard.Set(true) })
		})
		ui.Button("保存").Style(actionStyle).Tooltip("保存所有配置").Disabled(func() bool {
			q := doc.queue()
			return a.editorLocked() || (a.actions.Save == nil && a.actions.Configure == nil) || q == nil ||
				!dirty.Get() && q.selected.Get() == doc.base.TaskID
		}).OnClick(func() { a.save() })
		if compact {
			ui.Spacer()
		}
		ui.Show(a.busy, func() {
			ui.Button(func() string {
				if a.stopping.Get() {
					return "正在停止…"
				}
				job := a.job.Get()
				if job != nil && job.action == "verify" {
					return "取消验证"
				}
				return "停止"
			}).Style(actionStyle, s.TextColor(s.Palette.Danger)).Disabled(a.stopping).OnClick(a.stop)
		})
		ui.Show(func() bool { return !a.queueBlocked() }, func() {
			ui.Show(func() bool { return a.battleContext(doc) }, func() {
				disabled := func() bool { return a.noAction() || !doc.base.CoreReady || !bookReady(doc) }
				ui.Button("验证作业").Style(actionStyle).Disabled(disabled).OnClick(func() { a.activeRun(true) })
				ui.PrimaryButton("开始战斗").Style(actionStyle).Disabled(disabled).OnClick(func() { a.activeRun(false) })
			}, func() {
				if a.actions.RunOnce != nil {
					ui.Button("临时运行").Style(actionStyle).Tooltip("仅本次调整任务、停止时间和结束动作").Disabled(func() bool {
						return !doc.base.CoreReady || doc.queue() == nil
					}).OnClick(a.openTemporary)
				}
				ui.Button("验证队列").Style(actionStyle).Tooltip("仅离线检查参数 · ⇧⌘K").Disabled(func() bool {
					return !doc.base.CoreReady || a.actions.Verify == nil || !queueEnabled(doc.queue())
				}).OnClick(func() { a.verify("") })
				if a.actions.Perform != nil {
					if doc.base.CoreReady {
						ui.PrimaryButton("运行队列").Style(actionStyle).Tooltip("保存更改并运行 · ⇧⌘R").Disabled(func() bool {
							return !queueEnabled(doc.queue())
						}).OnClick(func() { a.runQueue("run", "") })
					} else {
						ui.Show(func() bool { return a.page.Get() != updatesPage }, func() {
							ui.PrimaryButton("安装核心").Style(actionStyle).OnClick(func() { a.page.Set(updatesPage) })
						})
					}
				}
			})
		})
	}
	ui.Row().DragWindow().Style(s.NoShrink(true), s.Gap(10), s.Dynamic(func() s.Attr {
		b := bar.Get()
		if compact {
			return s.Of(s.Height(max(b.Height, 52)), s.Padding(0, b.Right+10, 0, b.Left+10))
		}
		return s.Of(s.Height(70), s.Padding(0, b.Right+20, 0, b.Left+20))
	})).Children(func() {
		if compact && doc.settings != nil {
			a.pageMenu()
		} else {
			ui.Row().Style(s.Width(32), s.Height(32), s.Justify(s.Center), s.Radius(10),
				s.Background(s.Hex("#087c70")), s.TextColor(s.Hex("#ffffff"))).Children(func() {
				ui.Icon(robot).Style(s.Width(23), s.Height(23))
			})
			ui.Text(appName).Style(s.FontSize(20), s.FontWeight(s.Bold))
		}
		if len(doc.queues) > 0 {
			picker := ui.Button("").Label("切换配置").Style(control, s.MaxWidth(170), s.MinWidth(80)).Disabled(a.queueBlocked)
			if compact {
				picker.Style(flex, s.Padding(0, 8))
			}
			picker.Children(func() {
				ui.Text(func() string { return doc.queue().profile.Name }).Style(s.MinWidth(0), s.SingleLine(true))
				ui.Icon(chevron).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted))
			}).Menu(func(m *ui.Menu) {
				for i, q := range doc.queues {
					m.Item(q.profile.Name).Radio(doc.current.Peek() == i).OnClick(func() {
						doc.current.Set(i)
						a.status.Set(message{})
					})
				}
				if a.actions.Configure != nil {
					m.Separator()
					m.Item("新建配置…").OnClick(func() { a.editProfile("new") })
					m.Item("管理配置…").OnClick(func() { a.page.Set(preferencesPage) })
				}
			})
		}
		if !compact || len(doc.queues) == 0 {
			ui.Spacer()
		}
		if !compact && doc.settings != nil {
			a.activity(false)
		}
		ui.DynamicOn(doc.dark.Get, func(dark bool) {
			symbol, label := moon, "切换到深色模式"
			if dark {
				symbol, label = sun, "切换到浅色模式"
			}
			iconButton(label, symbol, func() { doc.dark.Set(!dark) }).Disabled(a.queueBlocked)
		})
		if !compact {
			actions()
		}
	})
	if compact {
		ui.Row().Style(s.Height(44), s.NoShrink(true), s.Padding(0, 10, 10, 10), s.Gap(6)).Children(actions)
	}
}

func (a *desktop) list(doc *document, q *queue, editing *ui.Signal[bool]) {
	box := ui.Column().Style(panel)
	if editing != nil {
		box.Style(flex)
	} else {
		box.Style(s.Width(s.Percent(35)), s.MinWidth(310), s.MaxWidth(450))
	}
	runningID := ui.NewMemo(func() string {
		r := a.live.Get().Execution
		if r != nil && r.State == model.Running && r.ProfileID == q.profile.ID && r.CopilotProfile == "" {
			for _, n := range r.Nodes {
				if n.State == model.Running {
					return n.Task.ID
				}
			}
		}
		return ""
	})
	box.Children(func() {
		ui.Row().Style(panelHead).Children(func() {
			ui.Text("执行顺序").Style(title).Tooltip("拖动任务行调整顺序，右键查看更多操作")
			ui.Spacer()
			ui.MenuButton("添加任务", func(m *ui.Menu) {
				m.Item("搜索任务…").OnClick(func() { a.taskPicker.Set(true) })
				m.Separator()
				for _, k := range doc.base.Kinds {
					m.Item(k.Name).Tooltip(k.Description).OnClick(func() {
						before := q.selected.Peek()
						a.create(q, k)
						if editing != nil && q.selected.Peek() != before {
							editing.Set(true)
						}
					})
				}
			}).Style(smallButton, s.TextColor(ink), s.Background(soft), s.BorderWidth(0)).
				Disabled(func() bool { return a.editorLocked() || a.actions.NewID == nil || len(doc.base.Kinds) == 0 })
		})
		ui.Column().Style(flex, s.Padding(9, 10)).Children(func() {
			list := ui.List(q.tasks, func(d *taskDraft) string { return d.task.ID }, func(d *taskDraft, row ui.ListRow) {
				if editing != nil {
					row.Element().OnClick(func() {
						q.selected.Set(d.task.ID)
						editing.Set(true)
					})
				}
				// MyGo otherwise clamps a release outside the window to the nearest row.
				row.Element().OnDragMissed(func(ui.Point) {}).Label(func() string { return fmt.Sprintf("第 %d 项 · %s", row.Index()+1, d.title()) }).
					ContextMenu(func(m *ui.Menu) {
						if !q.temporary && a.actions.Perform != nil {
							m.Item("只运行此项").Disabled(a.queueBlocked() || !doc.base.CoreReady).OnClick(func() { a.runQueue("run-one", d.task.ID) })
							m.Item("从此项运行").Disabled(a.queueBlocked() || !doc.base.CoreReady).OnClick(func() { a.runQueue("run-from", d.task.ID) })
						}
						if !q.temporary {
							m.Item("只验证此项").Disabled(a.queueBlocked() || !doc.base.CoreReady || a.actions.Verify == nil).
								OnClick(func() { a.verify(d.task.ID) })
						}
						if a.actions.NewID != nil {
							i := slices.Index(q.tasks.Peek(), d)
							locked := a.editorLocked()
							if !q.temporary {
								m.Separator()
							}
							m.Item("复制任务").Disabled(locked).OnClick(func() { a.duplicate(q, d) })
							m.Item("移到最前").Disabled(locked || i <= 0).OnClick(func() { a.moveToEdge(q, d, false) })
							m.Item("移到最后").Disabled(locked || i == len(q.tasks.Peek())-1).OnClick(func() { a.moveToEdge(q, d, true) })
							m.Item("移除任务…").Disabled(locked).OnClick(func() { a.remove.Set(d) })
						}
					})
				ui.Row().Style(s.Height(s.Fill), s.Gap(10), s.Padding(0, 11), s.Radius(10),
					s.Hover(s.Background(tint)), s.When(row.Selected, s.Background(soft), s.Hover(s.Background(soft)))).Children(func() {
					ui.Text(func() string { return fmt.Sprintf("%02d", row.Index()+1) }).Style(
						muted, s.Width(21), s.FontWeight(s.Medium), s.When(row.Selected, s.TextColor(ink)))
					ui.Column().Style(flex, s.Gap(4)).Children(func() {
						ui.Row().Style(s.Gap(5)).Children(func() {
							ui.Text(d.title).Style(flex, s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true),
								s.When(row.Selected, s.TextColor(ink))).Tooltip(d.title)
							ui.Show(func() bool { return runningID.Get() == d.task.ID }, func() {
								ui.Text("执行中").Style(muted, s.TextColor(ink), s.FontWeight(s.Semibold), s.NoShrink(true))
							})
						})
						summary := ui.NewMemo(func() string {
							if row.Selected() {
								d.prepareFields()
							}
							return d.summary()
						})
						ui.Text(summary.Get).Style(muted, s.SingleLine(true)).Tooltip(summary.Get)
					})
					ui.Switch(d.enabled, "").Label(func() string { return fmt.Sprintf("启用第 %d 项", row.Index()+1) }).Disabled(a.editorLocked)
				})
			}).Select(q.selected).SelectionColor(s.Transparent).RowHeight(60).Label("任务队列").
				RowLabel(func(d *taskDraft) string { return d.title() }).
				Reorder(func(rows []int, to int) {
					if !a.editorLocked() {
						q.tasks.Set(ui.MoveItems(q.tasks.Peek(), rows, to))
					}
				}).Style(flex, s.Gap(5))
			if editing != nil {
				list.OnActivate(func(*taskDraft) { editing.Set(true) })
			}
			list.Children(func() {
				ui.Column().Style(s.Padding(52, 12), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Icon(stack).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.TextMuted))
					ui.Text("队列为空").Style(caption)
					ui.Text("添加任务后可拖动调整顺序").Style(muted)
				})
			})
			ui.Watch(func() int { return slices.Index(q.tasks.Get(), q.current()) }, func(index, _ int) {
				if index >= 0 {
					list.ScrollTo(index, 0)
				}
			})
		})
		ui.Row().Style(panelFoot).Children(func() {
			ui.Text(func() string {
				n := 0
				for _, d := range q.tasks.Get() {
					if d.enabled.Get() {
						n++
					}
				}
				return fmt.Sprintf("已启用 %d / %d", n, len(q.tasks.Get()))
			}).Style(muted, s.TextColor(ink), s.FontWeight(s.Medium))
			ui.Spacer()
			if q.temporary {
				ui.Text("仅本次生效").Style(muted)
			} else if doc.settings != nil && a.actions.Configure != nil {
				a.afterQueueButton(doc.settings.profiles[q.profile.ID].form)
			} else if editing != nil {
				ui.Text("点击编辑 · 拖动排序").Style(muted)
			} else {
				ui.Text("拖动排序 · 右键更多操作").Style(muted)
			}
		})
	})
}

func (a *desktop) footer(doc *document, compact bool) {
	foot := ui.Row().Style(s.Height(40), s.NoShrink(true), s.Gap(9), s.Padding(0, 18))
	if compact {
		foot.Style(s.Height(42), s.Padding(0, 12), s.Gap(6))
	}
	normal := func() {
		color, label := ink, doc.base.CoreLabel
		if !doc.base.CoreReady {
			color, label = s.Palette.Warning, "核心不可用，仍可编辑和保存"
		} else if label == "" {
			label = "MaaCore 就绪"
		}
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(color))
		core := ui.Text(label).Tooltip(doc.base.CoreError).Style(muted, s.SingleLine(true), s.MaxWidth(300))
		if compact {
			core.Style(s.MinWidth(0), s.MaxWidth(s.Percent(40)))
		}
		ui.Spacer()
		ui.Show(func() bool { return a.status.Get().text != "" }, func() {
			ui.Text(func() string { return a.status.Get().text }).Role(ui.RoleStatus).Style(muted, s.SingleLine(true),
				s.MinWidth(0), s.MaxWidth(s.Percent(50)), s.TextColor(ink), s.When(func() bool { return a.status.Get().failed }, s.TextColor(s.Palette.Danger)))
			ui.Button("详情").Style(smallButton).OnClick(func() { a.detail.Set(true) })
		}, func() {
			ui.Text(func() string {
				state := a.live.Get()
				if state.Busy && state.Title != "" {
					return state.Title
				}
				if compact && state.Next != "" {
					return state.Next
				}
				if !doc.base.CoreReady {
					return "请在更新中心安装核心与游戏资源"
				}
				if doc.settings != nil && doc.queue() != nil {
					form := doc.settings.profiles[doc.queue().profile.ID]
					return gameClientName(form.text["client"].Get()) + " · " + form.text["address"].Get()
				}
				return "就绪"
			}).Style(muted, s.SingleLine(true), s.MaxWidth(s.Percent(54)))
		})
	}
	foot.Children(func() {
		if compact && doc.settings != nil {
			ui.Show(func() bool { return a.trackingRun() && !a.status.Get().failed }, func() { a.activity(true) }, normal)
		} else {
			normal()
		}

	})
}

func (a *desktop) messageDialogs() {
	ui.DialogFor(a.remove, func(d *taskDraft, panel ui.Element) {
		panel.Label("移除任务").Style(dialogWidth(350), s.Gap(16))
		ui.Text("从队列中移除此任务？").Style(title)
		ui.Text(d.title).Style(s.SingleLine(true))
		ui.Row().Style(s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button("取消").OnClick(func() { a.remove.Set(nil) })
			ui.Button("移除").Style(s.TextColor(s.Palette.Danger)).OnClick(func() {
				a.delete(d)
				a.remove.Set(nil)
			})
		})
	})
	ui.Dialog(a.detail, func(panel ui.Element) {
		panel.Label("操作详情").Style(dialogWidth(490), s.Gap(16))
		ui.Text("操作详情").Style(title)
		ui.ScrollView().Style(s.MaxHeight(280)).Children(func() {
			ui.Text(func() string { return a.status.Get().text }).Selectable()
		})
		ui.Button("关闭").OnClick(func() { a.detail.Set(false) })
	})
}
