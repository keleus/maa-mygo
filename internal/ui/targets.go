package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/catalog"
)

type targetRow map[string]any

// Fight uses an unordered ID -> count object. Stock and operator targets
// are ordered arrays that may include fields added by another client.
func targetRows(kind string, p *parameter) ([]targetRow, bool) {
	raw := p.text()
	if raw == "" {
		return nil, true
	}
	v, err := catalog.Parse(p.spec, raw)
	if err != nil {
		return nil, false
	}
	var rows []targetRow
	if kind == "Fight" {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		for _, id := range slices.Sorted(maps.Keys(obj)) {
			rows = append(rows, targetRow{"item": id, "target": obj[id]})
		}
	} else {
		list, ok := v.([]any)
		if !ok {
			return nil, false
		}
		for _, item := range list {
			row, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			rows = append(rows, row)
		}
	}
	return rows, true
}

func writeTargets(kind string, p *parameter, rows []targetRow) {
	var v any = rows
	if len(rows) == 0 {
		if p.initial == "[]" || p.initial == "{}" {
			p.value.Set(p.initial)
			return
		}
		p.value.Set("")
		return
	}
	if kind == "Fight" {
		obj := make(map[string]any, len(rows))
		for _, row := range rows {
			obj[row["item"].(string)] = row["target"]
		}
		v = obj
	}
	p.value.Set(catalog.Display(p.spec, v))
}

type targetDialog struct {
	kind, noun string
	p          *parameter
	index      int
	names      map[string]string
}

func (a *desktop) targets(d *taskDraft, p *parameter) bool {
	kind := d.task.Kind
	if !ui.Untrack(func() bool { _, ok := targetRows(kind, p); return ok }) {
		return false
	}
	noun, limit := "掉落目标", 0
	switch kind {
	case "Stock":
		noun, limit = "库存目标", 5
	case "OperProgress":
		noun, limit = "养成目标", 5
	}
	rows := ui.NewMemoFunc(func() []targetRow { list, _ := targetRows(kind, p); return list }, func(a, b []targetRow) bool { return reflect.DeepEqual(a, b) })
	render := func(names map[string]string) {
		edit := func(index int) { a.targetEdit.Set(&targetDialog{kind, noun, p, index, names}) }
		ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
			ui.Text(p.spec.Title).Style(caption, flex).Tooltip(p.spec.Key)
			ui.Button("添加"+noun).Style(smallButton, s.TextColor(ink)).Disabled(a.editorLocked).OnClick(func() { edit(-1) })
		})
		ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
			hint := "未设置掉落数量，按作战次数和理智限制结束。"
			if kind == "Stock" {
				hint = "添加材料、关卡和库存目标，按列表顺序补货。"
			}
			if kind == "OperProgress" {
				hint = "添加干员后可设置精英化、技能等级与专精。"
			}
			ui.Text(hint).Style(muted)
		}, func() {
			describe := func(row targetRow) string {
				if kind == "OperProgress" {
					text := paramValue(row, "name")
					if n := paramValue(row, "elite"); n != "" {
						text += " · 精英 " + n
					}
					if n := paramValue(row, "skill_level"); n != "" {
						text += " · 技能 " + n
					}
					return text
				}
				id := paramValue(row, "item")
				text := cmp.Or(names[id], id) + " × " + paramValue(row, "target")
				if kind == "Stock" {
					text += " · " + paramValue(row, "stage")
				}
				return text
			}
			entryList(a, p.spec.Title+"列表", noun, rows.Get, func(next []targetRow) { writeTargets(kind, p, next) }, describe, edit, limit)
		})
	}
	if kind == "OperProgress" || a.actions.ItemNames == nil {
		render(nil)
	} else {
		read := a.actions.ItemNames
		items := ui.NewAsync(nil, func(context.Context, struct{}) (map[string]string, error) { return read(), nil })
		ui.Loading(func() { ui.Text("正在读取材料名称…").Style(muted) }, func() {
			ui.DynamicOnFunc(items.Get, render, maps.Equal)
		})
	}
	return true
}

