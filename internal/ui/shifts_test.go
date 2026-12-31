package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/shift"
	"github.com/keleus/maa-mygo/internal/workbench"
)

const shiftData = `{"title":"三班轮换","plans":[
{"name":"早班","period":[["07:00","14:59"]],"rooms":{"Mfg":[{"operators":["测试干员"]}]}},
{"name":"晚班","period":[["15:00","22:59"]]},
{"name":"夜班","period":[["23:00","06:59"]]}],"extension":9007199254740993}`

func shiftFixture(t *testing.T) (*fakeService, workbench.Actions, string) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "custom_infrast", "shift.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(shiftData), 0600); err != nil {
		t.Fatal(err)
	}
	b := newService()
	actions := b.actions()
	actions.Shifts = workbench.NewShiftLibrary(home)
	return b, actions, path
}

func TestShiftTableFlow(t *testing.T) {
	b, actions, original := shiftFixture(t)
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(1160, 800)
	click(t, tt, "第 4 项 · 基建换班")
	d := a.doc.Peek().queue().current()
	if d.changed() || tt.HasText("排班表路径") {
		t.Fatal("opening the inspector materialized defaults or raw fields")
	}
	click(t, tt, "排班表")
	click(t, tt, "选择排班表")
	waitText(t, tt, "三班轮换")
	click(t, tt, "本地副本")
	click(t, tt, "使用排班表 三班轮换")
	waitText(t, tt, "固定方案")
	click(t, tt, "方案 2 · 晚班")
	click(t, tt, "成功后轮换")
	waitText(t, tt, "下一班「晚班」")
	click(t, tt, "按时段")
	if !tt.HasText("当前匹配") || !tt.HasText("次日") || d.fields["cycle_plan"].flag.Peek() || !d.fields["plan_by_time"].flag.Peek() {
		t.Fatal("automatic selection and cycle must be mutually exclusive", tt.Texts())
	}
	click(t, tt, "编辑时段")
	waitText(t, tt, "锁定间隔")
	click(t, tt, "＋15 分钟")
	if !tt.HasExactText("07:15") || !tt.HasExactText("23:15") {
		t.Fatal(tt.Texts())
	}
	replace(t, tt, "第 1 班时段 1 开始", "10:0")
	if !tt.HasExactText("15:15") || !tt.HasText("时间无效") {
		t.Fatal("incomplete edit moved another shift", tt.Texts())
	}
	replace(t, tt, "第 1 班时段 1 开始", "08:00")
	if !tt.HasExactText("16:00") {
		t.Fatal("linked edit missed second shift", tt.Texts())
	}
	click(t, tt, "锁定间隔")
	replace(t, tt, "第 1 班时段 1 开始", "08:15")
	if !tt.HasExactText("16:00") || !tt.HasText("空档 15 分钟") {
		t.Fatal("unlinked edit", tt.Texts())
	}
	click(t, tt, "给第 1 班添加时段")
	click(t, tt, "删除第 1 班时段 2")
	click(t, tt, "另存并使用")
	waitText(t, tt, "已另存排班表")
	if raw, err := os.ReadFile(original); err != nil || string(raw) != shiftData {
		t.Fatal("source file was overwritten")
	}
	key := d.fields["filename"].value.Peek()
	if key == original || filepath.Dir(key) != filepath.Dir(original) {
		t.Fatal("not an independent copy", key)
	}
	if raw, err := os.ReadFile(key); err != nil || !strings.Contains(string(raw), "9007199254740993") || !strings.Contains(string(raw), "测试干员") {
		t.Fatal("lost room data or extensions", err)
	}
	if b.settings.Profiles[0].Tasks[3].Params["filename"] != nil {
		t.Fatal("saved queue changed before global save")
	}
	click(t, tt, "保存")
	got := b.settings.Profiles[0].Tasks[3].Params
	if got["filename"] != key || got["plan_by_time"] != true || got["cycle_plan"] == true || a.doc.Peek().changed() {
		t.Fatal("saved wrong plan", got)
	}
}

