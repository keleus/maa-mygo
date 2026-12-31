package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func settingsPanel(name string, controls, body func()) {
	// pageContent rebuilds at compactWidth and owns scrolling in compact mode.
	compact := ui.Current().Size().Peek().Width < compactWidth
	box := ui.Column().Style(panel)
	if compact {
		box.Style(s.NoShrink(true))
	} else {
		box.Style(flex, s.Basis(0))
	}
	box.Children(func() {
		ui.Row().Style(panelHead).Children(func() {
			ui.Text(name).Style(title, s.SingleLine(true))
			if controls != nil {
				ui.Spacer()
				controls()
			}
		})
		if compact {
			ui.Column().Style(s.Padding(16, 14), s.Gap(16)).Children(body)
		} else {
			ui.ScrollView().Style(flex, s.Padding(18, 20), s.Gap(16)).Children(body)
		}
	})
}

func section(label string) {
	ui.Divider().Style(s.Background(line))
	ui.Text(label).Style(s.FontSize(15), s.FontWeight(s.Semibold))
}

// Make the text and the space beside it part of the switch. The keyboard
// and assistive technology see a single, named control for the entire row.
func switchRow(signal *ui.Signal[bool], label string) ui.Element {
	return ui.Switch(signal, label).Style(caption, s.Reverse(true), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.MinHeight(30), s.Gap(12), s.Radius(6), s.Hover(s.Background(tint)))
}

func (a *desktop) flag(signal *ui.Signal[bool], label string) {
	switchRow(signal, label).Disabled(a.queueBlocked)
}

func (a *desktop) textOption(signal *ui.Signal[string], label, hint string) {
	ui.Column().Style(s.NoShrink(true), s.Gap(7)).Children(func() {
		l := ui.Text(label).Style(caption)
		a.textField(signal).Label(label).LabelledBy(l).Style(input)
		if hint != "" {
			ui.Text(hint).Style(muted)
		}
	})
}

func (a *desktop) numberOption(signal *ui.Signal[string], label, hint string) {
	ui.Row().Style(s.NoShrink(true), s.Gap(12)).Children(func() {
		ui.Column().Style(flex, s.Gap(3)).Children(func() {
			ui.Text(label).Style(caption)
			ui.Text(hint).Style(muted)
		})
		a.textField(signal).Label(label).Style(input, s.Width(80))
	})
}

type choice struct{ value, name string }

func (a *desktop) choices(signal *ui.Signal[string], label string, options ...choice) {
	choiceButtons(signal, label, a.queueBlocked, options...)
}

func choiceButtons(signal *ui.Signal[string], label string, disabled func() bool, options ...choice) {
	ui.Column().Style(s.NoShrink(true), s.Gap(7)).Children(func() {
		ui.Text(label).Style(caption)
		ui.Row().Label(label).Style(s.Wrap(true), s.Gap(6)).Children(func() {
			for _, opt := range options {
				ui.Button(opt.name).Checked(func() bool { return signal.Get() == opt.value }).
					Style(smallButton, s.Checked(s.Background(soft), s.TextColor(ink), s.BorderColor(ink))).
					Disabled(disabled).OnClick(func() { signal.Set(opt.value) })
			}
		})
	})
}

func (a *desktop) noAction() bool {
	return a.actions.Perform == nil || a.queueBlocked() || a.picking.Get()
}

func (a *desktop) action(label, action string) ui.Element {
	return ui.Button(label).Style(smallButton).Disabled(a.noAction).OnClick(func() { a.perform(action, "") })
}

func (a *desktop) recentOutput() {
	ui.Column().Style(s.NoShrink(true), s.Background(tint), s.Radius(9), s.Padding(12), s.Gap(9)).Children(func() {
		ui.Row().Children(func() {
			ui.Text("最近输出").Style(caption)
			ui.Spacer()
			ui.Button("全部记录").Style(smallButton).OnClick(func() { a.page.Set(historyPage) })
		})
		ui.Text(func() string {
			lines := a.live.Get().Lines
			if len(lines) == 0 {
				return "暂无运行记录"
			}
			return strings.Join(lines[max(0, len(lines)-4):], "\n")
		}).Selectable().Style(muted)
	})
}

