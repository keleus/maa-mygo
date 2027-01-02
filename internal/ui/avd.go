package ui

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

type avdDialog struct {
	fromPage, stopped            bool
	info                         map[string]device.AVDInfo
	renameID                     string
	profileID                    string
	name                         string
	form                         *profileForm
	page, apk, newName, selected *ui.Signal[string]
	reporting                    *ui.Signal[bool]
	bind, hidden                 *ui.Signal[bool]
	apps                         *ui.Signal[*device.AVDApps]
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

func (a *desktop) openAVDManager(id string) { a.openAVDDialog(id, "list") }

func (a *desktop) openAVDDialog(id, page string) {
	f := a.doc.Peek().settings.profiles[id]
	if f == nil {
		return
	}
	a.avdEdit.Set(newAVDDialog(id, f, page))
}

func newAVDDialog(id string, f *profileForm, page string) *avdDialog {
	name := strings.TrimSpace(f.text["avd_name"].Peek())
	return &avdDialog{profileID: id, form: f, name: name, page: ui.NewSignal(page), selected: ui.NewSignal(name), reporting: ui.NewSignal(false), apk: ui.NewSignal(""),
		newName: ui.NewSignal("MaaMyGO_" + model.NewID()[:8]), bind: ui.NewSignal(name == "" && f.text["touch"].Peek() != "MacPlayTools"),
		hidden: ui.NewSignal(f.flag["launch_hidden"].Peek()), apps: ui.NewSignal[*device.AVDApps](nil)}
}

func (a *desktop) avdDetails(d *avdDialog, page string) {
	d.page.Set(page)
	if d.fromPage {
		a.avdEdit.Set(d)
	}
}

func (a *desktop) avdDialog(d *avdDialog, panel ui.Element) {
	panel.Label("AVD 管理").Style(dialogWidth(550), s.MaxHeight(s.Percent(96)), s.Padding(18), s.Gap(14))
	ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
		ui.Text(func() string {
			if d.page.Get() == "display" {
				return "显示与图标"
			}
			if d.page.Get() == "rename" {
				return "重命名 AVD"
			}
			if d.page.Get() == "pick" {
				return "选择 AVD"
			}
			return "AVD 管理"
		}).Style(title)
		ui.Spacer()
		ui.Show(func() bool { return !d.fromPage && d.page.Get() != "list" }, func() {
			ui.Button(func() string {
				if d.page.Get() == "pick" {
					return "管理实例"
				}
				return "返回列表"
			}).Style(smallButton).Disabled(a.noAction).OnClick(func() { d.apk.Set(""); d.reporting.Set(false); d.page.Set("list") })
		})
		ui.Button(func() string {
			if d.page.Get() == "list" || d.page.Get() == "apps" || d.page.Get() == "display" {
				return "关闭"
			}
			return "取消"
		}).Style(smallButton).Disabled(func() bool { return a.picking.Get() }).OnClick(func() {
			if job := a.job.Peek(); job != nil && (job.action == "resolve-avd" || d.page.Peek() == "pending" && job.action == "avd-apps") {
				a.stop()
			}
			a.avdEdit.Set(nil)
		})
	})
	ui.DynamicOn(d.page.Get, func(page string) {
		ui.ScrollView().Style(s.MaxHeight(490), s.MinHeight(0), s.Gap(13)).Children(func() {
			switch page {
			case "display":
				a.avdDisplaySettings(d)
			case "rename":
				a.avdRename(d)
			case "pending":
				ui.Text(d.selected.Get).Style(caption, s.SingleLine(true))
			case "list", "pick":
				a.avdList(d, page == "pick", func() { a.openAVDDialog(d.profileID, page) })
			case "bind":
				a.avdBinding(d)
			case "apps":
				a.avdApplications(d)
			case "new", "game":
				a.avdInstall(d, page == "new")
			}
		})
	})
	ui.Show(d.reporting.Get, func() {
		ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
			ui.Text(func() string { return a.status.Get().text }).Style(muted, flex)
			ui.Show(func() bool { return a.job.Get() != nil }, func() { ui.Button("停止").Style(smallButton).Disabled(a.stopping.Get).OnClick(a.stop) })
		})
	})
}

func (a *desktop) avdInstall(d *avdDialog, setup bool) {
	confirm := "首次安装"
	var nameProblem func() string
	googlePlay := ui.NewSignal(false)
	mode := ui.NewSignal(a.defaultAVDMode())
	if setup {
		confirm = "同意协议并安装"
		ui.Row().Style(s.Wrap(true), s.Gap(10), s.NoShrink(true)).Children(func() {
			ui.Column().Style(flex, s.MinWidth(170)).Children(func() { a.textOption(d.newName, "新 AVD 名称", "") })
			a.choices(mode, "显示模式", avdModes...)
		})
		names, _ := device.LocalAVDs()
		nameProblem = func() string {
			name := strings.TrimSpace(d.newName.Get())
			if !model.ValidAVDName(name) {
				return "请用字母、数字或下划线开头，名称中可包含点和连字符。"
			}
			if slices.Contains(names, name) {
				return "已存在同名虚拟机，请更换名称。"
			}
			return ""
		}
		ui.Show(func() bool { return nameProblem() != "" }, func() { ui.Text(nameProblem).Style(muted, s.TextColor(s.Palette.Danger)) })
		a.flag(googlePlay, "包含 Google Play 商店和服务")
		ui.Text(func() string {
			if googlePlay.Get() {
				return "Android 15 ARM64 · Google Play 版 · 4 核 / 4 GB。首次下载约 2.2 GB，不会更换已有实例的镜像。"
			}
			return "Android 15 ARM64 · AOSP 版 · 4 核 / 4 GB。首次下载约 1.2 GB，不含 Google 商店和服务。"
		}).Style(muted)
		if d.form.text["touch"].Peek() != "MacPlayTools" {
			a.flag(d.bind, "创建后绑定到当前配置")
		}
		a.flag(d.hidden, "在后台启动模拟器")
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
		if !setup {
			ui.Button("更新游戏 APK…").Disabled(func() bool { return a.noAction() || a.actions.CheckAPK == nil || d.apk.Get() == "" }).OnClick(func() {
				a.avdEdit.Set(nil)
				a.checkAPK(d.apk.Peek())
			})
		}
		ui.PrimaryButton(confirm).Disabled(func() bool {
			if setup {
				return a.noAction() || a.actions.CreateAVD == nil || nameProblem() != ""
			}
			return a.noAction() || d.apk.Get() == ""
		}).OnClick(func() {
			if !setup {
				a.avdEdit.Set(nil)
				a.perform("install-apk", d.apk.Peek())
				return
			}
			req := device.AVDSetup{Name: strings.TrimSpace(d.newName.Peek()), APK: d.apk.Peek(), Bind: d.bind.Peek(), Hidden: d.hidden.Peek(), GooglePlay: googlePlay.Peek(), Mode: mode.Peek()}
			a.avdEdit.Set(nil)
			if !a.savePending() {
				return
			}
			create := a.actions.CreateAVD
			a.startThen("setup-avd", "正在创建 AVD…", "已创建 "+req.Name, func(ctx context.Context, log func(string)) error {
				return create(ctx, req, log)
			}, func() {
				if d.fromPage {
					d.selected.Set(req.Name)
					return
				}
				a.openAVDManager(d.profileID)
				if current := a.avdEdit.Peek(); current != nil {
					current.selected.Set(req.Name)
				}
			})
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
