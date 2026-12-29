package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func options(p *model.Profile) map[string]any {
	if p.Copilot.Options == nil {
		p.Copilot.Options = map[string]any{}
	}
	return p.Copilot.Options
}

func bindBook(f *form[model.Profile], b model.Book) {
	f.boolean("skip_additional", b.SkipAdditional, func(p *model.Profile, v bool) { p.Copilot.SkipAdditional = v })
	for _, key := range []string{"formation", "assist_operbox", "use_imported_roster", "add_trust", "ignore_requirements", "use_sanity_potion"} {
		current, ok := b.Options[key].(bool)
		if !ok && key == "formation" {
			current = b.Multi
		}
		f.boolean(key, current, func(p *model.Profile, v bool) { options(p)[key] = v })
	}
	for _, opt := range []struct {
		key, name string
		fallback  int
	}{{"loop_times", "循环次数", 1}, {"formation_index", "编队编号", 0}, {"support_unit_usage", "助战方式", 0}} {
		value := b.Options[opt.key]
		if value == nil {
			value = opt.fallback
		}
		f.number(opt.key, opt.name, value, func(p *model.Profile, v uint32) { options(p)[opt.key] = v })
	}
	support, _ := b.Options["support_unit_name"].(string)
	f.string("support_unit_name", support, func(p *model.Profile, v string) { options(p)["support_unit_name"] = v })
	field := catalog.Field{Key: "user_additional", Title: "额外干员", Type: "array"}
	f.text[field.Key] = bind(f, catalog.Display(field, b.Options[field.Key]), func(p *model.Profile, text string) error {
		value, err := catalog.Parse(field, text)
		if err != nil {
			return fmt.Errorf("额外干员 · %w", err)
		}
		if value == nil {
			delete(options(p), field.Key)
		} else {
			options(p)[field.Key] = value
		}
		return nil
	})
	for i, row := range b.Items {
		// A book has no per-entry UUID. Match the original position and
		// source before applying a field to a potentially newer book.
		editRow := func(p *model.Profile, edit func(*model.Entry)) error {
			if i >= len(p.Copilot.Items) || p.Copilot.Items[i].Filename != row.Filename {
				return errors.New("作业列表已更新，请重新选择")
			}
			edit(&p.Copilot.Items[i])
			return nil
		}
		f.flag[entryKey("checked", i)] = bind(f, row.Checked, func(p *model.Profile, v bool) error {
			return editRow(p, func(e *model.Entry) { e.Checked = v })
		})
		f.flag[entryKey("raid", i)] = bind(f, row.IsRaid, func(p *model.Profile, v bool) error {
			return editRow(p, func(e *model.Entry) { e.IsRaid = v })
		})
		f.text[entryKey("nav", i)] = bind(f, row.NavNameOverride, func(p *model.Profile, v string) error {
			return editRow(p, func(e *model.Entry) { e.NavNameOverride = strings.TrimSpace(v) })
		})
	}
}

func entryKey(field string, i int) string { return fmt.Sprintf("book.%d.%s", i, field) }

func bookReady(doc *document) bool {
	if doc.settings == nil || doc.queue() == nil {
		return false
	}
	p := doc.base.Settings.Profiles[doc.current.Get()]
	if !p.Copilot.Multi {
		return p.Copilot.Single != nil
	}
	f := doc.settings.profiles[p.ID]
	for i := range p.Copilot.Items {
		if f.flag[entryKey("checked", i)].Get() {
			return true
		}
	}
	return false
}

// Keep toolbar actions and keyboard shortcuts on the same target after a run.
func (a *desktop) battleContext(doc *document) bool {
	if doc.settings == nil {
		return false
	}
	switch a.page.Get() {
	case battlePage:
		return true
	case executionPage:
		run := a.live.Get().Execution
		return run != nil && run.CopilotProfile != "" && doc.queue() != nil && run.CopilotProfile == doc.queue().profile.ID
	}
	return false
}

func (a *desktop) activeRun(verify bool) {
	doc := a.doc.Peek()
	if a.battleContext(doc) {
		if !doc.base.CoreReady || !bookReady(doc) {
			return
		}
		if verify {
			a.perform("copilot-verify", "")
		} else {
			a.perform("copilot-run", "")
		}
		return
	}
	if verify {
		a.verify("")
	} else {
		a.runQueue("run", "")
	}
}

