package ui

import (
	"context"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
)

type avdSnapshot struct {
	running []device.AVDTarget
	problem string
}

// A scan belongs to this list, not to the task queue. Cancel it on navigation
// and discard any older result when an explicit start or exit finishes.
func (a *desktop) avdStatusList(d *avdDialog, names []string, status *ui.Signal[*avdSnapshot]) {
	scan := a.actions.RunningAVDs
	adb := strings.TrimSpace(d.form.text["adb"].Peek())
	current := ui.Current()
	disposed := false
	var cancel func()
	var refresh func()
	refresh = func() {
		if disposed {
			return
		}
		if cancel != nil {
			cancel()
		}
		if scan == nil {
			return
		}
		ctx, stop := context.WithCancel(context.Background())
		cancel = stop
		go func() {
			probe, finish := context.WithTimeout(ctx, 10*time.Second)
			defer finish()
			targets, err := scan(probe, adb)
			next := &avdSnapshot{running: targets}
			if err != nil {
				next.problem = err.Error()
			}
			if probe.Err() == context.DeadlineExceeded {
				next.problem = "读取 AVD 状态超时"
			}
			current.Post(func() {
				if ctx.Err() != nil {
					return
				}
				stop()
				prev := status.Peek()
				if prev == nil || prev.problem != next.problem || !slices.Equal(prev.running, next.running) {
					status.Set(next)
				}
				cancel = current.After(4*time.Second, refresh)
			})
		}()
	}
	refresh()
	ui.OnCleanup(func() {
		disposed = true
		if cancel != nil {
			cancel()
		}
	})
	ui.Show(func() bool { return status.Get() != nil && status.Get().problem != "" }, func() {
		ui.Text(func() string { return status.Get().problem }).Style(muted, s.TextColor(s.Palette.Danger))
	})
	list := ui.ScrollView().Style(s.NoShrink(true), s.Gap(8), s.Padding(9), s.Background(tint), s.Radius(10))
	if d.fromPage {
		list.Style(s.Dynamic(func() s.Attr { return s.MaxHeight(max(270, current.Size().Get().Height-425)) }))
	} else if d.name != "" {
		list.Style(s.MaxHeight(212))
	} else {
		list.Style(s.MaxHeight(264))
	}
	list.Children(func() {
		ui.DynamicOn(status.Get, func(snapshot *avdSnapshot) {
			var running []device.AVDTarget
			if snapshot != nil {
				running = snapshot.running
			}
			if len(names) == 0 && len(running) == 0 {
				switch {
				case snapshot == nil && scan != nil:
					ui.Text("正在检测运行中的 AVD…").Style(muted)
				case snapshot != nil && snapshot.problem != "":
					ui.Text("未找到本机注册的 AVD，暂时无法确认是否有其他实例正在运行。").Style(muted)
				default:
					ui.Text("未发现本机虚拟机。可新建 AVD，或在「绑定设置」中手动填写名称和端口。").Style(muted)
				}
			}
			for _, name := range names {
				found := false
				for _, target := range running {
					if target.Name == name {
						a.avdStatusRow(d, target, snapshot, refresh)
						found = true
					}
				}
				if !found {
					a.avdStatusRow(d, device.AVDTarget{Name: name, ADB: adb}, snapshot, refresh)
				}
			}
			// Android Studio may use a different AVD directory. Still allow
			// controlling an instance identified by its running console.
			for _, target := range running {
				if !slices.Contains(names, target.Name) {
					a.avdStatusRow(d, target, snapshot, refresh)
				}
			}
		})
	})
}

func (a *desktop) avdNameButton(d *avdDialog, name string, picking bool) {
	label := d.display(name)
	if picking && d.info[name].API > 0 {
		label += "  ·  " + avdSystem(d.info[name])
	}
	if name == d.name {
		label += "  ·  当前配置"
	}
	button := ui.Button(label).Label("选择 "+name).Tooltip("实例 ID · "+name).Style(chip, s.Justify(s.Start), s.SingleLine(true))
	if picking {
		button.Style(s.Width(s.Fill), s.NoShrink(true))
	} else {
		button.Style(flex, s.Basis(0), s.Padding(0, 3), s.BorderWidth(0), s.FontSize(14), s.FontWeight(s.Semibold),
			s.Background(s.Transparent), s.Checked(s.Background(s.Transparent), s.TextColor(ink)),
			s.Hover(s.Background(tint)))
	}
	button.
		Checked(func() bool { return d.selected.Get() == name }).Disabled(func() bool { return a.picking.Get() || picking && a.noAction() }).OnClick(func() {
		d.selected.Set(name)
		d.reporting.Set(false)
		if picking {
			a.chooseAVD(d, name)
		}
	})
}

