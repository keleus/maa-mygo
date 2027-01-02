package ui

import (
	"fmt"
	"os"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/assets"
)

type page int

const (
	queuePage page = iota
	executionPage
	battlePage
	resultsPage
	timersPage
	historyPage
	devicePage
	avdPage
	preferencesPage
	updatesPage
)

var pages = []struct {
	id       page
	label    string
	key      ui.Key
	shortcut string
}{
	{queuePage, "任务队列", ui.Key1, "1"},
	{executionPage, "任务执行", ui.Key8, "8"},
	{battlePage, "自动战斗", ui.Key5, "5"},
	{timersPage, "定时计划", ui.Key2, "2"},
	{historyPage, "运行记录", ui.Key3, "3"},
	{resultsPage, "识别结果", ui.Key6, "6"},
	{devicePage, "设备连接", ui.Key7, "7"},
	{avdPage, "AVD 管理", ui.Key9, "9"},
	{preferencesPage, "配置与偏好", ui.KeyComma, ","},
	{updatesPage, "更新中心", ui.Key4, "4"},
}

func (a *desktop) setResident(resident bool) {
	if a.resident == resident {
		return
	}
	a.resident = resident
	if mygo.App.ActivationPolicy() == mygo.ActivationPolicyProhibited {
		return
	}
	if resident {
		mygo.App.Dock.Hide()
	} else {
		mygo.App.Dock.Show()
	}
}

func (a *desktop) showWindow() {
	if os.Getenv("MAA_MAC_TEST") == "1" {
		return
	}
	a.setResident(false)
	if a.win == nil {
		a.readStatus()
		if a.refreshing && a.actions.Refresh != nil {
			a.doc.Set(load(a.actions.Refresh()))
			a.refreshing = false
		}
		a.open()
		return
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	a.win.Show()
}

func (a *desktop) shortcutActions() {
	ui.Shortcut(ui.Cmd, ui.KeyS, func() { a.save() })
	ui.Shortcut(ui.Cmd, ui.KeyPeriod, a.stop)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyR, func() { a.activeRun(false) })
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyK, func() { a.activeRun(true) })
	ui.Shortcut(ui.Cmd, ui.KeyN, func() { a.editProfile("new") })
	for _, p := range pages {
		ui.Shortcut(ui.Cmd, p.key, func() { a.page.Set(p.id) })
	}
}

func (a *desktop) menuItem(label, key string, fn func()) *mygo.MenuItem {
	return &mygo.MenuItem{Label: label, Accelerator: key, Click: func(*mygo.MenuItem, *mygo.Window) {
		a.showWindow()
		dispatch := func() {
			if a.post != nil {
				a.post(func() {
					if !a.modal() {
						fn()
					}
				})
			}
		}
		if a.win != nil && a.post == nil {
			a.win.OnReadyToShow(dispatch)
		} else {
			dispatch()
		}
	}}
}

func (a *desktop) installMenus() {
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		a.quitting = true
		if a.win == nil && !e.SessionEnding {
			a.readStatus()
			if a.busy() {
				a.showWindow()
			} // Reuse the normal stop confirmation.
		}
	})
	mygo.App.OnQuitCanceled(func() { a.quitting = false })
	mygo.App.OnActivate(func(visible bool) {
		if !visible && !a.quitting {
			a.showWindow()
		}
	})
	var windows []*mygo.MenuItem
	for _, p := range pages {
		windows = append(windows, a.menuItem(p.label, "CmdOrCtrl+"+p.shortcut, func() { a.page.Set(p.id) }))
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: appName, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout, Label: "关于 " + appName}, mygo.Separator(),
			{Role: mygo.RoleHide, Label: "隐藏 " + appName}, {Role: mygo.RoleHideOthers, Label: "隐藏其他应用"},
			mygo.Separator(), {Role: mygo.RoleQuit, Label: "退出 " + appName},
		}},
		{Label: "任务", Submenu: []*mygo.MenuItem{
			a.menuItem("新建配置…", "CmdOrCtrl+N", func() { a.editProfile("new") }),
			a.menuItem("保存更改", "CmdOrCtrl+S", func() { a.save() }), mygo.Separator(),
			a.menuItem("验证当前队列或作业", "CmdOrCtrl+Shift+K", func() { a.activeRun(true) }),
			a.menuItem("运行当前队列或作业", "CmdOrCtrl+Shift+R", func() { a.activeRun(false) }),
			a.menuItem("停止", "CmdOrCtrl+.", a.stop),
		}},
		{Role: mygo.RoleEditMenu, Label: "编辑"},
		{Label: "前往", Submenu: windows},
		{Role: mygo.RoleWindowMenu, Label: "窗口"},
	}))
}

