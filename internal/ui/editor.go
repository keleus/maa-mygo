package ui

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *desktop) empty(doc *document, q *queue) {
	ui.Row().Style(panelHead).Children(func() { ui.Text("添加首个任务").Style(title) })
	ui.ScrollView().Style(flex, s.Padding(18), s.Gap(6)).Children(func() {
		if len(doc.base.Kinds) == 0 {
			ui.Text("当前没有可添加的任务类型").Style(muted)
			return
		}
		for _, k := range doc.base.Kinds {
			ui.Button("").Label("添加"+k.Name).Disabled(func() bool { return a.editorLocked() || a.actions.NewID == nil }).
				Style(s.Height(50), s.NoShrink(true), s.Gap(14), s.Padding(0, 14), s.BorderWidth(0), s.Background(tint)).
				OnClick(func() { a.create(q, k) }).
				Children(func() {
					ui.Text(k.Name).Style(caption)
					ui.Text(k.Description).Style(muted, flex, s.SingleLine(true))
					ui.Text("＋").Style(s.FontSize(18), s.TextColor(ink))
				})
		}
	})
}

func (a *desktop) inspector(doc *document, q *queue, d *taskDraft, editing *ui.Signal[bool]) {
	index := ui.NewMemo(func() int { return slices.Index(q.tasks.Get(), d) })
	head := ui.Row().Style(panelHead)
	if editing != nil {
		head.Style(s.Padding(0, 9), s.Height(52), s.Gap(4))
	}
	head.Children(func() {
		if editing != nil {
			ui.Button("返回").Label("返回队列").Style(smallButton).OnClick(func() { editing.Set(false) })
			ui.Text(d.kind.Name).Style(caption, flex, s.SingleLine(true)).Tooltip(d.task.Kind)
		} else {
			ui.Text(d.kind.Name).Style(title, s.SingleLine(true))
			ui.Text(d.task.Kind).Style(muted, s.SingleLine(true))
			ui.Spacer()
		}
		if !q.temporary {
			a.weekdays(d)
		}
		iconButton("上移任务", up, func() {
			i := index.Peek()
			q.tasks.Set(ui.MoveItems(q.tasks.Peek(), []int{i}, i-1))
		}).Disabled(func() bool { return a.editorLocked() || index.Get() <= 0 })
		iconButton("下移任务", down, func() {
			i := index.Peek()
			q.tasks.Set(ui.MoveItems(q.tasks.Peek(), []int{i}, i+2))
		}).Disabled(func() bool { return a.editorLocked() || index.Get()+1 >= len(q.tasks.Get()) })
		iconButton("复制任务", duplicate, func() { a.duplicate(q, d) }).Disabled(func() bool { return a.editorLocked() || a.actions.NewID == nil })
		iconButton("移除任务", trash, func() { a.remove.Set(d) }).Disabled(a.editorLocked).
			Style(s.Hover(s.TextColor(s.Palette.Danger)))
	})
	size := ui.Current().Size()
	scroll := ui.NewScrollState()
	ui.Watch(d.tab.Get, func(next, old int) {
		if next != old {
			scroll.ScrollTo(0, 0)
		}
	})
	ui.ScrollView().TrackScroll(scroll).Style(flex, s.Padding(14, 16), s.Gap(func() float32 {
		if size.Get().Height < 700 || d.task.Kind == "Infrast" {
			return 10
		}
		return 14
	})).Children(func() {
		ui.Show(a.trackingRun, func() {
			ui.Text("正在编辑下次运行的配置，本次执行不受影响。").Style(muted, s.TextColor(ink), s.NoShrink(true))
		})
		ui.Row().Style(s.Gap(12)).Children(func() {
			label := ui.Text("任务别名").Style(caption)
			a.textField(d.name).Placeholder(d.kind.Name).Label("任务别名").LabelledBy(label).Style(input, flex)
			ui.Switch(d.enabled, "启用任务").Disabled(a.editorLocked)
		})
		if d.task.Kind != "Infrast" && len(parameterGroups[d.task.Kind]) == 0 {
			ui.Divider().Style(s.Background(line))
		}
		ui.Show(d.rawMode, func() {
			ui.Text("任务参数 · JSON").Style(caption)
			a.textArea(d.raw).Label("JSON 参数").Style(s.Height(246), s.Padding(12), s.Radius(8), s.Background(tint))
		}, func() {
			if d.task.Kind == "Infrast" {
				a.infrastructure(d)
				return
			}
			if d.task.Kind != "Fight" {
				a.parameters(d)
				return
			}
			ui.Row().Style(s.Gap(6)).Children(func() {
				ui.Column().Style(flex, s.MaxWidth(265)).Children(func() { taskTabs(d.tab, "参数编辑方式", "作战设置", "更多参数") })
				ui.Spacer()
				ui.Show(func() bool { return d.tab.Get() == 0 }, func() {
					ui.Switch(d.stages.alternate, "备选关卡").Disabled(a.editorLocked).Tooltip("开启后可拖动排序，关闭后保存只保留第一关")
				})
			})
			ui.DynamicOn(d.tab.Get, func(tab int) {
				if tab == 1 {
					a.parameters(d)
					return
				}
				columns := 2
				if editing != nil {
					columns = 1
				}
				keys := append([]string{"stage"}, fightOptions...)
				for pair := range slices.Chunk(keys, columns) {
					ui.Row().Style(s.Gap(18), s.Align(s.Start)).Children(func() {
						for _, key := range pair {
							if key == "stage" {
								a.stageEditor(d.stages)
							} else {
								a.field(d, d.fields[key], true)
							}
						}
					})
				}
			})
		})
	})
	foot := ui.Row().Style(panelFoot)
	button := smallButton
	if editing != nil {
		foot.Style(s.Padding(0, 8), s.Gap(4))
		button = s.Of(smallButton, s.Padding(0, 5), s.Height(32))
	}
	foot.Children(func() {
		ui.Button(func() string {
			if d.rawMode.Get() {
				return "返回表单"
			}
			return "编辑 JSON"
		}).Style(button).Disabled(a.editorLocked).OnClick(func() {
			if err := q.switchMode(d); err != nil {
				a.fail(err)
			} else {
				a.status.Set(message{})
			}
		})
		ui.Spacer()
		if q.temporary {
			return
		}
		if a.actions.Perform != nil {
			runBlocked := func() bool { return a.queueBlocked() || !doc.base.CoreReady }
			ui.Button("只运行此项").Style(button).Disabled(runBlocked).OnClick(func() { a.runQueue("run-one", d.task.ID) })
			ui.Button("从此项运行").Style(button).Disabled(runBlocked).OnClick(func() { a.runQueue("run-from", d.task.ID) })
		}
		ui.Button("只验证此项").Style(button, s.TextColor(ink)).Disabled(func() bool {
			return a.queueBlocked() || !doc.base.CoreReady || a.actions.Verify == nil
		}).OnClick(func() { a.verify(d.task.ID) })
	})
}

