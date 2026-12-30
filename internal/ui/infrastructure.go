package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var facilities = []choice{
	{"Mfg", "制造站"}, {"Trade", "贸易站"}, {"Power", "发电站"}, {"Control", "控制中枢"},
	{"Reception", "会客室"}, {"Office", "办公室"}, {"Dorm", "宿舍"}, {"Training", "训练室"},
	{"Processing", "加工站"}, {"Recycle", "回收站"}, {"AssistantChange", "更换助理"},
}

func facilityName(code string) string {
	for _, f := range facilities {
		if f.value == code {
			return f.name
		}
	}
	return code
}

func listValues(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, ", ")
}

// Use a single choice for mutually exclusive protocol values. The first
// render must leave absent defaults and unknown imported modes untouched.
func (a *desktop) modeBar(label string, options []choice, selected func() string, choose func(string)) {
	initial := slices.IndexFunc(options, func(o choice) bool { return o.value == ui.Untrack(selected) })
	index := ui.NewSignal(initial)
	names := make([]string, len(options))
	for i, opt := range options {
		names[i] = opt.name
	}
	bar := segments(index, label, names...)
	for i := range options {
		bar.Choice(i).Disabled(a.editorLocked)
	}
	ui.Watch(index.Get, func(i, _ int) {
		if i >= 0 && i < len(options) && options[i].value != ui.Untrack(selected) && !a.editorLocked() {
			choose(options[i].value)
		}
	})
}

func segments(index *ui.Signal[int], label string, names ...string) *ui.ChoiceElement {
	bar := ui.Segmented(index, names...).FillEqually()
	bar.Label(label).Style(s.Background(tint), s.BorderWidth(0), s.Padding(3), s.Radius(12), s.Height(36))
	for i := range names {
		bar.Choice(i).Style(s.Padding(0, 2), s.Radius(9), s.FontSize(13), s.TextColor(s.Palette.TextMuted),
			s.Checked(s.Background(paper), s.TextColor(ink), s.FontWeight(s.Semibold)))
	}
	return bar
}

func (a *desktop) infrastructure(d *taskDraft) {
	fields := d.fields
	mode := func() string {
		if x := fields["mode"].text(); x != "" {
			return x
		}
		return "0"
	}
	has := func(code string) bool { return slices.Contains(listValues(fields["facility"].text()), code) }
	show := func(keys ...string) {
		for _, key := range keys {
			a.parameterControl(d, fields[key])
		}
	}
	taskTabs(d.tab, "基建设置", "排班", "设施", "宿舍与会客", "干员")
	ui.DynamicOn(d.tab.Get, func(tab int) {
		switch tab {
		case 0:
			a.modeBar("排班方式", d.fieldOptions("mode"), mode, fields["mode"].value.Set)
			ui.DynamicOn(mode, func(value string) {
				switch value {
				case "10000":
					a.shiftSettings(d)
				case "20000":
					ui.Text("轮换模式会跳过中枢、发电站、宿舍、办公室和回收站。").Style(muted)
				case "0":
					ui.Text("由核心按心情和技能安排干员。可在「设施」中选择参与换班的房间。").Style(muted)
				default:
					ui.Text("当前排班方式为 " + value + "，可在上方重新选择。").Style(muted)
				}
				if value != "10000" {
					show("drones")
				}
				if value != "20000" || ui.Untrack(fields["threshold"].needsCorrection) {
					a.threshold(d, fields["threshold"])
				}
				show("replenish")
			})
			ui.Show(func() bool { return fields["facility"].text() == "" }, func() {
				ui.Button("尚未选择设施 · 前往设置").Style(control, s.TextColor(ink)).OnClick(func() { d.tab.Set(1) })
			})
		case 1:
			a.facilityEditor(fields["facility"], mode)
		case 2:
			ui.Show(func() bool { return has("Dorm") }, func() {
				ui.Text("宿舍").Style(caption, s.TextColor(ink))
				show("smart_rest", "dorm_notstationed_enabled", "dorm_trust_enabled")
			})
			ui.Show(func() bool { return has("Reception") }, func() {
				ui.Text("会客室").Style(caption, s.TextColor(ink))
				show("reception_message_board", "reception_clue_exchange", "reception_send_clue")
			})
			ui.Show(func() bool { return has("Training") }, func() { show("continue_training") })
			ui.Button("在「设施」中调整宿舍、会客室和训练室").Style(smallButton, s.TextColor(ink)).OnClick(func() { d.tab.Set(1) })
		case 3:
			ui.Show(func() bool { return mode() == "0" }, func() {
				show("fiammetta_recovery_enabled")
				ui.Show(fields["fiammetta_recovery_enabled"].flag, func() { show("fiammetta_targets") })
				show("use_pinus_sylvestris", "use_perception_information", "use_worldly_plight", "use_abyssal_hunter")
			}, func() {
				ui.Text("干员组合和菲亚梅塔恢复适用于智能排班。").Style(muted)
				ui.Button("查看排班方式").Style(smallButton).OnClick(func() { d.tab.Set(0) })
			})
		}
	})
}