func (a *desktop) changeBook(profileID, success string, edit func(*model.Book) error) {
	a.configure(success, func(s *model.Settings) error {
		p, err := profileByID(s, profileID)
		if err != nil {
			return err
		}
		return edit(&p.Copilot)
	})
}

func (a *desktop) battle(doc *document, q *queue, compact bool) {
	p := doc.base.Settings.Profiles[doc.current.Peek()]
	b, f := p.Copilot, doc.settings.profiles[q.profile.ID]
	left := ui.Column().Style(s.Gap(12))
	if compact {
		left.Style(s.NoShrink(true))
	} else if b.Multi {
		left.Style(s.Width(s.Percent(65)), s.NoShrink(true))
	} else {
		left.Style(s.Width(s.Percent(50)), s.NoShrink(true))
	}
	left.Children(func() {
		a.bookSource(doc, p, compact)
		settings := func() {
			battlePanel("作战设置", compact, nil, func() {
				if !b.Multi && b.Single != nil {
					a.bookEntry(p.ID, f, *b.Single, -1, 1)
				}
				a.battleOptions(b, f)
			})
		}
		if !b.Multi {
			settings()
			return
		}
		items := func() {
			battlePanel("作业列表", compact, func() {
				ui.Text(func() string {
					n := 0
					for i := range b.Items {
						if f.flag[entryKey("checked", i)].Get() {
							n++
						}
					}
					return fmt.Sprintf("已选 %d / %d", n, len(b.Items))
				}).Style(muted, s.TextColor(ink))
			}, func() {
				if len(b.Items) == 0 {
					ui.Text("添加普通作业或导入作业集，再勾选要运行的作业。").Style(muted)
				}
				for i, entry := range b.Items {
					a.bookEntry(p.ID, f, entry, i, len(b.Items))
				}
			})
		}
		if compact {
			items()
			settings()
		} else {
			ui.Row().Style(flex, s.Align(s.Stretch), s.Gap(12)).Children(func() {
				settings()
				items()
			})
		}
	})
	a.battleLog(p.ID, compact)
}

func battlePanel(label string, compact bool, controls, body func()) {
	box := ui.Column().Style(panel)
	if compact {
		box.Style(s.NoShrink(true))
	} else {
		box.Style(flex, s.Basis(0))
	}
	box.Children(func() {
		ui.Row().Style(panelHead, s.Height(44), s.Padding(0, 14)).Children(func() {
			ui.Text(label).Style(title)
			if controls != nil {
				ui.Spacer()
				controls()
			}
		})
		var content ui.Element
		if compact {
			content = ui.Column()
		} else {
			content = ui.ScrollView().Style(flex)
		}
		content.Style(s.Gap(10), s.Padding(12)).Children(body)
	})
}

func (a *desktop) bookSource(doc *document, p model.Profile, compact bool) {
	b := p.Copilot
	ui.Column().Style(panel, s.NoShrink(true), s.Gap(10), s.Padding(12, 14)).Children(func() {
		files := func() {
			if a.actions.Builtins != nil {
				ui.Button("内置作业").Style(smallButton).Disabled(a.noAction).OnClick(func() { a.builtins.Set(true) })
			}
			ui.Button("选择文件…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.pickFile("选择作业", false, []string{"json"}, func(path string) { a.perform("copilot-add", path) })
			})
		}
		ui.Row().Style(s.NoShrink(true), s.Gap(6)).Children(func() {
			for _, multi := range []bool{false, true} {
				label := "单个作业"
				if multi {
					label = "多个作业"
				}
				ui.Button(label).Style(smallButton, s.Checked(s.Background(soft), s.BorderColor(ink), s.TextColor(ink))).
					Checked(b.Multi == multi).Disabled(a.cannotConfigure).OnClick(func() {
					if b.Multi != multi {
						a.changeBook(p.ID, "已切换作业模式", func(book *model.Book) error { book.Multi = multi; return nil })
					}
				})
			}

			ui.Spacer()
			if !compact {
				files()
			}
			ui.Button("加入队列").Style(smallButton).Disabled(func() bool { return a.noAction() || !bookReady(doc) }).OnClick(func() { a.perform("copilot-queue", "") })
		})
		if compact {
			ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(files)
		}
		add := func() {
			if v := strings.TrimSpace(a.jobSource.Peek()); v != "" {
				a.perform("copilot-add", v)
			}
		}
		ui.Row().Style(s.NoShrink(true), s.Gap(9)).Children(func() {
			a.textField(a.jobSource).Placeholder("作业码、作业集码或分享链接").OnSubmit(add).Label("作业来源").Style(input, flex)
			label := "载入作业"
			if b.Multi {
				label = "添加到列表"
			}
			ui.PrimaryButton(label).Style(smallButton).Disabled(func() bool { return a.noAction() || strings.TrimSpace(a.jobSource.Get()) == "" }).OnClick(add)
		})
		requiresFetch := func(e model.Entry) bool { return e.WindowsID != nil && !strings.HasPrefix(e.Filename, "local://") }
		if b.Single != nil && requiresFetch(*b.Single) || slices.ContainsFunc(b.Items, requiresFetch) {
			a.action("补齐作业", "copilot-fetch")
		}
	})
}

