package ui

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only replace the JSON field when its complete value is representable.
// Unknown keys in a future schema must not disappear during a form edit.
func (a *desktop) recruitmentTimes(p *parameter) bool {
	initial := make(map[string]int)
	raw := p.value.Peek()
	if raw != "" {
		if json.Unmarshal([]byte(raw), &initial) != nil || initial == nil {
			return false
		}
		for key, n := range initial {
			if key < "3" || key > "6" || len(key) != 1 || n < 60 || n > 540 || n%10 != 0 {
				return false
			}
		}
	}
	values := maps.Clone(initial)
	choices := []string{""}
	for i := 60; i <= 540; i += 10 {
		choices = append(choices, strconv.Itoa(i))
	}
	display := func(code string) string {
		if code == "" {
			return "跟随核心"
		}
		n, _ := strconv.Atoi(code)
		return fmt.Sprintf("%d 小时 %02d 分", n/60, n%60)
	}
	ui.Column().Style(s.NoShrink(true), s.Gap(9)).Children(func() {
		ui.Text(p.spec.Title).Style(caption).Tooltip(p.spec.Key)
		ui.Text("可按星级分别设置。快捷选项为 7 小时 40 分和 9 小时。").Style(muted)
		for n := 3; n <= 6; n++ {
			key := strconv.Itoa(n)
			code := ""
			if v := values[key]; v > 0 {
				code = strconv.Itoa(v)
			}
			selected := ui.NewSignal(code)
			ui.Watch(selected.Get, func(v, _ string) {
				if v == "" {
					delete(values, key)
				} else {
					values[key], _ = strconv.Atoi(v)
				}
				if maps.Equal(initial, values) {
					p.value.Set(raw)
				} else if len(values) == 0 {
					p.value.Set("")
				} else {
					data, _ := json.Marshal(values)
					p.value.Set(string(data))
				}
			})
			ui.Row().Style(s.NoShrink(true), s.Gap(7)).Children(func() {
				ui.Text(key+" ★").Style(caption, s.Width(30))
				ui.SelectNamed(selected, choices, display).Label(key+" 星招募时长").Style(input, flex, s.Padding(0, 7)).Disabled(a.editorLocked)
				for _, preset := range []choice{{"460", "7:40"}, {"540", "9:00"}} {
					ui.Button(preset.name).Label(key+" 星 "+preset.name).Style(chip, s.Padding(0, 8)).
						Checked(func() bool { return selected.Get() == preset.value }).Disabled(a.editorLocked).
						OnClick(func() { selected.Set(preset.value) })
				}
			})
		}
	})
	return true
}
