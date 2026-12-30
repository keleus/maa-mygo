package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
)

func checkWidth(t *testing.T, tt *ui.Tester, width float32) {
	t.Helper()
	for _, el := range tt.AccessAll() {
		r := el.UnclippedBounds
		if r.X < -1 || r.X+r.W > width+1 || (!el.Offscreen && el.Bounds.W+1 < r.W) {
			t.Errorf("%q clipped horizontally: %v vs %v", el.Name, r, el.Bounds)
		}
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