func trayOptions(busy bool) mygo.TrayOptions {
	opts := mygo.TrayOptions{
		ID: "maa-mygo", Icon: assets.TrayIdle, IconIsTemplate: true, ToolTip: appName,
	}
	if busy {
		opts.Icon = assets.TrayBusy
		opts.ToolTip = appName + "，运行中"
	}
	return opts
}

// The tray continues receiving service events after the window is released.
func (a *desktop) syncTrayIcon() {
	if a.tray == nil {
		return
	}
	a.updateTrayIcon(a.busy(), mygo.Theme.Preferences().ReduceMotion)
}

func (a *desktop) updateTrayIcon(busy, reduceMotion bool) {
	animate := busy && !reduceMotion
	if busy == a.trayBusy && animate == (a.animation != nil) {
		return
	}
	a.stopTrayAnimation()
	opts := trayOptions(busy)
	if animate {
		opts.Icon = assets.TrayFrames()[0]
	}
	if err := a.tray.SetIcon(opts.Icon, opts.IconIsTemplate); err != nil {
		a.fail(fmt.Errorf("无法更新菜单栏图标 · %w", err))
		return
	}
	a.tray.SetToolTip(opts.ToolTip)
	a.tray.SetAccessibilityLabel(opts.ToolTip)
	a.trayBusy = busy
	if animate {
		a.startTrayAnimation()
	}
}

type trayAnimation struct {
	timer *time.Timer
	frame int
}

func (a *desktop) startTrayAnimation() {
	const interval = 150 * time.Millisecond
	frames := assets.TrayFrames()
	anim := &trayAnimation{}
	a.animation = anim
	// Only schedule another frame after the main thread has drawn this one.
	// A stopped timer may already have queued its callback on the main thread.
	anim.timer = time.AfterFunc(interval, func() {
		mygo.RunOnMain(func() {
			if a.animation != anim {
				return
			}
			anim.frame = (anim.frame + 1) % len(frames)
			if err := a.tray.SetIcon(frames[anim.frame], true); err != nil {
				a.stopTrayAnimation()
				a.fail(fmt.Errorf("无法更新菜单栏图标 · %w", err))
				return
			}
			anim.timer.Reset(interval)
		})
	})
}

func (a *desktop) stopTrayAnimation() {
	if a.animation != nil {
		a.animation.timer.Stop()
		a.animation = nil
	}
}

func (a *desktop) syncTray() {
	if a.win == nil || os.Getenv("MAA_MAC_TEST") == "1" {
		return
	}
	settings := a.doc.Peek().base.Settings
	if settings == nil || !settings.MenuBar {
		if a.tray != nil {
			a.stopTrayAnimation()
			a.tray.Destroy()
			a.unpin()
			a.unpin = nil
			a.tray = nil
			if a.resident {
				a.showWindow()
			}
		}
		return
	}
	if a.tray != nil {
		return
	}
	opts := trayOptions(false)
	opts.Menu = a.trayMenu()
	tray, err := mygo.NewTray(opts)
	if err != nil {
		a.fail(fmt.Errorf("无法创建菜单栏图标，关窗将退出 · %w", err))
		return
	}
	tray.SetAccessibilityLabel(opts.ToolTip)
	a.tray, a.trayBusy = tray, false
	a.syncTrayIcon()
	a.unpin = mygo.App.OnWindowAllClosed(func() {})
	tray.OnMenuWillOpen(func() { tray.SetMenu(a.trayMenu()) })
}

