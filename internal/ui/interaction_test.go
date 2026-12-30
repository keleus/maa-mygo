package ui

import (
	"bytes"
	"encoding/json"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func waitText(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !tt.HasText(text) && time.Now().Before(deadline) {
		runtime.Gosched()
		tt.Frame()
	}
	if !tt.HasText(text) {
		t.Fatalf("missing %q in %q", text, tt.Texts())
	}
}

func checkWidth(t *testing.T, tt *ui.Tester, width float32) {
	t.Helper()
	for _, el := range tt.AccessAll() {
		r := el.UnclippedBounds
		if r.X < -1 || r.X+r.W > width+1 || (!el.Offscreen && el.Bounds.W+1 < r.W) {
			t.Errorf("%q clipped horizontally: %v vs %v", el.Name, r, el.Bounds)
		}
	}
}

func TestRecognitionPreviewOverflow(t *testing.T) {
	b := newService()
	preview := func(tail string) []byte {
		summary := "共 9 组公招组合\n标签：治疗、减速\n4★ 治疗：夜魔\n4★ 减速：霜叶\n" + tail
		actions := b.actions()
		actions.Results = func() ([]workbench.Result, error) {
			return []workbench.Result{
				{Name: "公招组合", Summary: summary},
				{Name: "作战掉落", Summary: "固源岩 × 3"},
			}, nil
		}
		_, tt := mount(t, b.snapshot(), actions)
		click(t, tt, "识别结果")
		waitText(t, tt, "固源岩 × 3")
		pixels := tt.Image().Pix
		click(t, tt, "查看公招组合")
		click(t, tt, "复制结果")
		if tt.Clipboard() != summary {
			t.Fatal("copying the result lost the text beyond the preview")
		}
		return pixels
	}
	// Text beyond the fourth line must not paint over the gap or the next card.
	if !bytes.Equal(preview("3★ 治疗：安赛尔"), preview(strings.Repeat("3★ 减速：梓兰\n", 16))) {
		t.Fatal("hidden recruitment lines changed the results view")
	}
}

func TestQueueTaskSearchAndEditingActions(t *testing.T) {
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Resize(360, 600)
	click(t, tt, "添加任务")
	if err := tt.ChooseMenuItem("搜索任务…"); err != nil {
		t.Fatal(err)
	}
	checkWidth(t, tt, 360)
	replace(t, tt, "搜索任务", "不存在的种类")
	if !tt.HasText("没有匹配的任务") {
		t.Fatal(tt.Texts())
	}
	replace(t, tt, "搜索任务", "infrast")
	click(t, tt, "添加基建换班")
	q := a.doc.Peek().queue()
	d := q.current()
	if d.enabled.Peek() || d.task.Kind != "Infrast" || a.modal() || !tt.HasText("返回队列") {
		t.Fatal("new task did not open disabled", tt.Texts())
	}
	click(t, tt, "设施")
	click(t, tt, "选择常用设施")
	click(t, tt, "保存")
	q = a.doc.Peek().queue()
	if q.selected.Peek() != d.task.ID || q.current().tab.Peek() != 1 || !tt.HasText("已选 7 个设施") {
		t.Fatal("save reset context", tt.Texts())
	}
	click(t, tt, "返回队列")
	if !tt.HasText("智能排班 · 7 个设施") {
		t.Fatal(tt.Texts())
	}
	if err := tt.RightClick("第 8 项 · 基建换班"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("移到最前"); err != nil {
		t.Fatal(err)
	}
	if q.tasks.Peek()[0].task.ID != d.task.ID {
		t.Fatal("wrong task moved")
	}
	if err := tt.RightClick("第 1 项 · 基建换班"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("复制任务"); err != nil {
		t.Fatal(err)
	}
	if len(q.tasks.Peek()) != 9 || q.current().enabled.Peek() || q.current().task.ID == d.task.ID {
		t.Fatal("copy reused identity or enabled state")
	}
}

func TestQueueAfterActionsAndPowerConfirmation(t *testing.T) {
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Resize(360, 600)
	click(t, tt, "队列完成后")
	click(t, tt, "关闭游戏")
	click(t, tt, "关闭模拟器")
	click(t, tt, "睡眠")
	checkWidth(t, tt, 360)
	click(t, tt, "完成")
	checkWidth(t, tt, 360)
	if !a.doc.Peek().changed() || len(b.settings.Profiles[0].AfterQueue) > 0 {
		t.Fatal("popover persisted prematurely")
	}
	click(t, tt, "运行队列")
	if !tt.HasText("已设置任务完成后睡眠") {
		t.Fatal("no power warning", tt.Texts())
	}
	click(t, tt, "取消")
	if len(b.requests) != 0 {
		t.Fatal("cancel started run")
	}
	click(t, tt, "保存")
	if got := b.settings.Profiles[0].AfterQueue; !slices.Equal(got, model.Actions{"close_game", "close_emulator", "sleep"}) || b.settings.Profiles[0].ScheduledPower {
		t.Fatal("wrong power settings", got)
	}
}

func TestGroupedDraftRecruitmentAndShopping(t *testing.T) {
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Resize(1160, 820)
	if !tt.HasText("3 次 · 自动确认 3、4 星") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "第 3 项 · 公开招募")
	click(t, tt, "增加招募次数")
	if !tt.HasText("4 次 · 自动确认 3、4 星") {
		t.Fatal("inactive row not subscribed after opening", tt.Texts())
	}
	click(t, tt, "时长")
	click(t, tt, "3 星 7:40")
	click(t, tt, "4 星 9:00")
	click(t, tt, "标签")
	if !tt.Checked("启用保留标签") {
		t.Fatal("imported tags should be active by default")
	}
	click(t, tt, "搜索全部参数")
	replace(t, tt, "搜索参数", "recruitment_time")
	if !tt.HasText("7 小时 40 分") || !tt.HasText("9 小时 00 分") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "返回分组")
	got, err := a.doc.Peek().queue().current().params()
	if err != nil || got["preserve_enabled"] != nil || !reflect.DeepEqual(got["recruitment_time"], map[string]any{"3": json.Number("460"), "4": json.Number("540")}) {
		t.Fatal(got, err)
	}
	click(t, tt, "第 5 项 · 信用收支")
	click(t, tt, "购物清单")
	click(t, tt, "优先购买常用选项")
	click(t, tt, "家具零件")
	click(t, tt, "完成")
	click(t, tt, "下移第 1 个优先购买项")
	got, err = a.doc.Peek().queue().current().params()
	if err != nil || got["blacklist"] != nil || !reflect.DeepEqual(got["buy_first"], []any{"龙门币", "招聘许可", "家具零件"}) {
		t.Fatal(got, err)
	}
}

func TestTargetFormsAndCancellation(t *testing.T) {
	b := newService()
	actions := b.actions()
	actions.ItemNames = func() map[string]string { return map[string]string{"30012": "固源岩", "30013": "固源岩组"} }
	actions.Stages = func(string, string, bool) []workbench.Stage {
		return []workbench.Stage{{Code: ""}, {Code: "1-7", Name: "暴君", Open: true}}
	}
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(1160, 820)
	click(t, tt, "第 2 项 · 理智作战")
	click(t, tt, "更多参数")
	waitText(t, tt, "添加掉落目标")
	click(t, tt, "添加掉落目标")
	click(t, tt, "查找材料")
	replace(t, tt, "搜索材料", "固源岩")
	click(t, tt, "选择材料 固源岩 30012")
	replace(t, tt, "掉落数量", "0")
	click(t, tt, "确认")
	if a.doc.Peek().changed() || !tt.HasText("正整数") {
		t.Fatal("invalid form committed", tt.Texts())
	}
	replace(t, tt, "掉落数量", "10")
	click(t, tt, "确认")
	if !tt.HasText("固源岩 × 10") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "添加掉落目标")
	replace(t, tt, "材料 ID", "30012")
	replace(t, tt, "掉落数量", "40")
	click(t, tt, "确认")
	if !tt.HasText("已添加该材料") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "取消")
	click(t, tt, "编辑第 1 个掉落目标")
	replace(t, tt, "掉落数量", "30")
	tt.Key(0, ui.KeyEscape)
	got, err := a.doc.Peek().queue().current().params()
	if err != nil || !reflect.DeepEqual(got["drops"], map[string]any{"30012": json.Number("10")}) {
		t.Fatal(got, err)
	}
	tt.Resize(360, 600)
	if !tt.HasText("固源岩 × 10") {
		t.Fatal("narrowing the window lost the edited target")
	}
	click(t, tt, "返回队列")
	click(t, tt, "添加任务")
	if err := tt.ChooseMenuItem("库存保持"); err != nil {
		t.Fatal(err)
	}
	waitText(t, tt, "添加库存目标")
	click(t, tt, "添加库存目标")
	click(t, tt, "查找材料")
	checkWidth(t, tt, 360)
	click(t, tt, "选择材料 固源岩 30012")
	click(t, tt, "选择库存关卡")
	if tt.HasText("使用当前关卡") {
		t.Fatal("stock needs a specific stage")
	}
	click(t, tt, "选择 1-7")
	replace(t, tt, "目标库存", "10")
	click(t, tt, "确认")
	checkWidth(t, tt, 360)
	if !tt.HasText("固源岩 × 10 · 1-7") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "返回队列")
	click(t, tt, "添加任务")
	if err := tt.ChooseMenuItem("干员养成"); err != nil {
		t.Fatal(err)
	}
	click(t, tt, "添加养成目标")
	checkWidth(t, tt, 360)
	replace(t, tt, "干员名称", "芬")
	click(t, tt, "精英一")
	click(t, tt, "技能 1 专精")
	click(t, tt, "专精 2")
	click(t, tt, "确认")
	got, err = a.doc.Peek().queue().current().params()
	if err != nil || !reflect.DeepEqual(got["plans"], []any{map[string]any{"name": "芬", "elite": json.Number("1"), "skill_mastery": []any{json.Number("2"), json.Number("0"), json.Number("0")}}}) {
		t.Fatal(got, err)
	}
}

