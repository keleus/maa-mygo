package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/model"
)

func (a *desktop) avdOverview(doc *document, q *queue) {
	id := q.profile.ID
	f := doc.settings.profiles[id]
	selected := ui.NewSignal(strings.TrimSpace(f.text["avd_name"].Peek()))
	revision := ui.NewSignal(0)
	refresh := func() { revision.Set(revision.Peek() + 1) }
	settingsPanel("AVD 管理", nil, func() {
		ui.DynamicOn(revision.Get, func(int) {
			d := newAVDDialog(id, f, "list")
			d.fromPage, d.selected = true, selected
			a.avdList(d, false, refresh)
		})
	})
	ui.Watch(a.avdEdit.Get, func(next, prev *avdDialog) {
		if next == nil && prev != nil && prev.fromPage {
			refresh()
		}
	})
}

func (a *desktop) avdList(d *avdDialog, picking bool, refresh func()) {
	names, err := device.LocalAVDs()
	d.info = make(map[string]device.AVDInfo, len(names))
	for _, id := range names {
		d.info[id] = device.LocalAVDInfo(id)
	}
	play := d.form.text["touch"].Peek() == "MacPlayTools"
	status := ui.NewSignal[*avdSnapshot](nil)
	ui.Row().Style(s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
		ui.Text(func() string {
			count := len(names)
			if snapshot := status.Get(); snapshot != nil {
				count = len(snapshot.running)
				for _, name := range names {
					if !slices.ContainsFunc(snapshot.running, func(t device.AVDTarget) bool { return t.Name == name }) {
						count++
					}
				}
			}
			return fmt.Sprintf("本机 AVD · %d", count)
		}).Style(caption, flex, s.MinWidth(82))
		if d.fromPage {
			ui.Show(func() bool { return status.Get() != nil && status.Get().problem == "" }, func() {
				ui.Text(func() string { return fmt.Sprintf("运行中 %d", len(status.Get().running)) }).Style(muted, s.Background(soft), s.TextColor(ink), s.Padding(4, 8), s.Radius(8))
			})
		}
		if !picking {
			a.avdDefaultMenu()
		}
		ui.Button("刷新").Style(smallButton).Disabled(a.picking.Get).OnClick(refresh)
		ui.PrimaryButton("新建 AVD").Style(smallButton).Disabled(a.noAction).OnClick(func() { a.avdDetails(d, "new") })
	})
	if err != nil {
		ui.Text("无法读取 AVD 目录 · " + err.Error()).Style(muted)
	}
	if picking {
		if len(names) == 0 {
			ui.Text("未发现本机虚拟机。可新建 AVD，或在「管理实例」中手动填写名称和端口。").Style(muted)
			return
		}
		ui.Text("点击实例自动匹配 ADB 和端口。选择时不会启动模拟器。").Style(muted)
		ui.ScrollView().Style(s.MaxHeight(270), s.NoShrink(true), s.Gap(5), s.Padding(8), s.Background(tint), s.Radius(10)).Children(func() {
			for _, name := range names {
				a.avdNameButton(d, name, true)
			}
		})
		return
	}
	a.avdStatusList(d, names, status)
	ui.Text(func() string {
		if name := d.selected.Get(); name != "" {
			return "已选 · " + d.display(name)
		}
		return "选择一台虚拟机以管理应用和快捷方式"
	}).Style(caption, s.SingleLine(true))
	ui.Row().Style(s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
		ui.PrimaryButton(func() string {
			if snapshot := status.Get(); snapshot != nil && slices.ContainsFunc(snapshot.running, func(t device.AVDTarget) bool { return t.Name == d.selected.Get() }) {
				return "查看应用"
			}
			return "启动并查看应用"
		}).Style(smallButton).Disabled(func() bool {
			return a.noAction() || a.actions.AVDApps == nil || !slices.Contains(names, d.selected.Get())
		}).OnClick(func() {
			if d.fromPage {
				a.avdDetails(d, "pending")
			}
			a.readAVDApps(d)
		})
		if !play {
			ui.Button("使用此 AVD").Style(smallButton).Disabled(func() bool {
				return a.noAction() || a.actions.ResolveAVD == nil || !slices.Contains(names, d.selected.Get())
			}).OnClick(func() {
				if d.fromPage {
					a.avdDetails(d, "pending")
				}
				a.chooseAVD(d, d.selected.Peek())
			})
			ui.Button("绑定设置").Style(smallButton).Disabled(a.noAction).OnClick(func() { a.avdDetails(d, "bind") })
		}
	})
	ui.Text(func() string {
		if a.queueBlocked() {
			return "任务运行中可查看画面。点右侧锁形按钮可接管，接管不会暂停任务。"
		}
		return "「退出」会直接关闭该模拟器和其中的应用，请先保存进度。"
	}).Style(muted)
	if d.name != "" {
		ui.Divider()
		ui.Text("当前配置 · "+d.display(d.name)).Style(caption, s.SingleLine(true))
		ui.Row().Style(s.Wrap(true), s.Gap(8), s.NoShrink(true)).Children(func() {
			if !play {
				ui.Button("安装或更新游戏").Style(smallButton).Disabled(a.noAction).OnClick(func() { a.avdDetails(d, "game") })
			}
			ui.Button("解除绑定").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.avdEdit.Set(nil)
				a.ask("解除 AVD 绑定？", "将停止自动启动 "+d.display(d.name)+"，保留虚拟机、应用和数据。", "确认解除", func() {
					d.form.useADB()
					a.savePending()
				})
			})
		})
	}
}