// Present native file panels off the UI thread. A cancel leaves the draft
// untouched, and no operation starts until a file was actually chosen.
func (a *desktop) pickFile(title string, save bool, extensions []string, apply func(string)) {
	if a.editorLocked() || a.picking.Peek() || a.composing != nil {
		return
	}
	a.picking.Set(true)
	win, post := a.win, ui.Current().Post
	go func() {
		var path string
		var err error
		var filters []mygo.FileFilter
		if len(extensions) > 0 {
			filters = []mygo.FileFilter{{Name: title, Extensions: extensions}}
		}
		if save {
			path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent: win, Title: title, DefaultPath: "MaaMyGO-profile.json", Filters: filters,
				Message:           "仅导出当前配置，移除外部推送地址。分享前请检查其他个人信息。",
				CreateDirectories: true,
			})
		} else {
			paths, e := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent: win, Title: title, Filters: filters, TreatPackagesAsDirectories: len(extensions) == 0,
			})
			err = e
			if len(paths) != 0 {
				path = paths[0]
			}
		}
		post(func() {
			a.picking.Set(false)
			if err != nil {
				a.fail(fmt.Errorf("文件选择失败 · %w", err))
				return
			}
			if path != "" {
				apply(path)
			}
		})
	}()
}

func (a *desktop) pathOption(signal *ui.Signal[string], label, placeholder string, extensions ...string) {
	ui.Column().Style(s.NoShrink(true), s.Gap(7)).Children(func() {
		ui.Text(label).Style(caption)
		ui.Row().Style(s.Gap(8)).Children(func() {
			a.textField(signal).Placeholder(placeholder).Label(label).Style(input, flex)
			ui.Button("选择…").Label("选择" + label).Style(smallButton).Disabled(func() bool { return a.queueBlocked() || a.picking.Get() }).
				OnClick(func() { a.pickFile("选择"+label, false, extensions, func(path string) { signal.Set(path) }) })
		})
	})
}

var gameClients = []choice{{"Official", "官服"}, {"Bilibili", "B 服"},
	{"YoStarEN", "美服"}, {"YoStarJP", "日服"}, {"YoStarKR", "韩服"}, {"txwy", "繁中服"}}

func gameClientName(code string) string {
	for _, o := range gameClients {
		if o.value == code {
			return o.name
		}
	}
	return code
}

func (a *desktop) device(doc *document, q *queue) {
	f := doc.settings.profiles[q.profile.ID]
	play := func() bool { return f.text["touch"].Get() == "MacPlayTools" }
	settingsPanel("设备连接", func() {
		a.action("测试连接", "connect").Disabled(func() bool { return a.noAction() || !doc.base.CoreReady })
	}, func() {
		a.choices(f.text["client"], "游戏区服", gameClients...)
		a.choices(f.text["touch"], "触控方式", choice{"maatouch", "MaaTouch"}, choice{"MacPlayTools", "PlayCover"},
			choice{"adb", "ADB"}, choice{"minitouch", "Minitouch"}, choice{"MaaFwAdb", "MaaFwAdb"})
		ui.Show(play, func() {
			a.textOption(f.text["address"], "连接地址", "复制游戏标题栏方括号内的地址，例如 localhost:1717。")
			a.choices(f.text["capture"], "截图方式", choice{"MacSCK", "系统屏幕捕捉"}, choice{"MacBGR", "优化加速"}, choice{"CompatMac", "默认兼容"})
			ui.Text("请保持游戏窗口可见。系统屏幕捕捉需要 macOS 屏幕录制权限。").Style(muted)
		}, func() {
			a.textOption(f.text["address"], "连接地址或设备序列号", "使用模拟器显示的调试地址，例如 127.0.0.1:5555。")
			a.pathOption(f.text["adb"], "ADB 可执行文件", "/opt/homebrew/bin/adb")
			ui.Row().Style(s.Gap(10), s.NoShrink(true)).Children(func() {
				a.action("检测 ADB", "detect-adb")
				ui.Text("检测前会保存设置，可用地址显示在最近输出中。").Style(muted, flex)
			})
			a.flag(f.flag["lite"], "使用 AdbLite")
			a.flag(f.flag["gzip"], "兼容模式截图（Gzip）")
		})
	})
	settingsPanel("启动与性能", func() {
		a.action("启动游戏", "launch-game")
	}, func() {
		a.pathOption(f.text["launch"], "启动应用", "可选，选择模拟器或游戏 .app", "app")
		ui.Show(func() bool {
			return f.text["avd_name"].Get() != "" || (!play() && strings.HasPrefix(f.text["address"].Get(), "emulator-"))
		}, func() {
			a.textOption(f.text["avd_name"], "AVD 名称", "可选。填写虚拟机名称并清空「启动应用」，运行任务时自动启动并等待 Android 就绪。")
		})
		ui.Show(func() bool { return f.text["avd_name"].Get() == "" }, func() {
			a.numberOption(f.text["wait"], "启动后等待", "0 至 600 秒")
		})
		ui.Show(func() bool { return !play() }, func() {
			a.flag(f.flag["launch_hidden"], "在后台启动模拟器")
			ui.Show(func() bool { return f.text["avd_name"].Get() != "" }, func() {
				ui.Text("后台启动 AVD 时不显示窗口，也不播放声音。").Style(muted)
			}, func() {
				a.flag(f.flag["bluestacks_fullscreen"], "BlueStacks Desktop 自动全屏")
			})
		})
		a.flag(f.flag["gpu"], "启用 GPU 推理")
		a.flag(f.flag["pause"], "部署干员时暂停")
		ui.Text(func() string {
			if f.text["client"].Get() == "YoStarEN" {
				return "美服需要横屏 1920 × 1080。"
			}
			return "推荐横屏 1280 × 720 或 1920 × 1080。请让游戏铺满安卓桌面。"
		}).Style(muted)
		a.recentOutput()
	})
}