func TestExecutionProgressSearchAndReturn(t *testing.T) {
	b := newService()
	run := exampleRun()
	run.ProfileID = b.settings.Profiles[0].ID
	run.Nodes[1].Task.ID = b.settings.Profiles[0].Tasks[1].ID
	run.Nodes[0].State = model.Skipped
	p := progressOf(run)
	if p.processed() != 1 || p.completed != 0 || p.skipped != 1 || p.next != "公开招募" || p.current != 2 {
		t.Fatal(p)
	}
	run.Started = time.Now().Add(-time.Minute)
	b.status.Execution, b.status.Busy = run, true
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Advance(time.Second)
	tt.Resize(360, 600)
	checkWidth(t, tt, 360)
	click(t, tt, "定位当前或失败步骤")
	click(t, tt, "搜索本次日志")
	tt.Type("设备")
	if !tt.HasText("设备已连接") || tt.HasText("理智消耗") {
		t.Fatal(tt.Texts())
	}
	tt.Resize(1060, 660)
	click(t, tt, "返回任务队列")
	click(t, tt, "查看执行进度")
	tt.Resize(360, 600)
	if !tt.HasText("设备已连接") || tt.HasText("理智消耗") || !tt.HasText("退出日志搜索") {
		t.Fatal("leaving the run or resizing cleared log search", tt.Texts())
	}
	replace(t, tt, "筛选日志", "找不到的行")
	if !tt.HasText("没有匹配的日志") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "退出日志搜索")
	click(t, tt, "复制全部")
	if tt.Clipboard() != strings.Join(run.Lines, "\n") {
		t.Fatal("search altered copied log")
	}
	click(t, tt, "返回任务队列")
	if !tt.HasExactText("执行中") {
		t.Fatal("running row missing", tt.Texts())
	}
	next := *run
	next.ProfileID = "other"
	b.status.Execution = &next
	a.statusChanged()
	tt.Advance(time.Second)
	if tt.HasExactText("执行中") {
		t.Fatal("different profile marked as running")
	}
	click(t, tt, "查看执行进度")
	if a.page.Peek() != executionPage {
		t.Fatal("return button ignored")
	}
}