func (a *desktop) avdBinding(d *avdDialog) {
	f := d.form
	name := ui.NewSignal(d.selected.Peek())
	addr := f.text["address"].Peek()
	adb := f.text["adb"].Peek()
	if apps := d.apps.Peek(); apps != nil && apps.Target.Name == name.Peek() {
		addr, adb = apps.Target.Address, apps.Target.ADB
	} else if _, ok := model.AVDPort(addr); !ok {
		addr = "emulator-5554"
	}
	address := ui.NewSignal(addr)
	adbPath := ui.NewSignal(adb)
	hidden := ui.NewSignal(f.flag["launch_hidden"].Peek())
	a.textOption(name, "AVD 名称", "填写实例 ID，重命名后仍使用原 ID")
	a.textOption(address, "AVD 序列号", "使用 emulator-5554 至 emulator-5682 之间的偶数端口。已启动的实例请填写实际序列号。")
	a.pathOption(adbPath, "ADB 可执行文件", "选择 SDK 的 platform-tools/adb")
	a.flag(hidden, "在后台启动模拟器")
	ui.Text("后台启动时不显示窗口、不抢焦点也不播放声音，可通过「查看游戏」打开独立画面。").Style(muted)
	ui.Text("保存将更新当前配置的连接地址，清空「启动应用」并关闭蓝叠自动全屏。").Style(muted)
	problem := func() string {
		if strings.TrimSpace(name.Get()) == "" {
			return "请选择或填写 AVD 名称"
		}
		if err := model.ValidateAVD(strings.TrimSpace(name.Get()), strings.TrimSpace(address.Get()), "", f.text["touch"].Get()); err != nil {
			return err.Error()
		}
		return ""
	}
	ui.Show(func() bool { return problem() != "" }, func() { ui.Text(problem).Style(muted, s.TextColor(s.Palette.Danger)) })
	ui.PrimaryButton("保存绑定").Disabled(func() bool { return a.noAction() || problem() != "" }).OnClick(func() {
		if a.composing != nil {
			return
		}
		f.useAVD(device.AVDTarget{Name: strings.TrimSpace(name.Peek()), Address: strings.TrimSpace(address.Peek()), ADB: strings.TrimSpace(adbPath.Peek())})
		f.flag["launch_hidden"].Set(hidden.Peek())
		a.avdEdit.Set(nil)
		a.savePending()
	})
}

func (a *desktop) readAVDApps(d *avdDialog) {
	list := a.actions.AVDApps
	name, adb := d.selected.Peek(), strings.TrimSpace(d.form.text["adb"].Peek())
	var result device.AVDApps
	d.reporting.Set(true)
	a.startThen("avd-apps", "正在连接 "+d.display(name)+"…", "已读取 "+d.display(name)+" 的应用", func(ctx context.Context, log func(string)) error {
		var err error
		result, err = list(ctx, name, adb, log)
		return err
	}, func() {
		if a.avdEdit.Peek() != d {
			return
		}
		d.apps.Set(&result)
		d.reporting.Set(false)
		d.page.Set("apps")
	})
}

