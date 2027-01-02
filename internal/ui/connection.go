package ui

import (
	"context"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/model"
)

func (a *desktop) androidConnection(f *profileForm, id string, bound func() bool) {
	pick := func() { a.openAVDDialog(id, "pick") }
	ui.Column().Style(s.NoShrink(true), s.Gap(7)).Children(func() {
		ui.Text("连接方式").Style(caption)
		ui.Row().Label("连接方式").Style(s.Wrap(true), s.Gap(6)).Children(func() {
			ui.Button("ADB 调试").Style(chip).Checked(func() bool { return !bound() }).Disabled(a.queueBlocked).OnClick(f.useADB)
			ui.Button("内置 AVD").Style(chip).Checked(bound).Disabled(a.noAction).OnClick(pick)
			ui.Button("AVD 管理").Label("打开 AVD 管理").Style(smallButton).Disabled(a.picking.Get).OnClick(func() { a.openAVDManager(id) })
		})
	})
	ui.Show(bound, func() {
		ui.Column().Style(s.NoShrink(true), s.Gap(6), s.Background(tint), s.Radius(10), s.Padding(12)).Children(func() {
			ui.Row().Style(s.Gap(8)).Children(func() {
				// Refresh the display name after the manager closes even if
				// the selected registration ID is unchanged.
				ui.DynamicOn(a.avdEdit.Get, func(*avdDialog) {
					ui.DynamicOn(f.text["avd_name"].Get, func(id string) {
						ui.Text(device.LocalAVDInfo(id).DisplayName).Tooltip("实例 ID · "+id).Style(caption, flex, s.SingleLine(true))
					})
				})
				ui.Button("选择 AVD").Style(smallButton).Disabled(a.noAction).OnClick(pick)
			})
			ui.Text(f.text["address"].Get).Style(muted, s.SingleLine(true))
		})
	}, func() {
		a.textOption(f.text["address"], "连接地址或设备序列号", "使用模拟器显示的调试地址，例如 127.0.0.1:5555。")
		a.pathOption(f.text["adb"], "ADB 可执行文件", "/opt/homebrew/bin/adb")
	})
	ui.Row().Style(s.Gap(10), s.NoShrink(true)).Children(func() {
		a.action("检测 ADB", "detect-adb")
		ui.Text("检测前会保存设置，结果显示在最近输出中。").Style(muted, flex)
	})
}

// The active fields remain the single source of truth for workers and existing
// profiles. Switching between two AVDs must not overwrite the manual setup.
func (f *profileForm) useAVD(t device.AVDTarget) {
	if f.text["avd_name"].Peek() == "" {
		f.debug.Set(model.ADBDebug{
			Address: f.text["address"].Peek(), ADB: f.text["adb"].Peek(), Launch: f.text["launch"].Peek(),
			Hidden: f.flag["launch_hidden"].Peek(), Fullscreen: f.flag["bluestacks_fullscreen"].Peek(),
		})
	}
	f.text["avd_name"].Set(t.Name)
	f.text["address"].Set(t.Address)
	f.text["adb"].Set(t.ADB)
	f.text["launch"].Set("")
	f.flag["bluestacks_fullscreen"].Set(false)
}

func (f *profileForm) useADB() {
	if f.text["avd_name"].Peek() == "" {
		return
	}
	f.text["avd_name"].Set("")
	// A profile bound by an older client can still use its current ADB serial.
	if old := f.debug.Peek(); old != (model.ADBDebug{}) {
		f.text["address"].Set(old.Address)
		f.text["adb"].Set(old.ADB)
		f.text["launch"].Set(old.Launch)
		f.flag["launch_hidden"].Set(old.Hidden)
		f.flag["bluestacks_fullscreen"].Set(old.Fullscreen)
		f.debug.Set(model.ADBDebug{})
	}
}

func (a *desktop) chooseAVD(d *avdDialog, name string) {
	resolve := a.actions.ResolveAVD
	if resolve == nil || a.noAction() || a.composing != nil {
		return
	}
	adb := strings.TrimSpace(d.form.text["adb"].Peek())
	var target device.AVDTarget
	d.reporting.Set(true)
	a.startThen("resolve-avd", "正在匹配实例 "+name+"…", "已选择 "+name+"，保存后生效", func(ctx context.Context, log func(string)) error {
		var err error
		target, err = resolve(ctx, name, adb, log)
		return err
	}, func() {
		if a.avdEdit.Peek() != d {
			return
		}
		d.form.useAVD(target)
		a.avdEdit.Set(nil)
	})
}