// A row is staged separately. Cancel, a validation error or an unfinished
// IME composition must not change the parent field or any sibling entry.
func (a *desktop) targetDialog(d *targetDialog, panel ui.Element) {
	name := "添加" + d.noun
	rows := ui.Untrack(func() []targetRow { list, _ := targetRows(d.kind, d.p); return list })
	row := targetRow{}
	if d.index >= 0 {
		name = "编辑" + d.noun
		row = maps.Clone(rows[d.index])
	}
	panel.Label(name).Style(dialogWidth(465), s.MaxHeight(s.Percent(96)), s.Padding(18), s.Gap(14))
	ui.Text(name).Style(title, s.NoShrink(true))
	problem := ui.NewSignal("")
	fields := map[string]*ui.Signal[string]{}
	field := func(key string) *ui.Signal[string] {
		if fields[key] == nil {
			fields[key] = ui.NewSignal(paramValue(row, key))
		}
		return fields[key]
	}
	var mastery []*ui.Signal[string]
	ui.ScrollView().Style(s.Gap(12), s.MaxHeight(365), s.MinHeight(0)).Children(func() {
		if d.kind == "OperProgress" {
			a.textOption(field("name"), "干员名称", "")
			choiceButtons(field("elite"), "精英化目标", a.editorLocked, choice{"", "不设置"}, choice{"1", "精英一"}, choice{"2", "精英二"})
			levels := []choice{{"", "不设置"}}
			for i := 2; i <= 7; i++ {
				levels = append(levels, choice{strconv.Itoa(i), strconv.Itoa(i)})
			}
			choiceButtons(field("skill_level"), "技能等级", a.editorLocked, levels...)
			ui.Text("目标专精等级").Style(caption)
			old, _ := row["skill_mastery"].([]any)
			ui.Row().Style(s.Gap(6)).Children(func() {
				for i := 0; i < 3; i++ {
					value := "0"
					if len(old) == 3 {
						value = fmt.Sprint(old[i])
					}
					state := ui.NewSignal(value)
					mastery = append(mastery, state)
					ui.Column().Style(flex, s.Basis(0), s.Gap(4)).Children(func() {
						ui.Text(fmt.Sprintf("技能 %d", i+1)).Style(muted)
						ui.SelectNamed(state, []string{"0", "1", "2", "3"}, func(s string) string {
							if s == "0" {
								return "不设置"
							}
							return "专精 " + s
						}).Label(fmt.Sprintf("技能 %d 专精", i+1)).Style(input, s.MinWidth(0), s.Width(s.Fill), s.Padding(0, 5)).Disabled(a.editorLocked)
					})
				}
			})
			return
		}
		a.materialField(field("item"), d.names)
		label := "掉落数量"
		if d.kind == "Stock" {
			label = "目标库存"
			ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
				ui.Text("作战关卡").Style(caption)
				a.textField(field("stage")).Label("库存关卡").Placeholder("例如 1-7").Style(input, flex)
				if a.actions.Stages != nil {
					ui.Button("选关").Label("选择库存关卡").Style(smallButton).Disabled(a.editorLocked).OnClick(func() { a.stageValue.Set(field("stage")) })
				}
			})
		}
		a.numberOption(field("target"), label, "填写大于 0 的整数")
		if d.kind == "Stock" {
			a.numberOption(field("medicine"), "理智药上限", "留空沿用任务设置")
			a.numberOption(field("stone"), "源石上限", "会消耗源石，留空不使用")
		}
	})
	ui.Show(func() bool { return problem.Get() != "" }, func() { ui.Text(problem).Style(muted, s.TextColor(s.Palette.Danger), s.NoShrink(true)) })
	ui.Row().Style(s.NoShrink(true), s.Justify(s.End), s.Gap(8)).Children(func() {
		ui.Button("取消").Style(control).OnClick(func() { a.targetEdit.Set(nil) })
		ui.PrimaryButton("确认").Style(control).Disabled(a.editorLocked).OnClick(func() {
			if a.composing != nil {
				return
			}
			if err := d.apply(rows, row, fields, mastery); err != nil {
				problem.Set(err.Error())
				return
			}
			a.targetEdit.Set(nil)
		})
	})
}

