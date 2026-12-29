package ui

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/calendar"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func TestStageDropdownStaysInPlace(t *testing.T) {
	for _, width := range []float32{360, 900, 1160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			b := newService()
			actions := b.actions()
			actions.Stages = func(string, string, bool) []workbench.Stage {
				return []workbench.Stage{{Code: "R8-11", Open: true}}
			}
			_, tt := mount(t, b.snapshot(), actions)
			tt.Resize(width, 700)
			click(t, tt, "第 2 项 · 理智作战")
			click(t, tt, "1-7")
			click(t, tt, "R8-11")
			// The selected text fills the trigger up to the chevron in both modes.
			before := find(t, tt, "R8-11")
			for _, label := range []string{"备选关卡", "添加关卡", "备选关卡", "备选关卡"} {
				click(t, tt, label)
				if after := find(t, tt, "R8-11"); after != before {
					t.Fatalf("%s moved the first stage from %v to %v", label, before, after)
				}
			}
		})
	}
}

func TestTaskSelectorsAndSteps(t *testing.T) {
	a, tt := mount(t, sample(), workbench.Actions{})
	click(t, tt, "自动")
	click(t, tt, "3 连战")
	click(t, tt, "不使用")
	click(t, tt, "2 天内到期")
	click(t, tt, "增加作战次数")
	click(t, tt, "减少理智药上限")
	click(t, tt, "增加源石上限")
	d := a.doc.Peek().queue().current()
	params, err := d.params()
	if err != nil || params["series"] != 3 || params["medicine_expire_days"] != 2 || params["times"] != 3 || params["medicine"] != 0 || params["stone"] != 1 {
		t.Fatalf("controls wrote incorrect parameters: %v, %v", params, err)
	}
	replace(t, tt, "作战次数", "")
	click(t, tt, "增加作战次数")
	if d.fields["times"].text() != "1" {
		t.Fatal("stepping from unlimited didn't start at one")
	}
	click(t, tt, "第 2 项 · 同名")
	click(t, tt, "默认")
	if !tt.HasExactText("10 连战") {
		t.Fatal("series dropdown didn't open")
	}
	tt.Key(0, ui.KeyEscape)
	if a.doc.Peek().queue().current().changed() {
		t.Fatal("opening a menu wrote a missing default")
	}
}

func TestRecruitStarsAndTaskModes(t *testing.T) {
	initial := sample()
	initial.Profiles[0].Tasks = []workbench.Task{
		{ID: taskA, Kind: "Recruit", Name: "公招", Params: map[string]any{"select": []any{4, 5}, "confirm": []any{3}}},
		{ID: taskB, Kind: "Reclamation", Name: "生息", Params: map[string]any{"theme": "Tales", "mode": json.Number("1")}},
	}
	a, tt := mount(t, initial, workbench.Actions{})
	click(t, tt, "选择标签的星级 6 星")
	click(t, tt, "自动确认星级 3 星")
	params, err := a.doc.Peek().queue().current().params()
	if err != nil || !reflect.DeepEqual(params["select"], []any{4, 5, 6}) || !reflect.DeepEqual(params["confirm"], []any{}) || catalog.Validate("Recruit", params) != nil {
		t.Fatalf("invalid recruit params: %v, %v", params, err)
	}
	click(t, tt, "第 2 项 · 生息")
	click(t, tt, "沙洲遗闻")
	click(t, tt, "重启锚点")
	click(t, tt, "RA-1")
	click(t, tt, "RA-15")
	params, err = a.doc.Peek().queue().current().params()
	if err != nil || params["mode"] != 32 || params["theme"] != "RelaunchAnchor" {
		t.Fatalf("invalid mode after theme change: %v, %v", params, err)
	}
}