func (a *desktop) trayMenu() *mygo.Menu {
	state := a.live.Peek()
	if a.actions.Status != nil {
		state = a.actions.Status()
	}
	label := "空闲"
	if state.Busy || a.job.Peek() != nil {
		label = state.Title
		if label == "" {
			label = "正在运行"
		}
	}
	items := []*mygo.MenuItem{
		{Label: "打开 " + appName, Click: func(*mygo.MenuItem, *mygo.Window) { a.showWindow() }},
		{Label: label, Disabled: true},
	}
	if state.Next != "" {
		items = append(items, &mygo.MenuItem{Label: state.Next, Disabled: true})
	}
	if state.Busy || a.job.Peek() != nil {
		items = append(items, a.menuItem("停止当前操作", "", a.stop))
	} else {
		items = append(items, a.menuItem("运行当前队列", "", func() { a.runQueue("run", "") }))
	}
	if a.actions.OpenViewer != nil {
		if s := a.doc.Peek().base.Settings; s != nil && s.Selected >= 0 && s.Selected < len(s.Profiles) {
			p := s.Profiles[s.Selected]
			if name, _ := p.Device["avd_name"].(string); name != "" {
				id := p.ID
				items = append(items, &mygo.MenuItem{
					Label: "查看游戏画面 · " + name,
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if err := a.actions.OpenViewer(id, false); err != nil {
							a.showWindow()
							a.fail(err)
						}
					},
				})
			}
		}
	}
	for _, p := range pages {
		if p.id == executionPage || p.id == historyPage || p.id == timersPage || p.id == updatesPage {
			items = append(items, a.menuItem(p.label, "", func() { a.page.Set(p.id) }))
		}
	}
	return mygo.NewMenu(append(items, mygo.Separator(), &mygo.MenuItem{
		Label: "退出 " + appName, Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() },
	}))
}

type question struct {
	title, description, confirm string
	apply                       func()
}

func (a *desktop) ask(title, description, confirm string, apply func()) {
	a.question.Set(&question{title, description, confirm, apply})
}

func (a *desktop) dialogs() {
	ui.AlertDialog(a.confirmDiscard, "放弃全部未保存的更改？", "所有配置都将恢复到上次保存的状态。",
		ui.AlertButton{Label: "继续编辑"},
		ui.AlertButton{Label: "放弃更改", Destructive: true, OnClick: a.discard})
	ui.AlertDialog(a.confirmClose, "要保存更改再关闭吗？", "关闭后会丢失尚未保存的任务和设置。",
		ui.AlertButton{Label: "放弃并关闭", Destructive: true, OnClick: func() { a.discard(); a.finishClose() }},
		ui.AlertButton{Label: "继续编辑"},
		ui.AlertButton{Label: "保存并关闭", OnClick: func() {
			if a.save() {
				a.finishClose()
			}
		}})
	ui.AlertDialog(a.confirmStop, "当前操作还在进行", "退出会中断当前操作，并停止后续定时计划，直到你再次打开应用。",
		ui.AlertButton{Label: "继续运行"},
		ui.AlertButton{Label: "停止并退出", Destructive: true, OnClick: func() {
			if !a.busy() {
				a.finishClose()
				return
			}
			a.closeAfterStop = true
			a.stop()
		}})
	ui.DialogFor(a.question, func(q *question, panel ui.Element) {
		panel.Label(q.title).Style(dialogWidth(420), s.Gap(16))
		ui.Text(q.title).Style(title)
		ui.Text(q.description).Style(s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Justify(s.End), s.Gap(10)).Children(func() {
			ui.Button("取消").OnClick(func() { a.question.Set(nil) })
			ui.Button(q.confirm).Style(s.TextColor(s.Palette.Danger)).OnClick(func() { a.question.Set(nil); q.apply() })
		})
	})
	ui.DialogFor(a.avdEdit, a.avdDialog)
	ui.DialogFor(a.profileEdit, a.profileDialog)
	ui.DialogFor(a.timerEdit, a.timerDialog)
	ui.DialogFor(a.targetEdit, a.targetDialog)
	ui.DialogFor(a.stageValue, a.stageDialog)
	ui.DialogFor(a.shiftPicker, a.shiftLibraryDialog)
	ui.DialogFor(a.shiftEdit, a.shiftTimeDialog)
	ui.DialogFor(a.resultDetail, a.resultDialog)
	ui.Dialog(a.builtins, a.builtinDialog)
}
