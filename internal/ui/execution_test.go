package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func exampleRun() *workbench.Execution {
	run := &workbench.Execution{ID: model.NewID(), Profile: "早班", Action: "定时运行", Started: time.Date(2026, 12, 29, 8, 0, 0, 0, time.Local), State: model.Running}
	for i, kind := range []string{"StartUp", "Fight", "Recruit", "Infrast", "Mall", "Award"} {
		task := model.NewTask(kind)
		state := model.Waiting
		if i == 0 {
			state = model.Completed
		}
		if i == 1 {
			state = model.Running
			task.Name = "刷材料"
			task.Params["stage"] = "CE-6"
			task.Params["times"] = 3
		}
		run.Nodes = append(run.Nodes, workbench.Node{Task: task, State: state})
	}
	for i, text := range []string{"开始 · 定时运行", "运行配置 · 早班", "设备已连接", "[1/6] 开始唤醒 · 开始", "执行完成 · 开始唤醒", "[2/6] 刷材料 · 开始", "已加入 · 理智作战 · CE-6 · 最多 3 次", "开始作战 · 作战次数 1 · 理智消耗 36"} {
		run.Lines = append(run.Lines, fmt.Sprintf("2026-12-29 08:00:%02d\t%s", i, text))
	}
	return run
}

func TestExecutionFollowsScheduledRunOnceAndPreservesDraft(t *testing.T) {
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "任务执行")
	if !tt.HasText("暂无执行记录") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "返回任务队列")
	replace(t, tt, "任务别名", "草稿")
	run := exampleRun()
	b.status.Busy = true
	b.status.Execution = run
	a.statusChanged()
	tt.Advance(time.Second)
	if a.page.Peek() != queuePage || !tt.HasText("草稿") {
		t.Fatal("displaced draft", tt.Texts())
	}
	click(t, tt, "放弃")
	click(t, tt, "放弃更改")
	tt.Advance(time.Second)
	if a.page.Peek() != executionPage || !tt.HasText("执行流程") || !tt.HasText("运行日志") || !tt.HasText("完成 1 / 6") {
		t.Fatal("execution missing", tt.Texts())
	}
	click(t, tt, "第 2 个节点 · 刷材料")
	if !tt.HasText("本次配置（只读）") || !tt.HasExactText("CE-6") || !tt.HasText("周计划") {
		t.Fatal("configuration missing", tt.Texts())
	}
	click(t, tt, "节点 2")
	if tt.HasText("本次配置（只读）") {
		t.Fatal("node didn't collapse")
	}
	click(t, tt, "返回任务队列")
	replace(t, tt, "任务别名", "下次启动")
	click(t, tt, "保存")
	if b.settings.Profiles[0].Tasks[0].Name != "下次启动" {
		t.Fatal("next queue not saved")
	}
	next := *run
	next.Nodes = slices.Clone(run.Nodes)
	next.Nodes[1].State = model.Completed
	next.Nodes[2].State = model.Running
	b.status.Execution = &next
	a.statusChanged()
	tt.Advance(time.Second)
	if a.page.Peek() != queuePage {
		t.Fatal("took over the window twice")
	}
	click(t, tt, "任务执行")
	if !tt.HasText("完成 2 / 6") || tt.HasText("下次启动") {
		t.Fatal("snapshot changed or progress missed", tt.Texts())
	}
	tt.Scroll(ui.Point{X: 175, Y: 300}, 0, -500)
	tt.Frame()
	click(t, tt, "第 1 个节点 · 开始唤醒")
	if !tt.HasText("开始唤醒 · 本次配置（只读）") {
		t.Fatal(tt.Texts())
	}
}

