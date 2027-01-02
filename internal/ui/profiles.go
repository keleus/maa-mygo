package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/transfer"
)

func (a *desktop) cannotConfigure() bool { return a.actions.Configure == nil || a.queueBlocked() }

func (a *desktop) preferences(doc *document, q *queue) {
	f, g := doc.settings.profiles[q.profile.ID], doc.settings.global
	settingsPanel("配置管理", func() {
		ui.Button("新建配置").Style(smallButton).Disabled(a.cannotConfigure).OnClick(func() { a.editProfile("new") })
	}, func() {
		ui.Column().Style(s.NoShrink(true), s.Gap(7)).Children(func() {
			for i, p := range doc.base.Settings.Profiles {
				selected := p.ID == q.profile.ID
				ui.Button("").Label("使用配置 "+p.Name).Style(s.Height(50), s.NoShrink(true), s.Padding(0, 12), s.Gap(12),
					s.Background(tint), s.BorderWidth(0), s.Checked(s.Background(soft), s.TextColor(ink))).
					Checked(selected).Disabled(a.queueBlocked).OnClick(func() { doc.current.Set(i) }).Children(func() {
					ui.Text(p.Name).Style(caption, flex, s.SingleLine(true))
					ui.Text(fmt.Sprintf("%d 项任务 · %d 个定时", doc.queues[i].taskCount(), len(p.Timers))).Style(muted)
					if selected {
						ui.Text("当前").Style(muted, s.TextColor(ink))
					}
				})
			}
		})
		ui.Row().Style(s.Gap(8), s.NoShrink(true), s.Wrap(true)).Children(func() {
			ui.Button("重命名").Style(smallButton).Disabled(a.cannotConfigure).OnClick(func() { a.editProfile("rename") })
			ui.Button("复制配置").Style(smallButton).Disabled(a.cannotConfigure).OnClick(func() { a.editProfile("copy") })
			ui.Button("删除配置").Style(smallButton, s.TextColor(s.Palette.Danger)).
				Disabled(func() bool { return a.cannotConfigure() || len(doc.queues) < 2 }).OnClick(func() { a.deleteProfile(q.profile.ID, q.profile.Name) })
		})
		ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Button("导入配置…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.pickFile("导入配置", false, []string{"json"}, func(path string) { a.perform("import", path) })
			})
			ui.Button("导出当前配置…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
				a.pickFile("导出配置", true, []string{"json"}, func(path string) { a.perform("export", path) })
			})
		})
		ui.Text("可导入现有 JSON 配置或 Windows gui.new.json。导入后定时关闭，导出时会移除外部推送地址。").Style(muted)
		section("全局偏好")
		a.flag(doc.dark, "深色模式")
		a.flag(g.flag["menu_bar"], "关闭窗口后驻留菜单栏")
		ui.Text("保存后生效。关窗会隐藏 Dock 图标，任务和定时继续运行。点击菜单栏的 M 可重新打开窗口，⌘Q 退出应用。").Style(muted)
		a.flag(g.flag["prevent_sleep"], "运行期间防止 Mac 睡眠")
	})
	settingsPanel("运行与通知", nil, func() {
		ui.Text("下面的选项仅对「"+q.profile.Name+"」生效。").Style(muted, s.SingleLine(true))
		a.numberOption(f.text["limit"], "最长执行时间", "0 至 10080 分钟，填 0 不限时")
		a.flag(f.flag["back_home"], "任务间返回游戏主界面")
		section("完整队列结束后")
		a.afterQueueControls(f.form)
		section("通知与推送")
		a.flag(f.flag["notify"], "发送本地通知")
		a.action("申请通知权限", "request-notifications")
		ui.Text("完整队列结束后发送用时、任务进度和本次作战收获。失败时标出任务位置，不附运行日志。").Style(muted)
		ui.Text("每台 Bark 设备填写一个密钥或推送链接，相同地址只发一次。").Style(muted)
		ui.DynamicOnFunc(f.bark.Get, func(rows []*barkDevice) {
			for i, row := range rows {
				name := fmt.Sprintf("Bark 设备 %d", i+1)
				ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
					ui.Text(name).Style(caption, flex)
					ui.Switch(row.enabled, "").Label("启用 " + name).Disabled(a.queueBlocked)
					ui.Button("测试").Label("测试 " + name).Style(smallButton).Disabled(func() bool {
						return a.noAction() || !row.enabled.Get() || strings.TrimSpace(row.address.Get()) == ""
					}).OnClick(func() {
						a.ask("测试"+name+"？", "将保存当前更改，只向这台设备发送测试消息。", "确认发送", func() {
							a.perform("test-push", fmt.Sprint(i+1))
						})
					})
					ui.Button("移除").Label("移除 " + name).Style(smallButton).Disabled(a.queueBlocked).OnClick(func() {
						next := slices.Delete(slices.Clone(rows), i, i+1)
						if len(next) == 0 {
							next = append(next, newBarkDevice(model.PushTarget{}))
						}
						f.bark.Set(next)
					})
				})
				a.textField(row.address).Password(true).Placeholder("设备密钥或推送链接").Label(name+" 推送地址").Style(input, s.NoShrink(true))
			}
		}, slices.Equal)
		ui.Button("添加 Bark 设备").Style(smallButton).Disabled(a.queueBlocked).OnClick(func() {
			f.bark.Set(append(slices.Clone(f.bark.Peek()), newBarkDevice(model.PushTarget{})))
		})
		a.flag(f.flag["webhook"], "启用 Webhook")
		a.textField(f.text["webhook"]).Password(true).Placeholder("Webhook 推送地址").Label("Webhook 推送地址").Style(input, s.NoShrink(true))
		ui.Button("发送测试推送").Style(smallButton).Disabled(func() bool {
			return a.noAction() || !f.flag["webhook"].Get() && !slices.ContainsFunc(f.bark.Get(), func(d *barkDevice) bool { return d.enabled.Get() })
		}).OnClick(func() {
			a.ask("发送测试推送？", "将保存当前更改，向本配置启用的每台 Bark 设备和 Webhook 分别发送一条测试消息。", "确认发送", func() { a.perform("test-push", "") })
		})
	})
}

