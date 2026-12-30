package ui

import (
	"context"
	"path/filepath"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func (a *desktop) results(doc *document, q *queue) {
	settingsPanel("单次识别", nil, func() {
		ui.Text("只运行所选工具，保留现有队列。开始前请确认设备与游戏界面。").Style(muted)
		for _, tool := range []struct{ kind, name, hint string }{
			{"Depot", "仓库识别", "从游戏首页读取材料库存。"},
			{"OperBox", "干员识别", "从游戏首页读取干员名册。"},
			{"Recruit", "公招标签识别", "先打开公招标签选择界面，只计算可用组合。"},
			{"video", "录像识别", "选择本地作战录像进行识别。"},
		} {
			ui.Row().Style(s.Gap(12), s.NoShrink(true), s.Background(tint), s.Padding(13), s.Radius(10)).Children(func() {
				ui.Column().Style(flex, s.Gap(5)).Children(func() {
					ui.Text(tool.name).Style(caption)
					ui.Text(tool.hint).Style(muted)
				})
				label := "开始识别"
				if tool.kind == "video" {
					label = "选择录像…"
				}
				ui.Button(label).Label("开始" + tool.name).Style(smallButton).Disabled(func() bool { return a.noAction() || !doc.base.CoreReady }).
					OnClick(func() {
						if tool.kind == "video" {
							a.pickFile("识别录像", false, []string{"mov", "mp4", "m4v", "avi", "mkv", "webm"}, func(path string) { a.perform("video", path) })
						} else {
							a.perform("recognize", tool.kind)
						}
					})
			})
		}
		ui.Button("导入 Windows 干员名册…").Style(smallButton).
			Tooltip("选择 Windows 版 MAA 通过一图流同步练度后生成的 OperBoxData.json，用于自动编队预检。不会覆盖本机识别的名册。").
			Disabled(a.noAction).OnClick(func() {
			a.pickFile("导入干员名册", false, []string{"json"}, func(path string) { a.perform("import-roster", path) })
		})
	})
	if doc.current.Peek() != doc.base.Selected {
		settingsPanel("识别结果", nil, func() {
			ui.Text("请先保存配置切换，再查看「" + q.profile.Name + "」的识别结果。").Style(muted)
			ui.Button("保存并查看").Disabled(a.queueBlocked).OnClick(func() { a.save() })
		})
		return
	}
	if a.actions.Results == nil {
		settingsPanel("识别结果", nil, func() { ui.Text("暂无识别结果").Style(muted) })
		return
	}
	loadResults := a.actions.Results
	results := ui.NewAsync(nil, func(context.Context, struct{}) ([]workbench.Result, error) { return loadResults() })
	settingsPanel("识别结果", func() {
		ui.Button("刷新结果").Style(smallButton).Disabled(a.queueBlocked).OnClick(func() { ui.Refresh(results) })
	}, func() {
		ui.Text("当前配置 · "+q.profile.Name).Style(muted, s.SingleLine(true))
		ui.Errored(func(err error, retry func()) {
			ui.Text(err.Error()).Style(muted, s.TextColor(s.Palette.Danger))
			ui.Button("重试").OnClick(retry)
		}, func() {
			ui.Loading(func() { ui.Text("正在读取结果…").Style(muted) }, func() {
				ui.Show(func() bool { return len(results.Get()) == 0 }, func() { ui.Text("暂无识别结果").Style(muted) })
				ui.For(results, func(r workbench.Result) string { return r.Path + "\x00" + r.Name }, func(r workbench.Result) {
					ui.Column().Style(s.NoShrink(true), s.Background(tint), s.Radius(10), s.Padding(13), s.Gap(9)).Children(func() {
						ui.Row().Style(s.Gap(8)).Children(func() {
							ui.Text(r.Name).Style(caption, s.SingleLine(true), flex)
							ui.Button("查看详情").Label("查看" + r.Name).Style(smallButton).OnClick(func() { a.resultDetail.Set(&r) })
						})
						ui.Text(r.Summary).Style(muted, s.MaxLines(4))
					})
				})
			})
		})
	})
}

func (a *desktop) resultDialog(r *workbench.Result, panel ui.Element) {
	panel.Label("识别详情").Style(dialogWidth(620), s.Height(460), s.Gap(14))
	ui.Text(r.Name).Style(title, s.SingleLine(true))
	ui.ScrollView().Style(flex, s.Padding(14), s.Background(tint), s.Radius(9)).Children(func() {
		ui.Text(r.Summary).Selectable().Style(s.NoShrink(true))
	})
	ui.Text(r.Path).Selectable().Style(muted, s.SingleLine(true)).Tooltip(r.Path)
	ui.Row().Style(s.NoShrink(true), s.Gap(8)).Children(func() {
		ui.Button("复制结果").OnClick(func() { ui.Current().WriteClipboard(r.Summary) })
		ui.Button("在访达中显示").Disabled(!filepath.IsAbs(r.Path)).OnClick(func() {
			mygo.Shell.ShowItemInFolder(r.Path)
		})
		ui.Spacer()
		ui.Button("关闭").OnClick(func() { a.resultDetail.Set(nil) })
	})
}