func (a *desktop) updates(doc *document) {
	f := doc.settings.global
	blocked := func() bool { return a.noAction() || a.live.Get().Compiling }
	settingsPanel("核心与资源", nil, func() {
		if !doc.base.CoreReady {
			ui.Column().Style(s.NoShrink(true), s.Gap(8), s.Padding(14), s.Radius(10), s.Background(soft)).Children(func() {
				ui.Text("先安装 MaaCore 与游戏资源").Style(caption, s.TextColor(ink))
				ui.Text("选择所需渠道后开始安装，完成后可前往设备连接测试。").Style(muted)
				if doc.base.CoreError != "" {
					ui.Text(doc.base.CoreError).Selectable().Style(muted)
				}
			})
		} else {
			ui.Text("当前版本 · "+doc.base.CoreLabel).Style(caption, s.TextColor(ink))
		}
		a.choices(f.text["channel"], "核心渠道", choice{"stable", "稳定版 Stable"}, choice{"beta", "公测版 Beta"}, choice{"alpha", "内测版 Alpha"})
		ui.Row().Style(s.Wrap(true), s.Gap(8), s.NoShrink(true)).Children(func() {
			if !doc.base.CoreReady {
				ui.PrimaryButton("安装核心并同步资源").Style(control).Disabled(blocked).OnClick(func() { a.perform("setup", "") })
			} else {
				ui.PrimaryButton("安装所选渠道").Style(smallButton).Disabled(blocked).OnClick(func() { a.perform("install", "") })
				a.action("同步资源", "resources").Disabled(blocked)
			}
			a.action("检查更新", "check").Disabled(func() bool {
				job := a.job.Get()
				return blocked() || job != nil && job.action == "check"
			})
			ui.Button("回退核心").Style(smallButton).Disabled(blocked).OnClick(func() {
				a.ask("回退到上一个版本？", "将切换到上次保留的核心与资源。若已开启加速包自动下载，将同时关闭。", "确认回退", func() {
					if f.text["coreml_mode"].Peek() == "prebuilt" {
						f.text["coreml_mode"].Set("off")
					}
					a.perform("rollback", "")
				})
			})
		})
		a.flag(f.flag["auto_resource"], "自动更新游戏资源与活动关卡")
		a.flag(f.flag["auto_core"], "按所选渠道自动更新 MaaCore")
		ui.Show(func() bool {
			return a.live.Get().Compiling || doc.base.AlphaReady || f.text["channel"].Get() == "alpha"
		}, func() {
			ui.Column().Style(s.NoShrink(true), s.Gap(8), s.Padding(12), s.Background(tint), s.Radius(10)).Children(func() {
				ui.Row().Style(s.NoShrink(true), s.Wrap(true), s.Gap(8)).Children(func() {
					ui.Text("Core ML 加速").Style(caption, s.TextColor(ink))
					ui.Spacer()
					ui.Show(func() bool { return a.live.Get().Compiling }, func() {
						ui.Button("取消编译").Style(smallButton).Disabled(a.actions.CancelCompile == nil).OnClick(a.actions.CancelCompile)
					}, func() {
						if !doc.base.AlphaReady {
							return
						}
						ui.Button("下载加速包").Style(smallButton).Disabled(blocked).OnClick(func() {
							a.ask("安装 Core ML 加速包？", "从 keleus/maa-core-delta 下载与当前 Alpha 匹配的非官方 r3 组件。保留官方核心，由 macOS 首次编译并验证五个模型，通过后切换。无需开发工具。若已开启自动本机编译，本次操作会将其关闭。", "下载并安装", func() {
								if f.text["coreml_mode"].Peek() == "local" {
									f.text["coreml_mode"].Set("off")
								}
								a.perform("install-coreml", "")
							})
						})
						ui.Button("在本机编译").Style(smallButton).Disabled(func() bool { return blocked() || a.live.Get().Automatic }).OnClick(func() {
							a.ask("为当前 Alpha 编译加速版？", "需 Xcode 命令行工具，将下载 Python 和对应源码，离线回放战斗和基建样本。通过后自动切换，官方核心会保留。首次可能需要几分钟，可随时取消。", "开始编译", func() { a.perform("build-coreml", "") })
						})
						if doc.base.CoreMLActive {
							ui.Button("切回官方核心").Style(smallButton).Disabled(blocked).OnClick(func() {
								if f.text["coreml_mode"].Peek() == "prebuilt" {
									f.text["coreml_mode"].Set("off")
								}
								a.perform("use-official-core", "")
							})
						}
					})
				})
				a.choices(f.text["coreml_mode"], "自动加速", choice{"off", "关闭"}, choice{"prebuilt", "自动下载加速包"}, choice{"local", "自动在本机编译"})
				ui.Text(func() string {
					switch f.text["coreml_mode"].Get() {
					case "local":
						return "首次及模型权重变化时编译。需要 Xcode 命令行工具，会下载 Python、源码和依赖。"
					case "prebuilt":
						return "官方 Alpha 就绪后，按检查间隔查找 keleus/maa-core-delta 的非官方加速包。暂无匹配包时继续使用官方核心。手动切回官方核心会关闭自动下载。"
					default:
						return "下载加速包无需 Python、Git 或 Xcode。本机编译需 Xcode 命令行工具。"
					}
				}).Style(muted)
				ui.Show(func() bool { return a.live.Get().CompileResult != "" }, func() {
					ui.Text(func() string { return a.live.Get().CompileResult }).Selectable().Style(muted)
				})
				ui.Show(func() bool { return a.live.Get().CompileTotal > 0 }, func() {
					ui.Text(func() string {
						live := a.live.Get()
						return fmt.Sprintf("编译与链接 · %d / %d", live.CompileDone, live.CompileTotal)
					}).Style(caption, s.TextColor(ink))
					ui.ProgressBar(func() float64 {
						live := a.live.Get()
						return float64(live.CompileDone) / float64(max(1, live.CompileTotal))
					}).Label("MaaCore 编译进度").Style(s.Height(5))
				}, func() {
					ui.Text(func() string {
						if phase := a.live.Get().CompileMessage; phase != "" {
							return phase
						}
						if job := a.job.Get(); job != nil && job.action == "build-coreml" {
							return a.status.Get().text
						}
						return "仅支持已安装的 Alpha。验证失败时保留当前核心。"
					}).Selectable().Style(muted)
				})
			})
		})
		a.numberOption(f.text["hours"], "检查间隔", "1 至 168 小时")
		a.numberOption(f.text["lead"], "定时任务前检查", "0 至 60 分钟，填 0 关闭")
	})
	settingsPanel("客户端更新", nil, func() {
		ui.Text(func() string {
			if v := a.live.Get().Client; v != "" {
				return v
			}
			return appName + " · 尚未检查新版"
		}).Selectable().Style(caption)
		ui.Row().Style(s.NoShrink(true), s.Wrap(true), s.Gap(8)).Children(func() {
			a.action("检查新版", "check-client")
			a.action("下载更新", "download-client").Disabled(func() bool { return a.noAction() || !a.live.Get().CanDownload })
			ui.Button("安装并重启").Style(smallButton).Disabled(func() bool { return blocked() || !a.live.Get().CanInstall }).
				OnClick(func() {
					a.ask("安装新版并重启？", "将保存当前设置并退出 "+appName+"，安装完成后会自动重新打开。", "确认安装", func() { a.perform("install-client", "confirm") })
				})
		})
		a.flag(f.flag["auto_client"], "自动检查客户端更新")
		a.flag(f.flag["auto_install_client"], "空闲时自动安装客户端并重启")
		ui.Text("自动安装会等待当前任务和编译完成、编辑已保存且没有弹出窗口。").Style(muted)
		a.recentOutput()
	})
}