func TestFacilitySelectionAndScheduleCancel(t *testing.T) {
	b, actions, path := shiftFixture(t)
	p := b.settings.Profiles[0].Tasks[3].Params
	p["filename"], p["mode"], p["plan_by_time"] = path, 10000, true
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(1160, 820)
	click(t, tt, "第 4 项 · 基建换班")
	waitText(t, tt, "编辑时段")
	click(t, tt, "编辑时段")
	waitText(t, tt, "锁定间隔")
	click(t, tt, "−1 小时")
	tt.Key(0, ui.KeyEscape)
	if a.doc.Peek().changed() || a.modal() {
		t.Fatal("cancelling time edit changed the task")
	}
	click(t, tt, "设施")
	click(t, tt, "制造站")
	click(t, tt, "选择常用设施")
	click(t, tt, "下移第 1 个设施")
	got, err := a.doc.Peek().queue().current().params()
	want := []any{"Power", "Trade", "Control", "Reception", "Office", "Dorm", "Mfg"}
	if err != nil || !reflect.DeepEqual(got["facility"], want) {
		t.Fatal(got, err)
	}
	click(t, tt, "宿舍")
	click(t, tt, "宿舍与会客")
	if tt.HasText("智能休息") || !tt.HasText("收取留言板信用") {
		t.Fatal(tt.Texts())
	}
}

func TestShiftCoverageMatchesRuntime(t *testing.T) {
	_, actions, path := shiftFixture(t)
	table, err := actions.Shifts.Preview(path)
	if err != nil {
		t.Fatal(err)
	}
	end, _ := shift.ParseTime("15:30:09", true)
	table.Plans[0].Periods[0][1] = end
	d := shiftCoverage(table)
	if d.overlaps != 31 || d.gaps != 0 {
		t.Fatal(d.overlaps, d.gaps)
	}
	for m, owner := range d.owner {
		index, _ := table.Select(time.Date(2026, 12, 29, m/60, m%60, 59, 0, time.Local))
		if owner != index+1 {
			t.Fatal(m, owner, index)
		}
	}
}