// MyGo removes a selected range from the input signal as soon as composition
// starts. Keep that intermediate value local to the control, including when
// the user presses Cmd+S in the middle of choosing a candidate.
func (a *desktop) bindText(value, local *ui.Signal[string], composing func() bool) {
	type edit struct {
		text   string
		marked bool
	}
	ui.Watch(func() edit { return edit{local.Get(), composing()} }, func(now, _ edit) {
		if now.marked {
			a.composing = local
			return
		}
		if a.composing == local {
			a.composing = nil
		}
		value.Set(now.text)
	})
	// Keep a picker or preset change in sync with the mounted text field.
	ui.Watch(value.Get, func(next, _ string) {
		if a.composing != local && local.Peek() != next {
			local.Set(next)
		}
	})
	ui.OnCleanup(func() {
		if a.composing == local {
			a.composing = nil
		}
	})
}

func (a *desktop) textField(value *ui.Signal[string]) *ui.TextInputElement {
	local := ui.NewSignal(value.Peek())
	field := ui.TextInput(local)
	field.ReadOnly(a.editorLocked)
	a.bindText(value, local, field.Composing)
	return field
}

func (a *desktop) textArea(value *ui.Signal[string]) *ui.TextAreaElement {
	local := ui.NewSignal(value.Peek())
	field := ui.TextArea(local)
	field.ReadOnly(a.editorLocked)
	a.bindText(value, local, field.Composing)
	return field
}

func (a *desktop) parameters(d *taskDraft) {
	fields := d.other
	if d.task.Kind == "Reclamation" || d.task.Kind == "Roguelike" {
		// A change of theme may invalidate the selected mode. Never reset
		// imported data merely because the inspector was opened.
		theme := d.fields["theme"].value
		last := theme.Peek()
		ui.Watch(theme.Get, func(next, _ string) {
			if next == last {
				return
			}
			last = next
			modes := d.fieldOptions("mode")
			mode := d.fields["mode"].value
			if !slices.ContainsFunc(modes, func(c choice) bool { return c.value == mode.Peek() }) {
				mode.Set(modes[0].value)
			}
		})
	}
	if groups := parameterGroups[d.task.Kind]; len(groups) > 0 {
		a.groupedParameters(d, groups)
		return
	}
	if len(fields) == 0 {
		ui.Text("此任务无需额外设置").Style(muted)
		return
	}
	query := ui.NewSignal("")
	if len(fields) > 8 {
		ui.Watch(d.reveal.Get, func(p, _ *parameter) {
			if p != nil {
				query.Set("")
			}
		})
		ui.SearchField(query).Placeholder("搜索参数名称或字段").Label("搜索参数").Style(searchInput, s.Height(32))
	}
	filtered := ui.NewMemoFunc(func() []*parameter {
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		var result []*parameter
		for _, f := range fields {
			if strings.Contains(strings.ToLower(f.spec.Title+" "+f.spec.Key), q) {
				result = append(result, f)
			}
		}
		return result
	}, slices.Equal)
	ui.Show(func() bool { return len(filtered.Get()) == 0 }, func() { ui.Text("没有匹配的参数").Style(muted) })
	ui.For(filtered, func(p *parameter) string { return p.spec.Key }, func(p *parameter) {
		a.parameterControl(d, p)
	})
}