func (a *desktop) battleLog(profileID string, compact bool) {
	ui.DynamicOn(func() string {
		if run := a.live.Get().Execution; run != nil && run.CopilotProfile == profileID {
			return run.ID
		}
		return ""
	}, func(id string) {
		if id == "" {
			battlePanel("运行日志", compact, nil, func() {
				ui.Text("等待开始战斗").Style(caption, s.TextColor(ink))
				ui.Text("运行后可在这里查看编队、作战步骤和执行结果。").Style(muted)
				ui.Button("查看运行记录").Style(smallButton).OnClick(func() { a.page.Set(historyPage) })
			})
			return
		}
		initial := a.live.Peek().Execution
		run := func() *workbench.Execution {
			if current := a.live.Get().Execution; current != nil && current.ID == id {
				return current
			}
			return initial
		}
		box := ui.Column().Style(s.Gap(8))
		if compact {
			box.Style(s.Height(310), s.NoShrink(true))
		} else {
			box.Style(flex, s.Basis(0))
		}
		box.Children(func() {
			ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
				stateText(func() model.TaskState { return run().State })
				ui.Text(initial.Started.Format("01-02 15:04")).Style(muted)
				ui.Spacer()
				ui.Button("查看流程").Style(smallButton).OnClick(func() { a.page.Set(executionPage) })
			})
			view := executionView{log: ui.NewScrollState(), copied: ui.NewSignal(-1)}
			view.logs(run, true)
		})
	})
}

func (a *desktop) battleOptions(b model.Book, f *profileForm) {
	ui.DynamicOn(func() string {
		if b.Multi {
			for i, entry := range b.Items {
				if f.flag[entryKey("checked", i)].Get() {
					return entry.Kind
				}
			}
		} else if b.Single != nil {
			return b.Single.Kind
		}
		return "Normal"
	}, func(kind string) {
		if kind == "Sss" || !b.Multi && kind == "Normal" {
			a.numberOption(f.text["loop_times"], "循环次数", "1 至 9999 次")
		}
		if kind != "Normal" {
			ui.Text("悖论模拟与保全派驻使用作业自带的编队。").Style(muted)
			return
		}
		if b.Multi {
			a.flag(f.flag["use_sanity_potion"], "使用理智药")
		}
		a.flag(f.flag["formation"], "自动编队")
		ui.Show(f.flag["formation"], func() {
			a.choices(f.text["formation_index"], "编队编号", choice{"0", "当前"}, choice{"1", "1"}, choice{"2", "2"}, choice{"3", "3"}, choice{"4", "4"})
			a.flag(f.flag["assist_operbox"], "用干员名册预检编队")
			ui.Show(f.flag["assist_operbox"], func() { a.flag(f.flag["use_imported_roster"], "使用导入的干员名册") })
			a.choices(f.text["support_unit_usage"], "助战方式", choice{"0", "不用"}, choice{"1", "补缺"}, choice{"2", "指定"}, choice{"3", "随机"})
			ui.Show(func() bool { return f.text["support_unit_usage"].Get() == "2" }, func() { a.textOption(f.text["support_unit_name"], "指定助战", "") })
			a.flag(f.flag["add_trust"], "补充信赖干员")
			a.flag(f.flag["ignore_requirements"], "忽略属性要求")
			a.flag(f.flag["skip_additional"], "跳过额外干员")
			ui.Show(func() bool { return !f.flag["skip_additional"].Get() }, func() {
				ui.Text("额外干员 · JSON 数组").Style(caption)
				a.textArea(f.text["user_additional"]).Label("额外干员").Style(s.Height(86), s.NoShrink(true), s.Background(tint))
				ui.Text(`例如 [{"name":"芬","skill":1}]`).Style(muted)
			})
		})
	})
}