func TestExecutionDisplaysResolvedShiftInsteadOfConfiguredIndex(t *testing.T) {
	b := newService()
	run := exampleRun()
	run.Nodes = run.Nodes[3:4]
	r := &run.Nodes[0]
	r.State = model.Running
	r.Task.Params["mode"], r.Task.Params["filename"], r.Task.Params["plan_index"], r.Task.Params["cycle_plan"] = 10000, "shift.json", 0, true
	b.status.Execution, b.status.Busy = run, true
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Advance(time.Second)
	click(t, tt, "节点 1")
	if tt.HasText("本次选中") || !tt.HasText("轮换起始班次") {
		t.Fatal(tt.Texts())
	}
	next := *run
	next.Nodes = slices.Clone(run.Nodes)
	next.Nodes[0].ShiftNumber = 3
	b.status.Execution = &next
	a.statusChanged()
	tt.Advance(time.Second)
	if !tt.HasText("本次第 3 班 · 成功后轮换") || !tt.HasText("本次选中") || !tt.HasExactText("第 3 班") || !tt.HasExactText("第 1 班") {
		t.Fatal("missed active plan or lost starting index", tt.Texts())
	}
}

func TestTimerScopeTracksServerDayAndEnabledTasks(t *testing.T) {
	b := newService()
	doc := load(b.snapshot())
	p := b.settings.Profiles[0]
	p.Tasks = p.Tasks[:3]
	for i, name := range []string{"周日任务", "周一任务", "已关闭任务"} {
		p.Tasks[i].Name = name
		p.Tasks[i].Enabled = i != 2
	}
	p.Tasks[0].Days = [7]bool{6: true}
	p.Tasks[1].Days = [7]bool{0: true}
	p.Device["client"] = "Official"
	local := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 28, 2, 10, 0, 0, local)
	fire := model.NewTimer("03:59")
	fire.Enabled = true
	if got := timerScope(doc, p, fire, now); got != "下次符合周计划 · 周日任务" {
		t.Fatal(got)
	}
	fire.Time = "04:00"
	if got := timerScope(doc, p, fire, now); got != "下次符合周计划 · 周一任务" {
		t.Fatal(got)
	}
	p.Device["client"] = "YoStarEN"
	if got := timerScope(doc, p, fire, now); got != "下次符合周计划 · 周日任务" {
		t.Fatal(got)
	}
	fire.TaskIDs = &[]string{p.Tasks[1].ID, p.Tasks[2].ID}
	if got := timerScope(doc, p, fire, now); !strings.Contains(got, "周计划均不匹配") {
		t.Fatal(got)
	}
	fire.Enabled = false
	if got := timerScope(doc, p, fire, now); got != "周一任务" {
		t.Fatal(got)
	}
}