func TestShiftCombinedRoomAndTimeDraft(t *testing.T) {
	b, actions, original := shiftFixture(t)
	const source = `{"title":"三班模板","description":"模板用法","author":"作者","plans":[
		{"name":"A+B 16H", "description":"长班", "rooms":{"trading":[{"operators":["甲","乙"],"skip":false,"autofill":false,"product":"LMD","id":9007199254740993}],"power":[{"operators":["丙"]}]}},
		{"name":"A+C 4H", "rooms":{"trading":[{"operators":["乙"],"skip":false}]}},
		{"name":"B+C 4H"}]}`
	if err := os.WriteFile(original, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	p := b.settings.Profiles[0].Tasks[3].Params
	p["mode"], p["filename"] = 10000, original
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(1160, 800)
	click(t, tt, "第 4 项 · 基建换班")
	waitText(t, tt, "编辑时段")
	click(t, tt, "编辑时段")
	waitText(t, tt, "均分全天")
	click(t, tt, "均分全天")
	if !tt.HasExactText("07:59") || !tt.HasExactText("16:00") || !tt.Checked("锁定间隔") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "房间与干员")
	replace(t, tt, "贸易站 1干员", "应放弃")
	click(t, tt, "跳过贸易站 1")
	click(t, tt, "重置")
	if tt.HasText("应放弃") || tt.Checked("跳过贸易站 1") || !tt.HasText("甲, 乙") {
		t.Fatal("room reset missed", tt.Texts())
	}
	click(t, tt, "班次时段")
	click(t, tt, "按 16 / 4 / 4 小时生成")
	replace(t, tt, "排班表副本名", "../路径")
	if !tt.HasText("副本名限") {
		t.Fatal("unsafe label accepted", tt.Texts())
	}
	replace(t, tt, "排班表副本名", "工作日早班")
	click(t, tt, "＋1 小时")
	click(t, tt, "另存后选班规则")
	click(t, tt, "按时段")
	click(t, tt, "房间与干员")
	replace(t, tt, "搜索房间或干员", "不在表内")
	if !tt.HasText("没有匹配的房间") {
		t.Fatal(tt.Texts())
	}
	replace(t, tt, "搜索房间或干员", "甲")
	if tt.HasExactText("发电站 1") {
		t.Fatal(tt.Texts())
	}
	replace(t, tt, "贸易站 1干员", "丁，戊, 乙")
	click(t, tt, "贸易站 1自动补位")
	replace(t, tt, "搜索房间或干员", "")
	click(t, tt, "选择编辑班次")
	click(t, tt, "2 · A+C 4H")
	replace(t, tt, "贸易站 1干员", "丙")
	click(t, tt, "跳过贸易站 1")
	tt.Resize(360, 600)
	checkWidth(t, tt, 360)
	click(t, tt, "班次时段")
	if !tt.HasExactText("01:00") || !tt.HasExactText("16:59") || !tt.HasExactText("00:59") {
		t.Fatal(tt.Texts())
	}
	checkWidth(t, tt, 360)
	click(t, tt, "另存并使用")
	waitText(t, tt, "已另存排班表")
	waitText(t, tt, "当前匹配")
	if !tt.HasText("返回队列") || b.settings.Profiles[0].Tasks[3].Params["filename"] != original {
		t.Fatal("lost inspector or saved before explicit commit", tt.Texts())
	}
	key := a.doc.Peek().queue().current().fields["filename"].value.Peek()
	copy, err := actions.Shifts.Open(key)
	if err != nil {
		t.Fatal(err)
	}
	rows := copy.Staffing().Plans
	if copy.Table.Title != "工作日早班" || !strings.Contains(string(copy.Original()), `"title":"三班模板"`) {
		t.Fatal("local label should not overwrite author metadata", copy.Table.Title)
	}
	local := actions.Shifts.List(t.Context())
	if len(local) != 2 || local[0].Name != "工作日早班" && local[1].Name != "工作日早班" {
		t.Fatal("missing local label", local)
	}
	if !reflect.DeepEqual(rows[0].Rooms[0].Operators, []string{"丁", "戊", "乙"}) || !rows[0].Rooms[0].Autofill || !rows[1].Rooms[0].Skip || rows[1].Rooms[0].Operators[0] != "丙" || !strings.Contains(string(copy.Original()), "9007199254740993") {
		t.Fatal(rows)
	}
	if coverage := shiftCoverage(&copy.Table); coverage.gaps+coverage.overlaps != 0 || coverage.owner[0] != 3 || coverage.owner[60] != 1 {
		t.Fatal("bad generated coverage")
	}
	click(t, tt, "保存")
	got := b.settings.Profiles[0].Tasks[3].Params
	if got["filename"] != key || got["plan_by_time"] != true || got["cycle_plan"] == true {
		t.Fatal(got)
	}
	if raw, err := os.ReadFile(original); err != nil || string(raw) != source {
		t.Fatal("original overwritten", err)
	}
}

func TestShiftImportPathAndDiscard(t *testing.T) {
	b, actions, path := shiftFixture(t)
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(360, 600)
	click(t, tt, "第 4 项 · 基建换班")
	click(t, tt, "排班表")
	click(t, tt, "选择排班表")
	waitText(t, tt, "三班轮换")
	checkWidth(t, tt, 360)
	replace(t, tt, "搜索排班表", "不存在的名称")
	if !tt.HasText("没有匹配的排班表") {
		t.Fatal(tt.Texts())
	}
	replace(t, tt, "排班表路径", path+".missing")
	click(t, tt, "导入")
	waitText(t, tt, "找不到排班表")
	if a.doc.Peek().queue().current().fields["filename"].value.Peek() != "" {
		t.Fatal("failed import changed selection")
	}
	click(t, tt, "取消")
	click(t, tt, "选择排班表")
	replace(t, tt, "排班表路径", path)
	click(t, tt, "导入")
	waitText(t, tt, "已导入排班表副本")
	key := a.doc.Peek().queue().current().fields["filename"].value.Peek()
	if key == path || key == "" {
		t.Fatal("not a separate copy")
	}
	click(t, tt, "放弃")
	click(t, tt, "放弃更改")
	if raw, err := os.ReadFile(key); err != nil || string(raw) != shiftData || b.settings.Profiles[0].Tasks[3].Params["filename"] != nil {
		t.Fatal("discard lost an explicit copy or retained task reference", err)
	}
}

