package ui

import (
	"context"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
)

var avdModes = []choice{{device.AVDTablet, "横屏平板"}, {device.AVDPhone, "竖屏手机"}}

func (a *desktop) defaultAVDMode() string {
	if read := a.actions.DefaultAVDMode; read != nil && read() == device.AVDPhone {
		return device.AVDPhone
	}
	return device.AVDTablet
}

func (a *desktop) avdDefaultMenu() {
	save := a.actions.SetDefaultAVDMode
	if save == nil {
		return
	}
	ui.MenuButton("默认模式", func(m *ui.Menu) {
		current := a.defaultAVDMode()
		for _, mode := range avdModes {
			m.Item(mode.name).Checked(current == mode.value).OnClick(func() {
				if err := save(mode.value); err != nil {
					a.fail(err)
					return
				}
				a.status.Set(message{text: "新建 AVD 默认使用" + mode.name})
			})
		}
	}).Style(smallButton).Tooltip("新建 AVD 的默认显示模式").Disabled(a.noAction)
}

func (a *desktop) avdIcon(id string, side int) {
	if read := a.actions.AVDInstanceIcon; read != nil {
		if data := read(id); len(data) > 0 {
			if img, err := ui.DecodeBitmap(data); err == nil {
				ui.Image(img).Fit(ui.Contain).Style(s.Width(side), s.Height(side), s.Radius(9))
				return
			}
		}
	}
	ui.Box().Style(s.Width(side), s.Height(side), s.Background(soft), s.TextColor(ink), s.Radius(10), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
		ui.Icon(pageSymbols[avdPage]).Style(s.Width(24), s.Height(24))
	})
}

func (a *desktop) avdDisplaySettings(d *avdDialog) {
	id := d.selected.Peek()
	info := d.info[id]
	adb := strings.TrimSpace(d.form.text["adb"].Peek())
	revision := ui.NewSignal(0)
	updateIcon := func(path string) {
		if a.avdEdit.Peek() != d || a.noAction() {
			return
		}
		save := a.actions.SetAVDInstanceIcon
		d.reporting.Set(true)
		a.startThen("avd-instance-icon", "正在更新图标…", "已更新 AVD 图标", func(ctx context.Context, log func(string)) error {
			return save(ctx, id, path, log)
		}, func() {
			if a.avdEdit.Peek() == d {
				revision.Set(revision.Peek() + 1)
			}
		})
	}
	ui.DynamicOn(revision.Get, func(int) {
		ui.Row().Style(s.Gap(12), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			a.avdIcon(id, 54)
			ui.Column().Style(flex, s.Basis(0), s.Gap(5)).Children(func() {
				ui.Text(d.display(id)).Style(caption, s.SingleLine(true))
				ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
					if a.actions.SetAVDInstanceIcon != nil {
						ui.Button("更换图标…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
							a.pickFile("选择 AVD 启动图标", false, []string{"png", "jpg", "jpeg", "webp", "icns"}, updateIcon)
						})
						if read := a.actions.AVDInstanceIcon; read != nil && len(read(id)) > 0 {
							ui.Button("恢复默认图标").Style(smallButton).Disabled(a.noAction).OnClick(func() { updateIcon("") })
						}
					}
				})
			})
		})
	})
	ui.Text("图标用于管理列表、独立窗口的程序坞和新建的 AVD 快捷方式。").Style(muted)
	if create := a.actions.AVDLauncher; create != nil {
		ui.Button("创建 AVD 快捷方式…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
			a.pickPath("保存 AVD 快捷方式", true, []string{"app"}, shortcutAVDName(d, id)+".app", "双击打开这台模拟器。请选择未占用的文件名。", func(path string) {
				if a.avdEdit.Peek() != d || a.noAction() {
					return
				}
				d.reporting.Set(true)
				a.start("avd-launcher", "正在创建快捷方式…", "已保存 · "+path, func(ctx context.Context, log func(string)) error { return create(ctx, id, adb, path, log) })
			})
		})
	}
	ui.Divider()
	mode := ui.NewSignal(info.Mode)
	current := "当前显示"
	if info.Width > 0 && info.Height > 0 {
		current += fmt.Sprintf(" · %d × %d", info.Width, info.Height)
	}
	if info.Density > 0 {
		current += fmt.Sprintf(" · %d dpi", info.Density)
	}
	choiceButtons(mode, current, func() bool { return !d.stopped || a.noAction() }, avdModes...)
	if !d.stopped {
		ui.Text("请先在列表退出该模拟器，确认已停止后再切换显示模式。").Style(muted)
		return
	}
	ui.Text(func() string {
		switch mode.Get() {
		case device.AVDTablet:
			return "平板 · 1280 × 720 · 160 dpi。支持平板布局的应用可显示更多内容。"
		case device.AVDPhone:
			return "手机 · 720 × 1280 · 240 dpi。打开横屏游戏时窗口会跟随旋转。"
		}
		return "此实例使用自定义屏幕参数。应用预设将替换原有分辨率、密度和初始方向。"
	}).Style(muted)
	ui.PrimaryButton("应用显示模式").Disabled(func() bool {
		return a.noAction() || a.actions.SetAVDMode == nil || mode.Get() == "" || mode.Get() == info.Mode
	}).OnClick(func() {
		chosen := mode.Peek()
		save := a.actions.SetAVDMode
		d.reporting.Set(true)
		a.startThen("avd-mode", "正在检查模拟器状态…", "显示模式已保存，下次启动生效", func(ctx context.Context, log func(string)) error { return save(ctx, id, adb, chosen, log) }, func() {
			if a.avdEdit.Peek() != d {
				return
			}
			if d.fromPage {
				a.avdEdit.Set(nil)
			} else {
				d.reporting.Set(false)
				d.page.Set("list")
			}
		})
	})
}