func (d *targetDialog) apply(rows []targetRow, original targetRow, fields map[string]*ui.Signal[string], mastery []*ui.Signal[string]) error {
	row := maps.Clone(original)
	for key, signal := range fields {
		v := strings.TrimSpace(signal.Peek())
		if v == "" {
			delete(row, key)
			continue
		}
		switch key {
		case "name", "item", "stage":
			row[key] = v
		default:
			n, err := strconv.ParseInt(v, 10, 32)
			if err != nil || n < 0 {
				return errors.New("数量与等级请填写非负整数")
			}
			row[key] = n
		}
	}
	if len(mastery) > 0 {
		var levels []int
		for _, field := range mastery {
			n, _ := strconv.Atoi(field.Peek())
			levels = append(levels, n)
		}
		if slices.Max(levels) > 0 {
			row["skill_mastery"] = levels
		} else {
			delete(row, "skill_mastery")
		}
	}
	params := map[string]any{"plans": []any{map[string]any(row)}}
	if d.kind == "Fight" {
		id, _ := row["item"].(string)
		if id == "" {
			return errors.New("请填写材料 ID 或选择材料")
		}
		for i, r := range rows {
			if i != d.index && r["item"] == id {
				return errors.New("已添加该材料，请直接编辑已有目标")
			}
		}
		params = map[string]any{"drops": map[string]any{id: row["target"]}}
	}
	if err := catalog.Validate(d.kind, params); err != nil {
		return err
	}
	if d.index < 0 {
		rows = append(rows, row)
	} else {
		rows[d.index] = row
	}
	writeTargets(d.kind, d.p, rows)
	return nil
}

func (a *desktop) materialField(id *ui.Signal[string], names map[string]string) {
	searching, query := ui.NewSignal(false), ui.NewSignal("")
	ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
		ui.Text("材料 ID").Style(caption)
		a.textField(id).Label("材料 ID").Placeholder("例如 30012").Style(input, flex)
		if len(names) > 0 {
			ui.Button("查找材料").Style(smallButton).Disabled(a.editorLocked).OnClick(func() { searching.Set(!searching.Peek()) })
		}
	})
	ui.Show(searching, func() {
		ui.SearchField(query).Label("搜索材料").Placeholder("输入材料名称或 ID").AutoFocus().Style(searchInput, s.NoShrink(true))
		ids := slices.Sorted(maps.Keys(names))
		filtered := ui.NewMemoFunc(func() []string {
			q := strings.ToLower(strings.TrimSpace(query.Get()))
			var results []string
			for _, key := range ids {
				if strings.Contains(strings.ToLower(key+" "+names[key]), q) {
					results = append(results, key)
				}
			}
			return results
		}, slices.Equal)
		ui.List(filtered, func(key string) string { return key }, func(key string, _ ui.ListRow) {
			ui.Button("").Label("选择材料 "+names[key]+" "+key).Style(smallButton, s.Gap(8), s.Background(tint), s.BorderWidth(0)).
				OnClick(func() { id.Set(key); searching.Set(false) }).Children(func() {
				ui.Text(names[key]).Style(caption, flex, s.SingleLine(true))
				ui.Text(key).Style(muted)
			})
		}).Label("材料列表").RowHeight(34).Style(s.Height(102), s.NoShrink(true)).Children(func() { ui.Text("没有匹配的材料").Style(muted) })
	}, func() {
		ui.Show(func() bool { return names[id.Get()] != "" }, func() { ui.Text(func() string { return names[id.Get()] }).Style(muted, s.TextColor(ink)) })
	})
}