func (a *desktop) bookEntry(profileID string, f *profileForm, entry model.Entry, i, total int) {
	label := entry.Title
	if label == "" {
		label = entry.Stage
	}
	if label == "" {
		label = "未命名作业"
	}
	kind := map[string]string{"Normal": "普通作业", "Paradox": "悖论模拟", "Sss": "保全派驻"}[entry.Kind]
	ui.Column().Style(s.NoShrink(true), s.Radius(10), s.Background(tint), s.Padding(9), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Gap(3)).Children(func() {
			if i >= 0 {
				ui.Checkbox(f.flag[entryKey("checked", i)], "").Label(fmt.Sprintf("勾选第 %d 份作业", i+1)).Disabled(a.busy)
			}
			ui.Text(label).Style(caption, flex, s.SingleLine(true)).Tooltip(label)
			if i >= 0 {
				for _, move := range []struct {
					name  string
					image *ui.SVG
					delta int
				}{{"上移", up, -1}, {"下移", down, 1}} {
					to := i + move.delta
					iconButton(fmt.Sprintf("%s第 %d 份作业", move.name, i+1), move.image, func() {
						a.changeBook(profileID, "作业顺序已保存", func(book *model.Book) error {
							if i >= len(book.Items) || to < 0 || to >= len(book.Items) || book.Items[i].Filename != entry.Filename {
								return errors.New("作业列表已更新")
							}
							book.Items[i], book.Items[to] = book.Items[to], book.Items[i]
							return nil
						})
					}).Disabled(func() bool { return a.cannotConfigure() || to < 0 || to >= total })
				}
			}
			iconButton("移除作业 "+label, trash, func() {
				a.ask("从作业本移除？", "仅移除「"+label+"」的引用，保留原始文件。", "确认移除", func() {
					a.changeBook(profileID, "已移除作业", func(book *model.Book) error {
						if i < 0 && book.Single != nil && book.Single.Filename == entry.Filename {
							book.Single = nil
							return nil
						}
						if i < 0 || i >= len(book.Items) || book.Items[i].Filename != entry.Filename {
							return errors.New("作业列表已更新")
						}
						book.Items = slices.Delete(book.Items, i, i+1)
						return nil
					})
				})
			}).Disabled(a.cannotConfigure)
		})
		ui.Text(kind+" · "+entry.Stage).Style(muted, s.SingleLine(true)).Tooltip(entry.Filename)
		if i >= 0 && entry.Kind == "Normal" {
			ui.Row().Style(s.Gap(10)).Children(func() {
				ui.Checkbox(f.flag[entryKey("raid", i)], "突袭").Label(fmt.Sprintf("第 %d 份作业突袭", i+1)).Disabled(a.busy)
				a.textField(f.text[entryKey("nav", i)]).Placeholder("导航关卡（自动）").Label(fmt.Sprintf("第 %d 份作业导航关卡", i+1)).Style(input, flex)
			})
		}
	})
}

func (a *desktop) builtinDialog(panel ui.Element) {
	panel.Label("内置作业").Style(dialogWidth(580), s.Height(490), s.Gap(14))
	query := ui.NewSignal("")
	ui.Text("内置作业").Style(title)
	ui.SearchField(query).Placeholder("搜索关卡或作业名称").Label("搜索内置作业").Style(s.Height(34), s.NoShrink(true))
	items := ui.NewMemoFunc(func() []workbench.Result { return a.actions.Builtins(strings.TrimSpace(query.Get())) }, slices.Equal)
	ui.List(items, func(item workbench.Result) string { return item.Path }, func(item workbench.Result, row ui.ListRow) {
		ui.Button("").Label("载入 "+item.Name).Disabled(a.noAction).Style(s.Background(tint), s.BorderWidth(0), s.Padding(0, 12), s.Height(s.Fill)).
			OnClick(func() { a.builtins.Set(false); a.perform("copilot-add", item.Path) }).Children(func() {
			ui.Column().Style(flex, s.Gap(4)).Children(func() {
				ui.Text(item.Name).Style(caption, s.SingleLine(true))
				ui.Text(item.Summary).Style(muted, s.SingleLine(true)).Tooltip(item.Summary)
			})
		})
	}).RowHeight(54).Style(flex, s.Gap(5)).Children(func() { ui.Text("没有匹配的内置作业，请检查资源或更换关键词。").Style(muted) })
	ui.Button("关闭").OnClick(func() { a.builtins.Set(false) })
}
