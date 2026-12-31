package ui

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/workbench"
)

type avdDialog struct {
	profileID string
	name      string
	apk       *ui.Signal[string]
}

func (a *desktop) openAVDViewer(profileID string, control bool) {
	if a.actions.OpenViewer == nil {
		return
	}
	if !a.busy() && a.doc.Peek().changed() {
		if !a.savePending() {
			return
		}
	}
	if err := a.actions.OpenViewer(profileID, control); err != nil {
		a.fail(err)
	}
}

func (a *desktop) avdButton(f *profileForm) {
	ui.Button(func() string {
		if strings.TrimSpace(f.text["avd_name"].Get()) != "" {
			return "安装或更新游戏"
		}
		return "一键安装 AVD"
	}).Style(smallButton).Disabled(a.noAction).OnClick(func() {
		id := ""
		if q := a.doc.Peek().queue(); q != nil {
			id = q.profile.ID
		}
		a.avdEdit.Set(&avdDialog{profileID: id, name: strings.TrimSpace(f.text["avd_name"].Peek()), apk: ui.NewSignal("")})
	})
}

func (a *desktop) avdViewerButton(f *profileForm) {
	ui.Show(func() bool { return strings.TrimSpace(f.text["avd_name"].Get()) != "" && a.actions.OpenViewer != nil }, func() {
		ui.Button("查看游戏").Style(smallButton).OnClick(func() {
			id := ""
			if q := a.doc.Peek().queue(); q != nil {
				id = q.profile.ID
			}
			a.openAVDViewer(id, false)
		})
	})
}

func (a *desktop) avdDialog(d *avdDialog, panel ui.Element) {
	setup := d.name == ""
	action, confirm := "install-apk", "首次安装"
	panel.Label("Android 模拟器").Style(dialogWidth(470), s.Gap(14))
	if setup {
		action, confirm = "setup-avd", "同意协议并安装"
		ui.Text("安装 Android 模拟器").Style(title)
		ui.Text("从 Google 下载缺少的模拟器、ADB 和 Android 15 ARM64 镜像（约 1.2 GB）。创建并启动 4 核、4 GB 内存的虚拟机，成功后切换当前配置的设备。").Style(muted)
		ui.Button("查看 Android SDK 许可协议").Style(smallButton).OnClick(func() {
			if err := mygo.Shell.OpenExternal("https://developer.android.com/studio/terms"); err != nil {
				a.fail(err)
			}
		})
	} else {
		ui.Text("安装或更新游戏").Style(title)
		ui.Text("目标 AVD · "+d.name).Style(caption, s.SingleLine(true))
		ui.Text("游戏已自行下载更新包时，可在模拟器中确认安装。若 Android 提示需要授权，可打开游戏的安装权限设置。").Style(muted)
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Button("游戏内更新设置…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.avdEdit.Set(nil)
				a.ask("打开 Android 安装权限设置？", "将在 "+d.name+" 中打开当前区服游戏的设置页。请通过游戏窗口手动操作，仅在信任来源时允许安装。客户端不会修改权限。", "打开设置", func() { a.perform("apk-settings", "") })
			})
			if a.actions.OpenViewer != nil {
				ui.Button("查看游戏窗口").Style(smallButton).OnClick(func() {
					a.avdEdit.Set(nil)
					a.openAVDViewer(d.profileID, false)
				})
			}
		})
		ui.Column().Style(s.Background(tint), s.Radius(9), s.Padding(12), s.Gap(8)).Children(func() {
			hasIcon := a.actions.HasAVDIcon != nil && d.profileID != "" && a.actions.HasAVDIcon(d.profileID)
			ui.Text("游戏窗口 Dock 图标").Style(caption)
			if hasIcon {
				ui.Text("已设置自定义图标，打开「查看游戏」独立窗口时会在程序坞显示该图标。").Style(muted)
			} else {
				ui.Text("使用默认图标。安装或更新 APK 时会自动提取游戏图标，也可手动提取或选择本地图标。").Style(muted)
			}
			ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Button("从已安装游戏提取图标").Style(smallButton).Disabled(a.noAction).OnClick(func() {
					a.avdEdit.Set(nil)
					a.perform("avd-icon-extract", "")
				})
				ui.Button("选择本地图标…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
					a.pickFile("选择游戏窗口图标", false, []string{"png", "jpg", "jpeg", "webp", "icns"}, func(path string) {
						a.avdEdit.Set(nil)
						a.perform("avd-icon-file", path)
					})
				})
				if hasIcon {
					ui.Button("恢复默认").Style(smallButton).Disabled(a.noAction).OnClick(func() {
						a.avdEdit.Set(nil)
						a.perform("avd-icon-clear", "")
					})
				}
			})
		})
		ui.Text("本地 APK").Style(caption)
		ui.Text("首次安装不会覆盖已有应用。更新时会检查区服、签名和版本，确认后才会安装。").Style(muted)
	}
	ui.Column().Style(s.Background(tint), s.Radius(9), s.Padding(12), s.Gap(9)).Children(func() {
		ui.Text(func() string {
			if file := d.apk.Get(); file != "" {
				return filepath.Base(file)
			}
			if setup {
				return "可选，留空只安装模拟器"
			}
			return "请选择本地单文件 APK"
		}).Style(caption, s.SingleLine(true))
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Button("选择游戏 APK…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.pickFile("选择游戏 APK", false, []string{"apk"}, func(path string) { d.apk.Set(path) })
			})
			ui.Show(func() bool { return d.apk.Get() != "" }, func() {
				ui.Button("移除选择").Style(smallButton).Disabled(a.noAction).OnClick(func() { d.apk.Set("") })
			})
		})
	})
	ui.Text("请自行选择可信来源的 APK。客户端不会下载游戏、代为登录或保存安装包路径。").Style(muted)
	ui.Row().Style(s.Justify(s.End), s.Gap(8), s.Wrap(true)).Children(func() {
		ui.Button("取消").Disabled(func() bool { return a.picking.Get() }).OnClick(func() { a.avdEdit.Set(nil) })
		if !setup {
			ui.Button("更新游戏 APK…").Disabled(func() bool { return a.noAction() || a.actions.CheckAPK == nil || d.apk.Get() == "" }).OnClick(func() {
				a.avdEdit.Set(nil)
				a.checkAPK(d.apk.Peek())
			})
		}
		ui.PrimaryButton(confirm).Disabled(func() bool { return a.noAction() || !setup && d.apk.Get() == "" }).OnClick(func() {
			a.avdEdit.Set(nil)
			a.perform(action, d.apk.Peek())
		})
	})
}

func (a *desktop) checkAPK(path string) {
	check := a.actions.CheckAPK
	if check == nil || a.composing != nil || a.queueBlocked() || !a.savePending() {
		return
	}
	var update workbench.APKUpdate
	a.startThen("check-apk", "正在检查游戏 APK…", "游戏 APK 检查通过", func(ctx context.Context, log func(string)) error {
		var err error
		update, err = check(ctx, path, log)
		return err
	}, func() {
		a.ask("确认更新游戏 APK？", update.Summary, "确认更新", func() {
			if !a.queueBlocked() {
				a.start("update-apk", "正在更新游戏 APK…", "更新游戏 APK 完成", update.Apply)
			}
		})
	})
}