func (a *desktop) avdApplications(d *avdDialog) {
	apps := d.apps.Peek()
	t := apps.Target
	ui.Text(d.display(t.Name)+" · "+t.Address).Style(caption, s.SingleLine(true))
	ui.Row().Style(s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
		if view := a.actions.ViewAVD; view != nil {
			ui.Button("打开模拟器画面").Style(smallButton).Disabled(a.picking.Get).OnClick(func() {
				if err := view(t, !a.busy()); err != nil {
					a.fail(err)
					d.reporting.Set(true)
				}
			})
		}
		if closeAVD := a.actions.CloseAVD; closeAVD != nil {
			ui.Button("关闭模拟器").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.avdEdit.Set(nil)
				a.ask("关闭模拟器？", "将关闭 "+d.display(t.Name)+"（"+t.Address+"）及其中运行的应用。请先保存进度。", "确认关闭", func() {
					if a.queueBlocked() {
						return
					}
					a.startThen("avd-close", "正在关闭 "+t.Name+"…", "已关闭 "+t.Name, func(ctx context.Context, log func(string)) error {
						return closeAVD(ctx, t, log)
					}, func() {
						if !d.fromPage {
							a.openAVDManager(d.profileID)
						}
					})
				})
			})
		}
		if d.form.text["touch"].Peek() != "MacPlayTools" {
			ui.Button("绑定设置").Style(smallButton).Disabled(a.noAction).OnClick(func() { d.page.Set("bind") })
		}
	})
	if len(apps.Packages) == 0 {
		ui.Text("未找到可启动的安卓应用。安装应用后请返回列表重新读取。").Style(muted)
		return
	}
	ui.Text("选择应用 · " + fmt.Sprint(len(apps.Packages))).Style(caption)
	selected := apps.Packages[0]
	for _, candidate := range apps.Packages {
		if device.AVDGameClient(candidate) == d.form.text["client"].Peek() {
			selected = candidate
			break
		}
	}
	pkg := ui.NewSignal(selected)
	ui.SelectNamed(pkg, apps.Packages, func(value string) string {
		if label := shortcutName(value); label != value {
			return label + " · " + value
		}
		return value
	}).Label("安卓应用包名").Style(input, s.Width(s.Fill), s.MinWidth(0)).Disabled(a.noAction)
	ui.Text("按包名列出可启动的应用。双击保存的 .app 会启动这台 AVD、打开应用并显示可操作的窗口。请保留 MaaMyGO 的安装位置。").Style(muted)
	ui.PrimaryButton("创建 Mac 快捷方式…").Disabled(func() bool { return a.noAction() || a.actions.AVDShortcut == nil }).OnClick(func() {
		chosen := pkg.Peek()
		a.pickPath("保存应用快捷方式", true, []string{"app"}, shortcutName(chosen)+" - "+shortcutAVDName(d, t.Name)+".app", "可修改快捷方式名称。请选择未占用的文件名。", func(path string) {
			if a.avdEdit.Peek() == d {
				a.saveAVDShortcut(d, chosen, path)
			}
		})
	})
}

func (a *desktop) saveAVDShortcut(d *avdDialog, pkg, path string) {
	create := a.actions.AVDShortcut
	apps := d.apps.Peek()
	if create == nil || a.noAction() || !slices.Contains(apps.Packages, pkg) {
		return
	}
	target := apps.Target
	d.reporting.Set(true)
	a.start("avd-shortcut", "正在创建快捷方式…", "已保存 · "+path, func(ctx context.Context, log func(string)) error {
		return create(ctx, target, pkg, path, log)
	})
}

func shortcutName(pkg string) string {
	if client := device.AVDGameClient(pkg); client != "" {
		return "明日方舟 " + gameClientName(client)
	}
	switch pkg {
	case "com.android.settings":
		return "设置"
	case "com.android.chrome":
		return "Chrome"
	case "com.android.vending":
		return "Google Play"
	}
	return pkg
}