func TestExecutionLongLogAndResponsiveLayout(t *testing.T) {
	b := newService()
	run := exampleRun()
	for i := range 650 {
		run.Lines = append(run.Lines, fmt.Sprintf("2026-12-29 08:30:00\t记录 %04d", i))
	}
	b.status.Busy = true
	b.status.Execution = run
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Advance(time.Second)
	if !tt.HasText("记录 0649") || !tt.HasText("本次共 658 条") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "复制全部")
	if tt.Clipboard() != strings.Join(run.Lines, "\n") {
		t.Fatal("clipboard omitted or reordered logs")
	}
	tt.Scroll(ui.Point{X: 700, Y: 330}, 0, 450)
	tt.Frame()
	anchor := ""
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "记录 ") {
			if r, ok := tt.Find(text); ok && r.Y > 240 && r.Y < 440 {
				anchor = text
				break
			}
		}
	}
	if anchor == "" {
		t.Fatal("no visible log", tt.Texts())
	}
	before := find(t, tt, anchor)
	next := *run
	next.Lines = append(slices.Clone(run.Lines), "2026-12-29 08:30:01\t最新消息")
	b.status.Execution = &next
	a.statusChanged()
	tt.Advance(time.Second)
	if after := find(t, tt, anchor); after.Y != before.Y {
		t.Fatalf("reader jumped %v -> %v", before, after)
	}
	click(t, tt, "回到最新")
	tt.Frame()
	if !tt.HasText("最新消息") {
		t.Fatal("latest missing", tt.Texts())
	}
	for _, size := range [][2]float32{{360, 600}, {390, 844}, {900, 620}, {1160, 774}} {
		tt.Resize(size[0], size[1])
		tt.Frame()
		for _, label := range []string{"执行流程", "运行日志", "回到最新", "复制全部", "返回任务队列", "最新消息"} {
			r := find(t, tt, label)
			if r.X < 0 || r.Y < 0 || r.W < 8 || r.H < 8 || r.X+r.W > size[0]+1 || r.Y+r.H > size[1]+1 {
				t.Errorf("%s clipped on %v: %v", label, size, r)
			}
		}
	}
}

func TestExecutionCompletionBeforeManualCallback(t *testing.T) {
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Frame()
	a.job.Set(&operation{action: "run"})
	run := exampleRun()
	run.State = model.Completed
	b.status.Execution = run
	a.statusChanged()
	tt.Frame()
	a.job.Set(nil)
	// Use the same UI callback path as a short manual operation.
	a.post(func() { a.followExecution(true) })
	tt.Frame()
	if a.page.Peek() != executionPage {
		t.Fatal("early completion swallowed manual navigation")
	}
}

func TestCopilotWorkspaceLayoutAndLiveReturn(t *testing.T) {
	b := newService()
	p := &b.settings.Profiles[0]
	entry := model.Entry{Title: "速刷", Stage: "1-7", Kind: "Normal", Filename: "maa://12", Checked: true}
	p.Copilot = model.Book{Single: &entry, Items: []model.Entry{entry}}
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "自动战斗")
	if find(t, tt, "作战设置").X >= find(t, tt, "运行日志").X || tt.HasText("使用理智药") || !tt.HasText("循环次数") {
		t.Fatal("incorrect single layout", tt.Texts())
	}
	click(t, tt, "多个作业")
	for _, width := range []float32{900, 1160} {
		tt.Resize(width, 670)
		tt.Frame()
		if find(t, tt, "作战设置").X >= find(t, tt, "作业列表").X || find(t, tt, "作业列表").X >= find(t, tt, "运行日志").X || !tt.HasText("已选 1 / 1") || !tt.HasText("使用理智药") {
			t.Fatal("incorrect multi layout", tt.Texts())
		}
	}
	task := model.NewTask("Copilot")
	task.Name = entry.Title
	run := &workbench.Execution{ID: model.NewID(), CopilotProfile: p.ID, State: model.Running, Nodes: []workbench.Node{{Task: task, State: model.Running, Summary: "1-7 · 突袭"}}, Lines: []string{"自动编队 · 芬"}}
	b.status.Busy = true
	b.status.Execution = run
	a.statusChanged()
	tt.Advance(time.Second)
	if a.page.Peek() != executionPage || !tt.HasText("1-7 · 突袭") {
		t.Fatal("no live pipeline", tt.Texts())
	}
	click(t, tt, "返回自动战斗")
	next := *run
	next.Lines = []string{"自动编队 · 芬", "部署 · 芬"}
	b.status.Execution = &next
	a.statusChanged()
	tt.Advance(time.Second)
	if a.page.Peek() != battlePage || !tt.HasText("部署 · 芬") {
		t.Fatal("live battle log unavailable", tt.Texts())
	}
	click(t, tt, "复制全部")
	if tt.Clipboard() != strings.Join(next.Lines, "\n") {
		t.Fatal("wrong log content")
	}
	tt.Resize(360, 620)
	tt.Frame()
	for _, item := range tt.AccessAll() {
		r := item.UnclippedBounds
		if r.X < -1 || r.X+r.W > 361 {
			t.Errorf("%s clipped at compact width %v", item.Name, r)
		}
	}
}
