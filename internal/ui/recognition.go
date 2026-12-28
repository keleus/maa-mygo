package ui

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func (a *desktop) chooseStage(value *ui.Signal[string]) {
	if a.actions.Stages == nil || a.busy() || a.composing != nil {
		return
	}
	doc := a.doc.Peek()
	if doc.settings != nil {
		q := doc.queue()
		current := doc.base.Settings.Profiles[doc.current.Peek()]
		if doc.current.Peek() != doc.base.Selected || doc.settings.profiles[q.profile.ID].text["client"].Peek() != current.Device["client"] {
			if !a.savePending() {
				return
			}
			value = a.doc.Peek().queue().current().fields["stage"].value
		}
	}
	a.stageValue.Set(value)
}

func (a *desktop) stageDialog(value *ui.Signal[string], panel ui.Element) {
	panel.Label("选择作战关卡").Style(dialogWidth(580), s.Height(490), s.Gap(14))
	query, open := ui.NewSignal(""), ui.NewSignal(false)
	ui.Row().Style(s.NoShrink(true), s.Gap(12)).Children(func() {
		ui.Text("选择作战关卡").Style(title)
		ui.Spacer()
		ui.Checkbox(open, "仅显示开放关卡")
	})
	ui.SearchField(query).Label("搜索关卡").Placeholder("输入关卡编号、名称或材料").Style(s.Height(34), s.NoShrink(true))
	filtered := ui.NewMemoFunc(func() []workbench.Stage {
		return a.actions.Stages(strings.TrimSpace(query.Get()), open.Get())
	}, slices.Equal)
	ui.List(filtered, func(stage workbench.Stage) string { return stage.Code }, func(stage workbench.Stage, row ui.ListRow) {
		label := stage.Code
		if label == "" {
			label = "当前关卡"
		}
		ui.Button("").Label("选择 "+label).Style(s.Height(s.Fill), s.Gap(12), s.Padding(0, 12), s.BorderWidth(0), s.Background(tint),
			s.Hover(s.Background(soft))).Disabled(a.busy).OnClick(func() {
			value.Set(stage.Code)
			a.stageValue.Set(nil)
		}).Children(func() {
			ui.Text(label).Style(caption, s.TextColor(ink), s.Width(100), s.SingleLine(true))
			ui.Column().Style(flex, s.Gap(3)).Children(func() {
				ui.Text(stage.Name).Style(caption, s.SingleLine(true))
				if stage.Detail != "" {
					ui.Text(stage.Detail).Style(muted, s.SingleLine(true)).Tooltip(stage.Detail)
				}
			})
			if !stage.Open {
				ui.Text("未开放").Style(muted)
			}
		})
	}).Style(flex, s.Gap(5)).RowHeight(52).Label("关卡列表").Children(func() {
		ui.Text("没有匹配的关卡。也可以返回表单，手动填入关卡编号。").Style(muted, s.Padding(20))
	})
	ui.Row().Style(s.Justify(s.End), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Button("使用当前关卡").Disabled(a.busy).OnClick(func() { value.Set(""); a.stageValue.Set(nil) })
		ui.Button("关闭").OnClick(func() { a.stageValue.Set(nil) })
	})
}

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
		ui.Button("导入 Windows 干员名册…").Style(smallButton).Disabled(a.noAction).OnClick(func() {
			a.pickFile("导入干员名册", false, []string{"json"}, func(path string) { a.perform("import-roster", path) })
		})
	})
	if doc.current.Peek() != doc.base.Selected {
		settingsPanel("识别结果", nil, func() {
			ui.Text("请先保存配置切换，再查看「" + q.profile.Name + "」的识别结果。").Style(muted)
			ui.Button("保存并查看").Disabled(a.busy).OnClick(func() { a.save() })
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
		ui.Button("刷新结果").Style(smallButton).Disabled(a.busy).OnClick(func() { ui.Refresh(results) })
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
						ui.Text(r.Summary).Style(muted, s.MaxHeight(64), s.Overflow(s.Clip))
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