func (a *desktop) parameterControl(d *taskDraft, p *parameter) {
	if p.spec.Type == "strings" {
		a.stringList(d, p)
		return
	}
	if (p.spec.Key == "drops" || p.spec.Key == "plans") && a.targets(d, p) {
		return
	}
	if p.spec.Key == "recruitment_time" && a.recruitmentTimes(p) {
		return
	}
	if p.flag != nil {
		switchRow(p.flag, p.spec.Title).Style(s.MinHeight(33)).Tooltip(p.spec.Key).Disabled(a.editorLocked)
		if p.spec.Hint != "" {
			ui.Text(p.spec.Hint).Style(muted)
		}
		return
	}
	a.field(d, p, false)
}

// A failed save may switch the selected task, group and search state before
// this field exists. Consume the request only when its own view is mounted.
func (d *taskDraft) revealField(p *parameter, box ui.Element) {
	ui.Watch(d.reveal.Get, func(target, _ *parameter) {
		if target == p {
			box.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center, NearestContainer: true})
			d.reveal.Set(nil)
		}
	})
}

func (a *desktop) field(d *taskDraft, p *parameter, fight bool) {
	spec := p.spec
	problem := ui.NewMemo(func() string {
		if _, err := p.parse(fight); err != nil {
			return err.Error()
		}
		return ""
	})
	invalid := func() bool { return problem.Get() != "" }
	box := ui.Column().Style(s.Gap(5), s.NoShrink(true))
	d.revealField(p, box)
	if fight {
		box.Style(flex, s.Basis(0))
	}
	box.Children(func() {
		label := ui.Text(spec.Title).Style(caption).Tooltip(spec.Key)
		var in ui.Element
		options := ui.NewMemoFunc(func() []choice { return d.fieldOptions(spec.Key) }, slices.Equal)
		switch {
		case len(ui.Untrack(options.Get)) > 0:
			in = a.taskSelect(options, p)
			if spec.Key != "interval" {
				spec.Hint = ""
			}
		case spec.Type == "int":
			in = a.numberField(p, fight)
		case spec.Type == "numbers":
			in = a.stars(p)
			spec.Hint = ""
		case spec.Type == "path":
			ui.Row().Style(s.Gap(6)).Children(func() {
				in = a.textField(p.value).Style(input, flex)
				ui.Button("选择…").Label("选择" + spec.Title).Style(smallButton).Disabled(a.editorLocked).OnClick(func() {
					a.pickFile("选择"+spec.Title, false, nil, func(path string) { p.value.Set(path) })
				})
			})
		case spec.Type == "array" || spec.Type == "object":
			in = a.textArea(p.value).Style(s.Height(88), s.Background(tint))
		default:
			in = a.textField(p.value).Style(input)
		}
		in.Label(spec.Title).LabelledBy(label).Invalid(invalid)
		hint := ui.Text(func() string {
			if invalid() {
				return problem.Get()
			}
			return spec.Hint
		}).Style(muted, s.When(invalid, s.TextColor(s.Palette.Danger)))
		hint.Hidden(func() bool { return spec.Hint == "" && !invalid() })
		in.DescribedBy(hint)
	})
}

// Weekdays are only a mask on a task. Editing the mask never registers or
// starts a timer, and every valid selection retains at least one day.
func (a *desktop) weekdays(d *taskDraft) {
	open := ui.NewSignal(false)
	count := ui.NewMemo(func() int {
		n := 0
		for _, enabled := range d.days.Get() {
			if enabled {
				n++
			}
		}
		return n
	})
	button := ui.Button("周计划").Tooltip(func() string { return "执行日 · " + daySummary(d.days.Get()) }).Style(smallButton,
		s.When(func() bool { return count.Get() != 7 }, s.TextColor(ink), s.Background(soft), s.BorderColor(soft))).
		Disabled(a.editorLocked).OnClick(func() { open.Set(!open.Peek()) })
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Label("任务周计划").Style(s.Padding(16), s.Gap(12))
		ui.Text("允许执行的日期").Style(caption)
		ui.Row().Style(s.Gap(6)).Children(func() {
			for i, label := range []string{"一", "二", "三", "四", "五", "六", "日"} {
				on := func() bool { return d.days.Get()[i] }
				ui.Button(label).Label("周"+label).Checked(on).
					Style(s.Width(32), s.Height(32), s.Padding(0), s.Checked(s.Background(soft), s.BorderColor(ink), s.TextColor(ink))).
					Disabled(func() bool { return a.editorLocked() || on() && count.Get() == 1 }).
					OnClick(func() {
						days := d.days.Peek()
						days[i] = !days[i]
						d.days.Set(days)
					})
			}
		})
		ui.Row().Style(s.Gap(8)).Children(func() { dayPresets(d.days, a.editorLocked) })
		ui.Text("按游戏区服凌晨 4 点换日。").Style(muted)
	})
}