func TestStageDropdownAndBackups(t *testing.T) {
	b := newService()
	actions := b.actions()
	var clients []string
	actions.Stages = func(client, query string, onlyOpen bool) []workbench.Stage {
		clients = append(clients, client)
		var rows []workbench.Stage
		for _, stage := range (*calendar.Catalog)(nil).Search(client, time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC), query, calendar.SearchOptions{AllowLast: true, OnlyOpen: onlyOpen}) {
			rows = append(rows, workbench.Stage{Code: stage.Code, Name: stage.Label, Detail: stage.Info, Open: !stage.Closed})
		}
		return rows
	}
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(1160, 774)
	click(t, tt, "第 2 项 · 理智作战")
	doc := a.doc.Peek()
	d := doc.queue().current()
	doc.settings.profiles[doc.queue().profile.ID].text["client"].Set("YoStarEN")
	tt.Frame()
	if len(clients) != 0 {
		t.Fatal("stage index loaded before the menu was opened")
	}
	click(t, tt, "1-7")
	if len(clients) == 0 || clients[0] != "YoStarEN" || !tt.HasExactText("当前 / 上次") {
		t.Fatalf("dropdown did not use the draft client: %v, %v", clients, tt.Texts())
	}
	click(t, tt, "R8-11")
	if d.stages.rows.Peek()[0].Peek() != "R8-11" {
		t.Fatal("dropdown did not update primary stage")
	}
	if tt.HasExactText("添加关卡") {
		t.Fatal("single-stage mode shows the candidate list")
	}
	click(t, tt, "备选关卡")
	click(t, tt, "添加关卡")
	click(t, tt, "搜索第 2 个候选关卡")
	tt.Type("ap-5")
	click(t, tt, "选择 AP-5")
	click(t, tt, "添加关卡")
	click(t, tt, "搜索第 3 个候选关卡")
	tt.Type("ex-99")
	tt.Key(0, ui.KeyEnter)
	first, third := find(t, tt, "拖动第 1 个候选关卡"), find(t, tt, "拖动第 3 个候选关卡")
	dest := ui.Point{X: first.Center().X, Y: first.Y + 5}
	tt.Press(third.Center(), 0)
	tt.MoveTo(dest)
	tt.Key(0, ui.KeyEscape)
	tt.Release(dest)
	if d.stages.rows.Peek()[0].Peek() != "R8-11" {
		t.Fatal("cancelled drag changed stage order")
	}
	tt.Drag(third.Center(), dest)
	params, err := d.params()
	if err != nil || params["stage"] != "EX-99" || !reflect.DeepEqual(params["backup_stages"], []any{"R8-11", "AP-5"}) {
		t.Fatalf("wrong order: %v, %v", params, err)
	}
	click(t, tt, "AP-5")
	click(t, tt, "CE-6")
	click(t, tt, "移除第 1 个候选关卡")
	params, err = d.params()
	if err != nil || params["stage"] != "R8-11" || !reflect.DeepEqual(params["backup_stages"], []any{"CE-6"}) {
		t.Fatalf("deleting first row didn't promote next: %v, %v", params, err)
	}
	click(t, tt, "备选关卡")
	params, err = d.params()
	if err != nil || params["stage"] != "R8-11" || params["backup_stages"] != nil || tt.HasExactText("添加关卡") {
		t.Fatalf("single-stage mode retained extra stages: %v, %v", params, err)
	}
	click(t, tt, "备选关卡")
	click(t, tt, "移除第 2 个候选关卡")
	params, err = d.params()
	if err != nil || !reflect.DeepEqual(params["backup_stages"], []any{}) || doc != a.doc.Peek() {
		t.Fatalf("last row lost mode or saved the draft: %v, %v", params, err)
	}
	click(t, tt, "保存")
	click(t, tt, "第 2 项 · 理智作战")
	if !tt.HasExactText("添加关卡") || a.doc.Peek().changed() {
		t.Fatal("single candidate did not reopen in alternate mode")
	}
	click(t, tt, "备选关卡")
	click(t, tt, "R8-11")
	click(t, tt, "当前 / 上次")
	params, err = a.doc.Peek().queue().current().params()
	if err != nil || params["stage"] != nil || params["backup_stages"] != nil {
		t.Fatalf("clear failed: %v, %v", params, err)
	}
}

func TestExistingStagePlanRoundTrip(t *testing.T) {
	initial := sample()
	params := initial.Profiles[0].Tasks[0].Params
	params["stage"] = "CE"
	params["backup_stages"] = []any{"AP", "", "1-7"}
	var saved workbench.Snapshot
	a, tt := mount(t, initial, workbench.Actions{
		Save:   func(s workbench.Snapshot) (workbench.Snapshot, error) { saved = s; return s, nil },
		Stages: func(string, string, bool) []workbench.Stage { return nil },
	})
	tt.Resize(1160, 774)
	if !tt.Checked("备选关卡") || a.doc.Peek().changed() || !tt.HasExactText("当前 / 上次") {
		t.Fatalf("existing stages not restored: %v", tt.Texts())
	}
	if !tt.HasText("排在它后面的关卡不会被选中") {
		t.Fatal("current stage hides a later choice without warning")
	}
	click(t, tt, "编辑 JSON")
	click(t, tt, "返回表单")
	click(t, tt, "更多参数")
	click(t, tt, "作战设置")
	if a.doc.Peek().changed() {
		t.Fatal("opening tabs changed existing order")
	}
	first, second := find(t, tt, "拖动第 1 个候选关卡"), find(t, tt, "拖动第 2 个候选关卡")
	tt.Drag(first.Center(), ui.Point{X: second.Center().X, Y: second.Y + second.H - 5})
	click(t, tt, "保存")
	got := saved.Profiles[0].Tasks[0].Params
	if got["stage"] != "AP" || !reflect.DeepEqual(got["backup_stages"], []any{"CE", "", "1-7"}) || !reflect.DeepEqual(got["unknown"], params["unknown"]) {
		t.Fatalf("lost stages or extensions: %v", got)
	}
	click(t, tt, "备选关卡")
	click(t, tt, "保存")
	got = saved.Profiles[0].Tasks[0].Params
	if got["stage"] != "AP" || got["backup_stages"] != nil || tt.Checked("备选关卡") {
		t.Fatalf("single mode kept candidates: %v", got)
	}
}