type profileDialog struct {
	action, title, description, id string
	name, problem                  *ui.Signal[string]
}

func (a *desktop) editProfile(action string) {
	if a.cannotConfigure() || a.composing != nil {
		return
	}
	doc := a.doc.Peek()
	if doc.settings == nil {
		return
	}
	d := &profileDialog{action: action, problem: ui.NewSignal("")}
	q := doc.queue()
	if q != nil {
		d.id = q.profile.ID
	}
	switch action {
	case "new":
		d.title, d.description = "新建配置", "新配置包含独立的设备设置和空队列。"
		d.name = ui.NewSignal(transfer.Unique(doc.base.Settings, "新配置"))
	case "rename":
		if q == nil {
			return
		}
		d.title, d.description = "重命名配置", "只修改名称，保留原有任务和定时。"
		d.name = ui.NewSignal(q.profile.Name)
	case "copy":
		if q == nil {
			return
		}
		d.title, d.description = "复制配置", "复制设备、任务与运行设置。副本的定时默认关闭，不复制外部推送地址。"
		d.name = ui.NewSignal(transfer.Unique(doc.base.Settings, q.profile.Name+" 副本"))
	default:
		return
	}
	a.profileEdit.Set(d)
}

func (a *desktop) profileDialog(d *profileDialog, panel ui.Element) {
	panel.Label(d.title).Style(dialogWidth(440), s.Gap(16))
	ui.Text(d.title).Style(title)
	ui.Text(d.description).Style(muted)
	commit := func() {
		if a.composing != nil {
			return
		}
		name := strings.TrimSpace(d.name.Peek())
		if name == "" {
			d.problem.Set("请填写配置名称")
			return
		}
		if a.configure(d.title+"成功", func(s *model.Settings) error {
			for _, p := range s.Profiles {
				if strings.TrimSpace(p.Name) == name && !(d.action == "rename" && p.ID == d.id) {
					return errors.New("配置名称已存在")
				}
			}
			var profile model.Profile
			if d.action == "new" {
				profile = model.BlankProfile(name)
			} else {
				source, err := profileByID(s, d.id)
				if err != nil {
					return err
				}
				if d.action == "rename" {
					source.Name = name
					return nil
				}
				profile = source.Duplicate(name)
			}
			s.Profiles = append(s.Profiles, profile)
			s.Selected = len(s.Profiles) - 1
			return nil
		}) {
			a.profileEdit.Set(nil)
		} else {
			d.problem.Set(a.status.Peek().text)
		}
	}
	a.textField(d.name).OnSubmit(commit).Label("配置名称").Style(input)
	a.dialogActions(d.problem, "确认", func() { a.profileEdit.Set(nil) }, commit)
}

func (a *desktop) dialogActions(problem *ui.Signal[string], label string, cancel, commit func()) {
	ui.Show(func() bool { return problem.Get() != "" }, func() {
		ui.Text(problem).Style(muted, s.TextColor(s.Palette.Danger))
	})
	ui.Row().Style(s.Justify(s.End), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Button("取消").OnClick(cancel)
		ui.PrimaryButton(label).Disabled(a.cannotConfigure).OnClick(commit)
	})
}

func (a *desktop) deleteProfile(id, name string) {
	a.ask("删除「"+name+"」？", "此配置的任务、定时和设备设置都将删除。此操作无法撤销。", "确认删除", func() {
		a.configure("已删除配置", func(s *model.Settings) error {
			i := slices.IndexFunc(s.Profiles, func(p model.Profile) bool { return p.ID == id })
			if i < 0 || len(s.Profiles) < 2 {
				return errors.New("至少需要保留一套配置")
			}
			s.Profiles = slices.Delete(s.Profiles, i, i+1)
			if s.Selected > i {
				s.Selected--
			}
			s.Selected = min(s.Selected, len(s.Profiles)-1)
			return nil
		})
	})
}

func (a *desktop) afterQueueControls(f *form[model.Profile]) {
	a.flag(f.flag["close_game"], "关闭游戏")
	a.flag(f.flag["close_emulator"], "关闭模拟器")
	a.choices(f.text["power"], "电源操作", choice{"none", "无"}, choice{"sleep", "睡眠"}, choice{"shutdown", "关机"})
	ui.Show(func() bool { return f.text["power"].Get() != "none" }, func() {
		hint := "手动运行完整队列前将再次确认。"
		if f.flag["scheduled_power"] == nil {
			hint = "运行前将再次确认。有未保存的配置更改时会跳过电源操作。"
		}
		ui.Text(hint+"电源操作有 30 秒倒计时，可点击停止取消。").Style(muted, s.TextColor(s.Palette.Warning))
		if scheduled := f.flag["scheduled_power"]; scheduled != nil {
			a.flag(scheduled, "允许定时队列执行该电源操作")
		}
	})
}