func (a *desktop) threshold(d *taskDraft, p *parameter) {
	invalid := func() bool { _, err := p.parse(false); return err != nil }
	box := ui.Column().Style(s.Gap(7), s.NoShrink(true))
	d.revealField(p, box)
	box.Children(func() {
		ui.Row().Style(s.Gap(10)).Children(func() {
			ui.Text("心情阈值").Style(caption)
			ui.Spacer()
			for _, n := range []int{20, 30, 50} {
				value := float64(n) / 100
				ui.Button(fmt.Sprintf("%d%%", n)).Style(chip).Checked(func() bool {
					v, err := strconv.ParseFloat(p.text(), 64)
					return err == nil && v == value
				}).Disabled(a.editorLocked).OnClick(func() { p.value.Set(strconv.FormatFloat(value, 'f', -1, 64)) })
			}
			a.textField(p.value).Label(p.spec.Title).Placeholder("默认").Invalid(invalid).Style(input, s.Width(65))
		})
		ui.Text("填 0 到 1 之间的数值，例如 0.3 表示 30%。").Style(muted, s.When(invalid, s.TextColor(s.Palette.Danger)))
	})
}

func (a *desktop) facilityEditor(p *parameter, mode func() string) {
	rows := ui.NewMemoFunc(func() []string { return listValues(p.text()) }, slices.Equal)
	update := func(items []string) {
		if !a.editorLocked() {
			p.value.Set(strings.Join(items, ", "))
		}
	}
	ui.Row().Style(s.Gap(8)).Children(func() {
		ui.Text(func() string { return fmt.Sprintf("已选 %d 个设施", len(rows.Get())) }).Style(caption)
		ui.Spacer()
		ui.Button("选择常用设施").Style(smallButton, s.TextColor(ink)).Disabled(a.editorLocked).OnClick(func() {
			items := slices.Clone(rows.Peek())
			for _, f := range facilities[:7] {
				if !slices.Contains(items, f.value) {
					items = append(items, f.value)
				}
			}
			update(items)
		})
	})
	ui.Row().Style(s.Wrap(true), s.Gap(6), s.NoShrink(true)).Children(func() {
		for _, f := range facilities {
			ui.Button(f.name).Style(chip).Checked(func() bool { return slices.Contains(rows.Get(), f.value) }).
				Disabled(a.editorLocked).OnClick(func() {
				items := slices.Clone(rows.Peek())
				if slices.Contains(items, f.value) {
					update(slices.DeleteFunc(items, func(x string) bool { return x == f.value }))
				} else {
					update(append(items, f.value))
				}
			})
		}
	})
	ui.Text(func() string {
		if len(rows.Get()) == 0 {
			return "请至少选择一个设施，才能运行基建换班。"
		}
		if mode() == "0" {
			return "智能排班由核心决定顺序。选择会保留到其他排班方式。"
		}
		return "拖动行或使用箭头调整设施顺序。"
	}).Style(muted, s.When(func() bool { return len(rows.Get()) == 0 }, s.TextColor(s.Palette.Warning)))
	ui.Show(func() bool { return len(rows.Get()) > 0 && mode() != "0" }, func() {
		entryList(a, "设施顺序", "设施", rows.Get, update, facilityName, nil, 7)
	})
}
