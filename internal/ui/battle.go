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

func (a *desktop) activeRun(verify bool) {
	doc := a.doc.Peek()
	if a.page.Peek() == battlePage && doc.settings != nil {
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

func (a *desktop) battle(doc *document, q *queue) {
	p := doc.base.Settings.Profiles[doc.current.Peek()]
	b, f := p.Copilot, doc.settings.profiles[q.profile.ID]
	settingsPanel("作业本", func() {
		if a.actions.Builtins != nil {
			ui.Button("内置作业").Style(smallButton).Disabled(a.noAction).OnClick(func() { a.builtins.Set(true) })
		}
		ui.Button("选择文件…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
			a.pickFile("选择作业", false, []string{"json"}, func(path string) { a.perform("copilot-add", path) })
		})
	}, func() {
		ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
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
			ui.Button("加入队列").Style(smallButton).Disabled(func() bool { return a.noAction() || !bookReady(doc) }).OnClick(func() { a.perform("copilot-queue", "") })
		})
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
		if b.Multi {
			if len(b.Items) == 0 {
				ui.Text("列表为空。可以添加多份普通作业，或导入一个作业集。").Style(muted)
			}
			for i, entry := range b.Items {
				a.bookEntry(p.ID, f, entry, i, len(b.Items))
			}
		} else if b.Single == nil {
			ui.Text("选择本地 JSON 文件、内置作业，或输入作业码。单个作业和作业列表分开保存。").Style(muted)
		} else {
			a.bookEntry(p.ID, f, *b.Single, -1, 1)
		}
	})
	special := !b.Multi && b.Single != nil && b.Single.Kind != "Normal"
	settingsPanel("作战设置", nil, func() {
		if !b.Multi && (b.Single == nil || b.Single.Kind != "Paradox") {
			a.numberOption(f.text["loop_times"], "循环次数", "1 至 9999 次")
		}
		if special {
			ui.Text("悖论模拟与保全派驻使用作业自带的编队。").Style(muted)
			return
		}
		a.flag(f.flag["use_sanity_potion"], "使用理智药")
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

func (a *desktop) bookEntry(profileID string, f *form[model.Profile], entry model.Entry, i, total int) {
	label := entry.Title
	if label == "" {
		label = entry.Stage
	}
	if label == "" {
		label = "未命名作业"
	}
	kind := map[string]string{"Normal": "普通作业", "Paradox": "悖论模拟", "Sss": "保全派驻"}[entry.Kind]
	ui.Column().Style(s.NoShrink(true), s.Radius(10), s.Background(tint), s.Padding(13), s.Gap(9)).Children(func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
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
				a.textField(f.text[entryKey("nav", i)]).Placeholder("导航关卡，留空自动识别").Label(fmt.Sprintf("第 %d 份作业导航关卡", i+1)).Style(input, flex)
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
