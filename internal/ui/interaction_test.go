package ui

import (
	"encoding/json"
	"reflect"
	"runtime"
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
