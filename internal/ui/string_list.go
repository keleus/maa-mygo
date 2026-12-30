package ui

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const storeGoods = "招聘许可 龙门币 技巧概要 碳 家具零件 加急许可 基础作战记录 初级作战记录 中级作战记录 赤金 固源岩 糖 装置 聚酸酯 异铁 酮凝集 芯片助剂"

var stringPresets = map[string]string{
	"buy_first": storeGoods, "blacklist": storeGoods,
	"preserve_tags": "支援机械 高级资深干员 资深干员 召唤 快速复活 控场 爆发 削弱",
	"first_tags":    "先锋干员 近卫干员 重装干员 狙击干员 术师干员 医疗干员 辅助干员 特种干员 治疗 支援 输出 生存 防护 减速",
	"themes":        "夜间 银凇", "tools_to_craft": "荧光棒 发电机",
}

func splitList(text string) []string {
	items := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '，' || r == '\n' })
	for i := range items {
		items[i] = strings.TrimSpace(items[i])
	}
	return slices.DeleteFunc(items, func(s string) bool { return s == "" })
}

// Typing, pasting multiple values, picking a preset and dragging a row all
// write the same draft. There is no second, uncommitted "add item" buffer.
func (a *desktop) stringList(d *taskDraft, p *parameter) {
	key, title := p.spec.Key, p.spec.Title
	items := ui.NewMemoFunc(func() []string { return splitList(p.text()) }, slices.Equal)
	write := func(values []string) { p.value.Set(strings.Join(values, ", ")) }
	other := d.fields[map[string]string{"buy_first": "blacklist", "blacklist": "buy_first"}[key]]
	ui.Column().Style(s.NoShrink(true), s.Gap(7)).Children(func() {
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Text(title).Style(caption, flex).Tooltip(key)
			if options := strings.Fields(stringPresets[key]); len(options) > 0 {
				open := ui.NewSignal(false)
				button := ui.Button("常用选项").Label(title+"常用选项").Style(smallButton, s.TextColor(ink)).
					Disabled(a.editorLocked).OnClick(func() { open.Set(!open.Peek()) })
				ui.Popover(button, open, func(panel ui.Element) {
					panel.Label(title+"选项").Style(s.Width(288), s.Padding(14), s.Gap(9))
					ui.Text(title).Style(caption)
					if other != nil {
						ui.Text("选择商品时，会从「" + other.spec.Title + "」中移除同名项。").Style(muted)
					}
					ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
						for _, item := range options {
							on := func() bool { return slices.Contains(items.Get(), item) }
							ui.Button(item).Style(chip).Checked(on).Disabled(a.editorLocked).OnClick(func() {
								list := slices.Clone(items.Peek())
								if on() {
									write(slices.DeleteFunc(list, func(v string) bool { return v == item }))
									return
								}
								if other != nil {
									old := splitList(other.text())
									if slices.Contains(old, item) {
										other.value.Set(strings.Join(slices.DeleteFunc(old, func(v string) bool { return v == item }), ", "))
									}
								}
								write(append(list, item))
							})
						}
					})
					ui.Button("完成").Style(smallButton).OnClick(func() { open.Set(false) })
				})
			}
		})
		a.textField(p.value).Label(title).Placeholder("可直接输入，多项用逗号分隔").Style(input, s.NoShrink(true))
		if other != nil {
			ui.Show(func() bool {
				others := splitList(other.text())
				return slices.ContainsFunc(items.Get(), func(v string) bool { return slices.Contains(others, v) })
			}, func() {
				ui.Text("两份清单中有同名商品，请只保留在其中一份。").Style(muted, s.TextColor(s.Palette.Warning))
			})
		}
		ui.Show(func() bool { return len(items.Get()) > 0 }, func() {
			entryList(a, title+"列表", title+"项", items.Get, write, func(s string) string { return s }, nil, 5)
		})
	})
}