func TestTimerClockAndSelectionShortcuts(t *testing.T) {
	for raw, want := range map[string]string{"730": "07:30", "0730": "07:30", "7：30": "07:30", " 21:57 ": "21:57", "24:60": "24:60"} {
		if got := timerClock(raw); got != want {
			t.Fatalf("%s => %s", raw, got)
		}
	}
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "定时计划")
	click(t, tt, "添加定时")
	tt.Resize(360, 600)
	replace(t, tt, "定时时间", "0005")
	click(t, tt, "定时−15分钟")
	if a.timerEdit.Peek().clock.Peek() != "23:50" {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "定时+15分钟")
	click(t, tt, "周末")
	click(t, tt, "只运行指定任务")
	click(t, tt, "全选")
	if !tt.HasText("已选 7 / 7") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "清空")
	click(t, tt, "保存定时")
	if !tt.HasText("至少选择一项任务") {
		t.Fatal(tt.Texts())
	}
	checkWidth(t, tt, 360)
	click(t, tt, "仅已启用")
	if !tt.HasText("已选 5 / 7") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "保存定时")
	got := b.settings.Profiles[0].Timers[1]
	if got.Enabled || got.Time != "00:05" || daySummary(got.Days) != "周末" || got.TaskIDs == nil || len(*got.TaskIDs) != 5 {
		t.Fatal(got)
	}
}