func (a *desktop) avdStatusRow(d *avdDialog, t device.AVDTarget, state *avdSnapshot, refresh func()) {
	running := t.Address != ""
	stopped := !running && state != nil && state.problem == ""
	info := d.info[t.Name]
	wide := d.fromPage && ui.Current().Size().Peek().Width >= compactWidth
	ui.Column().Style(s.NoShrink(true), s.Gap(5), s.Padding(9, 11), s.Radius(10), s.Background(paper), s.BorderWidth(1), s.Dynamic(func() s.Attr {
		if d.selected.Get() == t.Name {
			return s.BorderColor(ink)
		}
		return s.BorderColor(line)
	})).Children(func() {
		ui.Row().Style(s.Gap(16), s.Align(s.Center)).Children(func() {
			if wide {
				a.avdIcon(t.Name, 36)
			}
			ui.Column().Style(flex, s.Basis(0), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
					a.avdNameButton(d, t.Name, false)
					if info.CanRename && (a.actions.SetAVDMode != nil || a.actions.SetAVDInstanceIcon != nil) {
						openDisplay := func() {
							d.selected.Set(t.Name)
							d.stopped = stopped
							d.reporting.Set(false)
							a.avdDetails(d, "display")
						}
						if wide {
							ui.Button("显示与图标").Label("显示与图标 "+t.Name).Style(smallButton, s.BorderWidth(0), s.Background(s.Transparent), s.TextColor(ink), s.Padding(0, 4)).Disabled(a.noAction).OnClick(openDisplay)
						} else {
							iconButton("显示与图标 "+t.Name, pageSymbols[preferencesPage], openDisplay).Disabled(a.noAction).Tooltip("显示与图标")
						}
					}
					if info.CanRename && a.actions.RenameAVD != nil {
						ui.Button("重命名").Label("重命名 "+t.Name).Style(smallButton, s.BorderWidth(0), s.Background(s.Transparent), s.TextColor(ink), s.Padding(0, 4)).Disabled(a.noAction).OnClick(func() {
							d.renameID = t.Name
							d.reporting.Set(false)
							a.avdDetails(d, "rename")
						})
					}
				})
				ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
					status, color := "状态未知", s.Palette.TextMuted
					switch {
					case running:
						status, color = "运行中 · "+t.Address, ink
					case stopped:
						status = "已停止"
					case state == nil && a.actions.RunningAVDs != nil:
						status = "检测中…"
					}
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(color))
					ui.Text(status).Style(muted, s.TextColor(color), flex, s.SingleLine(true))
					if wide && info.Edition != "" {
						ui.Text(info.Edition).Style(muted, s.Background(tint), s.Padding(2, 6), s.Radius(5))
					}
					if d.fromPage && !wide {
						a.avdControls(d, t, stopped, refresh)
					}
				})
			})
			if wide {
				ui.Column().Style(s.Width(235), s.Gap(6)).Children(func() { a.avdSpecs(t, info) })
				ui.Row().Style(s.Width(114), s.Gap(8), s.Justify(s.End)).Children(func() { a.avdControls(d, t, stopped, refresh) })
			}
		})
		if !wide {
			a.avdSpecs(t, info)
			if !d.fromPage {
				ui.Row().Style(s.Gap(6), s.Justify(s.End)).Children(func() { a.avdControls(d, t, stopped, refresh) })
			}
		}
	})
}

func (a *desktop) avdControls(d *avdDialog, t device.AVDTarget, stopped bool, refresh func()) {
	if stopped && a.actions.StartAVD != nil {
		ui.PrimaryButton("启动").Label("启动 " + t.Name).Style(smallButton).Disabled(a.noAction).OnClick(func() {
			d.selected.Set(t.Name)
			d.reporting.Set(true)
			start, hidden := a.actions.StartAVD, d.form.flag["launch_hidden"].Peek()
			a.startThen("avd-start", "正在启动 "+d.display(t.Name)+"…", "已启动 "+d.display(t.Name), func(ctx context.Context, log func(string)) error {
				return start(ctx, t.Name, t.ADB, hidden, log)
			}, refresh)
		})
	}
	if t.Address == "" {
		return
	}
	if view := a.actions.ViewAVD; view != nil {
		ui.PrimaryButton("查看").Label("查看 " + t.Name + " " + t.Address).Style(smallButton).Disabled(a.picking.Get).OnClick(func() {
			if err := view(t, !a.busy()); err != nil {
				a.fail(err)
				d.reporting.Set(true)
			}
		})
	}
	if closeAVD := a.actions.CloseAVD; closeAVD != nil {
		ui.Button("退出").Label("退出 "+t.Name+" "+t.Address).Style(smallButton, s.TextColor(s.Palette.Danger)).Disabled(a.noAction).OnClick(func() {
			d.reporting.Set(true)
			a.startThen("avd-close", "正在退出 "+d.display(t.Name)+"…", "已退出 "+d.display(t.Name), func(ctx context.Context, log func(string)) error {
				return closeAVD(ctx, t, log)
			}, refresh)
		})
	}
}
