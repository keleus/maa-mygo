package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func TestCompactLayout(t *testing.T) {
	for _, size := range [][2]float32{{360, 600}, {375, 667}, {390, 844}, {430, 932}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprintf("%.0fx%.0f", w, h), func(t *testing.T) {
			b := newService()
			b.settings.Profiles[0].Name = strings.Repeat("测试配置", 4)
			actions := b.actions()
			actions.Builtins = func(string) []workbench.Result { return []workbench.Result{{Name: "示例作业", Path: "demo"}} }
			actions.Stages = func(string, string, bool) []workbench.Stage { return []workbench.Stage{{Code: "1-7", Name: "暴君"}} }
			a, tt := mount(t, b.snapshot(), actions)
			tt.SetTitleBar(ui.TitleBar{Left: 80, Height: 66, Bottom: 40})
			tt.Resize(w, h)
			check := func(labels ...string) {
				t.Helper()
				for _, label := range labels {
					r := find(t, tt, label)
					if r.X < 0 || r.Y < 0 || r.W < 10 || r.H < 10 || r.X+r.W > w || r.Y+r.H > h {
						t.Errorf("%s outside %v: %+v", label, size, r)
					}
				}
				for _, item := range tt.AccessAll() {
					r := item.UnclippedBounds
					if r.X < -1 || r.X+r.W > w+1 || (!item.Offscreen && item.Bounds.W+1 < r.W) {
						t.Errorf("%q clipped %v vs %v", item.Name, r, item.Bounds)
					}
				}
			}
			navigate := func(label string) {
				t.Helper()
				click(t, tt, "切换页面")
				if err := tt.ChooseMenuItem(label); err != nil {
					t.Fatal(err)
				}
			}
			check("切换页面", "切换配置", "保存", "验证队列", "运行队列", "添加任务", "启用第 1 项")
			if find(t, tt, "切换页面").X < 80 {
				t.Error("navigation overlaps window controls")
			}
			click(t, tt, "启用第 1 项")
			check("放弃", "保存", "运行队列", "添加任务")
			a.live.Set(workbench.Status{Busy: true, Automatic: true, Title: "正在更新资源"})
			tt.Frame()
			check("运行队列", "停止")
			a.live.Set(b.status)
			tt.Frame()
			click(t, tt, "第 2 项 · 理智作战")
			check("返回队列", "编辑 JSON", "只运行此项", "从此项运行", "只验证此项", "任务别名", "周计划")
			click(t, tt, "1-7")
			check("暴君")
			tt.Key(0, ui.KeyEscape)
			click(t, tt, "选关")
			check("搜索关卡", "仅显示开放关卡", "选择 1-7", "使用当前关卡", "关闭")
			click(t, tt, "选择 1-7")
			click(t, tt, "备选关卡")
			click(t, tt, "添加关卡")
			check("候选关卡列表", "拖动第 1 个候选关卡", "选择第 2 个候选关卡", "搜索第 2 个候选关卡", "移除第 1 个候选关卡")
			click(t, tt, "备选关卡")
			replace(t, tt, "任务别名", "新任务")
			click(t, tt, "周计划")
			check("周一", "周日", "每天")
			tt.Key(0, ui.KeyEscape)
			scrollToEnd := func() { tt.Scroll(ui.Point{X: w / 2, Y: h / 2}, 0, 3000) }
			scrollToEnd()
			check("源石上限", "返回队列")
			click(t, tt, "返回队列")
			check("第 2 项 · 新任务")
			click(t, tt, "放弃")
			check("继续编辑", "放弃更改")
			click(t, tt, "放弃更改")
			navigate("自动战斗")
			check("内置作业", "选择文件…", "作业来源", "开始战斗")
			click(t, tt, "内置作业")
			check("搜索内置作业", "载入 示例作业", "关闭")
			click(t, tt, "关闭")
			navigate("定时计划")
			check("添加定时", "编辑第 1 个定时")
			click(t, tt, "添加定时")
			click(t, tt, "只运行指定任务")
			check("定时时间", "启用定时", "定时周日", "工作日", "保存定时", "取消")
			replace(t, tt, "定时时间", "24:05")
			click(t, tt, "保存定时")
			check("保存定时", "取消")
			click(t, tt, "取消")
			navigate("运行记录")
			check("搜索记录", "运行统计", "复制记录", "清空记录", "回到最新")
			navigate("识别结果")
			check("开始仓库识别")
			scrollToEnd()
			check("暂无识别结果")
			a.resultDetail.Set(&workbench.Result{Name: "识别结果", Summary: strings.Repeat("测试结果", 128)})
			tt.Frame()
			check("复制结果", "在访达中显示", "关闭")
			click(t, tt, "关闭")
			navigate("设备连接")
			check("测试连接", "官服", "MaaTouch")
			scrollToEnd()
			check("全部记录", "启用 GPU 推理")
			navigate("AVD 管理")
			check("刷新", "新建 AVD", "启动并查看应用")
			navigate("配置与偏好")
			check("新建配置", "复制配置")
			click(t, tt, "新建配置")
			check("配置名称", "确认", "取消")
			click(t, tt, "取消")
			scrollToEnd()
			check("发送测试推送")
			navigate("更新中心")
			check("检查更新", "回退核心")
			scrollToEnd()
			check("安装并重启", "全部记录")
		})
	}
}

func TestCompactTaskEditingAcrossResize(t *testing.T) {
	a, tt := mount(t, sample(), workbench.Actions{
		NewID: func() string { return "new" },
		Save:  func(v workbench.Snapshot) (workbench.Snapshot, error) { return v, nil },
	})
	tt.Resize(375, 667)
	first, second := find(t, tt, "第 1 项 · 同名"), find(t, tt, "第 2 项 · 同名")
	tt.Drag(second.Center(), ui.Point{X: first.Center().X, Y: first.Y + 5})
	if a.doc.Peek().queue().tasks.Peek()[0].task.ID != taskB || tt.HasText("返回队列") {
		t.Fatal("drag should only reorder the list")
	}
	click(t, tt, "添加任务")
	if err := tt.ChooseMenuItem("理智作战"); err != nil {
		t.Fatal(err)
	}
	replace(t, tt, "任务别名", "新任务")
	tt.Resize(960, 620)
	find(t, tt, "第 3 项 · 新任务")
	find(t, tt, "任务别名")
	tt.Resize(390, 844)
	click(t, tt, "保存")
	click(t, tt, "返回队列")
	find(t, tt, "第 3 项 · 新任务")
}