func TestExecutionEditMatchingTaskAcrossLayouts(t *testing.T) {
	b := newService()
	p := &b.settings.Profiles[0]
	p.Tasks = []model.Task{model.NewTask("Fight"), model.NewTask("Fight")}
	p.Tasks[0].Name, p.Tasks[1].Name = "同名", "同名"
	// Source order and current order differ, with duplicate labels.
	run := exampleRun()
	run.ProfileID = p.ID
	run.Started = time.Now().Add(-5 * time.Minute)
	run.Nodes = run.Nodes[1:2]
	run.Nodes[0].Task.ID = p.Tasks[1].ID
	run.Nodes[0].Task.Name = "同名"
	run.Nodes[0].Started = time.Now().Add(-2 * time.Minute)
	b.status.Busy, b.status.Execution = true, run
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Advance(time.Second)
	tt.Resize(360, 600)
	click(t, tt, "节点 1")
	checkWidth(t, tt, 360)
	if !tt.HasText("02:") || !tt.HasText("已用 05:") || !tt.HasExactText("CE-6") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "去队列编辑")
	if a.doc.Peek().queue().current().task.ID != p.Tasks[1].ID || !tt.HasText("返回队列") {
		t.Fatal("opened wrong task", tt.Texts())
	}
	replace(t, tt, "任务别名", "下次作战")
	click(t, tt, "保存")
	click(t, tt, "查看执行进度")
	if tt.HasText("下次作战") || !tt.HasText("本次配置（只读）") {
		t.Fatal("edited an execution snapshot", tt.Texts())
	}
	tt.Resize(1100, 700)
	checkWidth(t, tt, 1100)
	next := *run
	next.ID, next.ProfileID = model.NewID(), model.NewID()
	b.status.Execution = &next
	a.statusChanged()
	tt.Advance(time.Second)
	click(t, tt, "节点 1")
	if tt.HasText("去队列编辑") {
		t.Fatal("offered to edit another profile's task")
	}
}

func TestNavigationAtMinimumHeight(t *testing.T) {
	b := newService()
	_, tt := mount(t, b.snapshot(), b.actions())
	tt.SetTitleBar(ui.TitleBar{Left: 80, Height: 66, Bottom: 40})
	for _, w := range []float32{900, 1059, 1060, 1344} {
		tt.Resize(w, 600)
		for _, p := range pages {
			r := find(t, tt, p.label)
			if r.Y < 70 || r.Y+r.H > 560 {
				t.Errorf("%g: %s overlaps title or status bar %v", w, p.label, r)
			}
		}
		checkWidth(t, tt, w)
	}
}

func TestCompactTaskGroupsFitMinimumWidth(t *testing.T) {
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.SetTitleBar(ui.TitleBar{Left: 80, Height: 66, Bottom: 40})
	tt.Resize(360, 600)
	for _, k := range a.doc.Peek().base.Kinds {
		click(t, tt, "添加任务")
		if err := tt.ChooseMenuItem(k.Name); err != nil {
			t.Fatal(err)
		}
		d := a.doc.Peek().queue().current()
		if d.task.Kind != k.ID {
			t.Fatalf("missing editor for %s", k.Name)
		}
		count := max(len(parameterGroups[k.ID]), 1)
		switch k.ID {
		case "Infrast":
			count = 4
		case "Fight":
			count = 2
		}
		for i := 0; i < count; i++ {
			d.tab.Set(i)
			tt.Frame()
			checkWidth(t, tt, 360)
		}
		click(t, tt, "返回队列")
	}
}

func TestInactiveInvalidFieldsStayReachable(t *testing.T) {
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "第 4 项 · 基建换班")
	replace(t, tt, "心情阈值", "1.2")
	click(t, tt, "轮换")
	click(t, tt, "保存")
	if !a.status.Peek().failed || !tt.HasText("心情阈值") {
		t.Fatal("mode change hid invalid input", tt.Texts())
	}
	click(t, tt, "30%")
	click(t, tt, "第 3 项 · 公开招募")
	tt.Scroll(ui.Point{X: 760, Y: 360}, 0, 2000)
	click(t, tt, "使用加急许可")
	tt.Scroll(ui.Point{X: 760, Y: 360}, 0, 2000)
	replace(t, tt, "加急次数", "bad")
	click(t, tt, "使用加急许可")
	tt.Scroll(ui.Point{X: 760, Y: 360}, 0, -2000)
	click(t, tt, "时长")
	click(t, tt, "定时计划")
	click(t, tt, "保存")
	if !a.status.Peek().failed || a.page.Peek() != queuePage || !tt.HasText("加急次数") {
		t.Fatal("disabled option blocked a save without a path to recovery", tt.Texts())
	}
	replace(t, tt, "加急次数", "")
	click(t, tt, "保存")
	if a.status.Peek().failed || a.doc.Peek().changed() {
		t.Fatal("could not correct invalid fields", tt.Texts())
	}
}