func TestShiftPresetSafety(t *testing.T) {
	table := &shift.Table{Plans: []shift.Plan{{Name: "A 7H"}, {Name: "B 5 h"}, {Name: "C"}, {Name: "D 5H"}}}
	staff := shift.Staffing{Plans: []shift.StaffingPlan{{Description: "7h"}, {}, {Description: "第 3 班 7h"}, {}}}
	if got := labelledHours(table, staff); !reflect.DeepEqual(got, []int{7, 5, 7, 5}) {
		t.Fatal(got)
	}
	for _, invalid := range []string{"7h 10h", "153", "12H", "0h", "7.5H", "7hour"} {
		table.Plans[2].Name = invalid
		if labelledHours(table, shift.Staffing{}) != nil {
			t.Fatal("unexpected duration", invalid)
		}
	}
	table.Plans[2].Name = "C 7H"
	staff.Plans[2].Description = "8H"
	if labelledHours(table, staff) != nil {
		t.Fatal("contradictory durations")
	}
	e := newShiftEditor(&shiftDocument{draft: &shift.Draft{Table: shift.Table{Plans: make([]shift.Plan, 7)}}}, 0)
	e.fillDay(nil)
	day := shiftCoverage(&e.draft.Table)
	if day.gaps != 0 || day.overlaps != 0 || day.owner[0] != 1 || day.owner[1439] != 7 {
		t.Fatal("rounding left an uncovered minute")
	}
}

func TestShiftFillDayGapsUI(t *testing.T) {
	b, actions, original := shiftFixture(t)
	const narrow = `{"title":"一图流三换","plans":[
		{"name":"A班","period":[["08:00","10:00"]]},
		{"name":"B班","period":[["14:00","16:00"]]},
		{"name":"C班","period":[["20:00","22:00"]]}
	]}`
	if err := os.WriteFile(original, []byte(narrow), 0600); err != nil {
		t.Fatal(err)
	}
	p := b.settings.Profiles[0].Tasks[3].Params
	p["mode"], p["filename"], p["plan_by_time"] = 10000, original, true
	a, tt := mount(t, b.snapshot(), actions)
	tt.Resize(1160, 800)
	click(t, tt, "第 4 项 · 基建换班")
	waitText(t, tt, "编辑时段")
	click(t, tt, "编辑时段")
	waitText(t, tt, "无缝填满全天")
	countText := func(needle string) int {
		n := 0
		for _, text := range tt.Texts() {
			if strings.Contains(text, needle) {
				n++
			}
		}
		return n
	}
	if countText("空档 1077 分钟") != 2 {
		t.Fatal("expected gap warning in both inspector and dialog", tt.Texts())
	}
	tt.Resize(360, 600)
	checkWidth(t, tt, 360)
	click(t, tt, "无缝填满全天")
	if !tt.HasExactText("13:59") || !tt.HasExactText("19:59") || !tt.HasExactText("07:59") {
		t.Fatal("expected seamless end times", tt.Texts())
	}
	if countText("空档") != 1 || tt.HasText("重叠") {
		t.Fatal("dialog gap or overlap remained after seamless fill", tt.Texts())
	}
	// Duplicate start time reports an error without corrupting the fields.
	click(t, tt, "锁定间隔")
	replace(t, tt, "第 2 班时段 1 开始", "08:00")
	click(t, tt, "无缝填满全天")
	if !tt.HasText("存在相同的开始时间") {
		t.Fatal("expected duplicate start error", tt.Texts())
	}
	replace(t, tt, "第 2 班时段 1 开始", "14:00")
	click(t, tt, "无缝填满全天")
	click(t, tt, "另存并使用")
	waitText(t, tt, "已另存排班表")
	waitText(t, tt, "当前匹配")
	if tt.HasText("空档") || tt.HasText("重叠") {
		t.Fatal("saved table still reported gaps or overlaps", tt.Texts())
	}
	key := a.doc.Peek().queue().current().fields["filename"].value.Peek()
	saved, err := actions.Shifts.Preview(key)
	if err != nil {
		t.Fatal(err)
	}
	day := shiftCoverage(saved)
	if day.gaps != 0 || day.overlaps != 0 || day.owner[16*60+30] != 2 {
		t.Fatalf("saved coverage = %+v, want 0 gaps/overlaps and 16:30 -> plan 2", day)
	}
}
