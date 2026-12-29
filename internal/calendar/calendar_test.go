package calendar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
)

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func mondayResetCN() time.Time {
	// 2026-12-28 04:00:00 +08:00 == 2026-12-27 20:00:00 UTC (Monday in CN/Bilibili/txwy)
	return time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)
}

func TestTimezonesAndCrossDayBoundaries(t *testing.T) {
	monCN := mondayResetCN()

	cases := []struct {
		name        string
		now         time.Time
		client      string
		wantDate    string
		wantWeekday int
	}{
		{
			name:        "Official exact 04:00 Monday",
			now:         monCN,
			client:      "Official",
			wantDate:    "2026-12-28",
			wantWeekday: 0,
		},
		{
			name:        "Official 1s before 04:00 is still Sunday",
			now:         monCN.Add(-time.Second),
			client:      "Official",
			wantDate:    "2026-12-27",
			wantWeekday: 6,
		},
		{
			name:        "Non-UTC caller timezone produces identical game day",
			now:         monCN.In(time.FixedZone("America/New_York", -5*3600)),
			client:      "Official",
			wantDate:    "2026-12-28",
			wantWeekday: 0,
		},
		{
			name:        "Bilibili shares UTC+8 reset",
			now:         monCN,
			client:      "Bilibili",
			wantDate:    "2026-12-28",
			wantWeekday: 0,
		},
		{
			name:        "txwy shares UTC+8 reset",
			now:         monCN.Add(-time.Second),
			client:      "txwy",
			wantDate:    "2026-12-27",
			wantWeekday: 6,
		},
		{
			name:        "YoStarJP 04:00 reset is 19:00 UTC",
			now:         time.Date(2026, 12, 27, 19, 0, 0, 0, time.UTC),
			client:      "YoStarJP",
			wantDate:    "2026-12-28",
			wantWeekday: 0,
		},
		{
			name:        "YoStarKR 1s before 04:00 is Sunday",
			now:         time.Date(2026, 12, 27, 18, 59, 59, 0, time.UTC),
			client:      "YoStarKR",
			wantDate:    "2026-12-27",
			wantWeekday: 6,
		},
		{
			name:        "YoStarEN uses UTC-7 so CN Monday 04:00 is still EN Sunday",
			now:         monCN,
			client:      "YoStarEN",
			wantDate:    "2026-12-27",
			wantWeekday: 6,
		},
		{
			name:        "YoStarEN 04:00 Monday is 11:00 UTC",
			now:         time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC),
			client:      "YoStarEN",
			wantDate:    "2026-12-28",
			wantWeekday: 0,
		},
		{
			name:        "YoStarEN 1s before 04:00 Monday is still Sunday",
			now:         time.Date(2026, 12, 28, 10, 59, 59, 0, time.UTC),
			client:      "YoStarEN",
			wantDate:    "2026-12-27",
			wantWeekday: 6,
		},
		{
			name:        "Leap day before 04:00 stays Feb 29",
			now:         time.Date(2028, 2, 29, 19, 59, 59, 0, time.UTC), // 2028-03-01 03:59:59 +08
			client:      "Official",
			wantDate:    "2028-02-29",
			wantWeekday: 1, // Tuesday
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotDay := GameDay(tc.now, tc.client).Format(time.DateOnly)
			if gotDay != tc.wantDate {
				t.Fatalf("GameDay = %s, want %s", gotDay, tc.wantDate)
			}
			if gotWD := Weekday(tc.now, tc.client); gotWD != tc.wantWeekday {
				t.Fatalf("Weekday = %d, want %d", gotWD, tc.wantWeekday)
			}
		})
	}

	// Due checks across 04:00 daily and ISO weekly boundaries.
	beforeReset := monCN.Add(-time.Second)
	if !Due(monCN, nil, "Official", "daily") {
		t.Fatal("nil last should always be due")
	}
	if Due(beforeReset, &beforeReset, "Official", "daily") {
		t.Fatal("same game day should not be due")
	}
	if !Due(monCN, &beforeReset, "Official", "daily") {
		t.Fatal("crossing 04:00 should be due daily")
	}
	if !Due(monCN, &beforeReset, "Official", "weekly") {
		t.Fatal("crossing Sunday->Monday 04:00 should be due weekly")
	}
	laterMon := monCN.Add(10 * time.Hour)
	if Due(laterMon, &monCN, "Official", "weekly") {
		t.Fatal("same ISO week should not be due weekly")
	}
	tue := monCN.Add(24 * time.Hour)
	if Due(tue, &monCN, "Official", "weekly") {
		t.Fatal("Tuesday after Monday in same ISO week should not be due weekly")
	}
	if !Due(tue, &monCN, "Official", "always") {
		t.Fatal("unknown interval should default to due")
	}
}

func TestStageRotationEventsAndLayerPrecedence(t *testing.T) {
	core := t.TempDir()
	res := t.TempDir()
	ota := t.TempDir()

	writeFixture(t, core, "gui/StageActivityV2.json", `{
		"Official": {
			"sideStoryStage": {
				"old": {
					"Activity": {"UtcStartTime": "2026/12/26 00:00:00", "UtcExpireTime": "2026/12/29 00:00:00"},
					"Stages": [{"Value": "OLD-1"}]
				}
			}
		}
	}`)
	writeFixture(t, res, "gui/StageActivityV2.json", `{
		"Official": {
			"resourceCollection": {"UtcStartTime": "2026/12/28 00:00:00", "UtcExpireTime": "2026/12/28 12:00:00"},
			"sideStoryStage": {
				"x": {
					"Activity": {"UtcStartTime": "2026/12/26 12:00:00", "UtcExpireTime": "2026/12/27 20:00:00"},
					"Stages": [
						{"Value": "ZZ-8"},
						{"Value": "BAD-RANGE", "Activity": {"UtcStartTime": "2026/12/29 00:00:00", "UtcExpireTime": "2026/12/28 00:00:00"}}
					]
				}
			}
		},
		"YoStarJP": {
			"sideStoryStage": [{
				"activity": {"utcStartTime": "2026-12-27T20:00:00+09:00", "utcExpireTime": "2026-12-28 04:00:00"},
				"stages": [{"value": "JP-1"}]
			}]
		}
	}`)
	// Corrupt file in highest layer should fall back to resources layer.
	writeFixture(t, ota, "gui/StageActivityV2.json", `{not valid json`)

	layers := []string{core, res, ota}
	mon := mondayResetCN()

	mo := Load(layers, "Official", mon)
	if !mo.Open("AP-5") || !mo.Open("PR-A-1") || !mo.Open("PR-B-2") || !mo.Open("SK-5") {
		t.Fatal("expected Monday resource/chip stages open")
	}
	if mo.Open("CE-6") || mo.Open("CA-5") || mo.Open("PR-C-1") || mo.Open("PR-D-2") {
		t.Fatal("expected non-Monday resource/chip stages closed")
	}
	// Event stage at exact inclusive end boundary, case-insensitive, plus unknown stages.
	if !mo.Open("ZZ-8") || !mo.Open("zz-8") {
		t.Fatal("expected ZZ-8 open at exact expire boundary")
	}
	if !mo.Open("MA-NEW") || !mo.Open("1-7") || !mo.Open("CE-X") || !mo.Open("LS-6") || !mo.Open("") {
		t.Fatal("expected unknown/unlisted stages open")
	}
	// Core layer's OLD-1 was overridden by resources layer, so OLD-1 is now unlisted (open).
	if !mo.Open("OLD-1") {
		t.Fatal("expected superseded layer stage to behave as unlisted")
	}
	// BAD-RANGE has start > end so it is ignored as an event entry and treated as unlisted.
	if !mo.Open("BAD-RANGE") {
		t.Fatal("expected invalid period entry to be ignored")
	}

	// 1 second before Monday 04:00 -> Sunday (CE-6, PR-C, PR-D open; PR-B closed).
	su := Load(layers, "Official", mon.Add(-time.Second))
	if !su.Open("CE-6") || !su.Open("PR-C-2") || !su.Open("PR-D-1") || su.Open("PR-B-1") {
		t.Fatal("unexpected Sunday rotation")
	}

	// During resourceCollection all-open window (Bilibili shares Official feed), ZZ-8 is now expired.
	during := Load(layers, "Bilibili", mon.Add(4*time.Hour))
	if !during.AllOpen() || !during.Open("CE-6") || !during.Open("PR-D-2") {
		t.Fatal("expected resourceCollection all-open to open CE-6 and PR-D-2 for Bilibili")
	}
	if during.Open("ZZ-8") {
		t.Fatal("expected expired event stage ZZ-8 to be closed")
	}

	// YoStarEN has no feed at mon (which is Sunday in EN), so CE-6 is open.
	en := Load(layers, "YoStarEN", mon)
	if en.HasFeed() || !en.Open("CE-6") {
		t.Fatal("expected YoStarEN Sunday CE-6 open without feed")
	}

	// YoStarJP lowerCamelCase + RFC3339 offset + dash-separated UTC timestamp.
	jpOpen := Load(layers, "YoStarJP", time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC))
	if !jpOpen.Open("JP-1") {
		t.Fatal("expected JP-1 open at exact RFC3339 start (20:00+09 == 11:00Z)")
	}
	jpClosed := Load(layers, "YoStarJP", time.Date(2026, 12, 28, 4, 0, 1, 0, time.UTC))
	if jpClosed.Open("JP-1") {
		t.Fatal("expected JP-1 closed 1s after end")
	}

	// Now replace ota with a valid file and verify highest layer wins.
	writeFixture(t, ota, "gui/StageActivityV2.json", `{
		"Official": {
			"sideStoryStage": {
				"override": {
					"Activity": {"UtcStartTime": "2026/12/20 00:00:00", "UtcExpireTime": "2026/12/21 00:00:00"},
					"Stages": [{"Value": "ZZ-8"}]
				}
			}
		}
	}`)
	overridden := Load(layers, "Official", mon)
	if overridden.Open("ZZ-8") {
		t.Fatal("expected ota highest layer to override resources layer and close ZZ-8")
	}
}

func TestApplyQueueFilteringFallbacksStockAndMedicine(t *testing.T) {
	dir := t.TempDir()
	// Event ZZ-8 is open on Monday 04:00 CN (2026-12-27 20:00Z) and ends in 24h (< 48h).
	// Event EX-CLOSED is closed.
	writeFixture(t, dir, "gui/StageActivityV2.json", `{
		"Official": {
			"sideStoryStage": {
				"ev": {
					"Activity": {"UtcStartTime": "2026/12/26 20:00:00", "UtcExpireTime": "2026/12/28 20:00:00"},
					"Stages": [{"Value": "ZZ-8"}]
				},
				"old": {
					"Activity": {"UtcStartTime": "2026/12/20 00:00:00", "UtcExpireTime": "2026/12/21 00:00:00"},
					"Stages": [{"Value": "EX-CLOSED"}]
				}
			}
		}
	}`)
	layers := []string{dir}
	mon := mondayResetCN()

	p := model.BlankProfile("日常")
	// 1. Disabled task: silently dropped.
	disabled := model.NewTask("StartUp")
	disabled.Enabled = false

	// 2. Weekday-skipped task with custom name.
	offDay := model.NewTask("Infrast")
	offDay.Name = "周一不换班"
	offDay.Days[0] = false

	// 3. Fight switching from closed resource CE-6 -> closed CA-5 -> open unknown stage MA-NEW,
	//    plus extend_medicine bumping 2 -> 7 (Monday => 7-0).
	fightFallback := model.NewTask("Fight")
	fightFallback.Params = map[string]any{
		"stage":                "CE-6",
		"backup_stages":        []any{"CA-5", "EX-CLOSED", "MA-NEW"},
		"extend_medicine":      true,
		"medicine_expire_days": json.Number("2"),
	}

	// 4. Fight with all candidates closed -> skipped.
	fightNone := model.NewTask("Fight")
	fightNone.Params = map[string]any{
		"stage":         "CE-6",
		"backup_stages": []string{"CA-5", "EX-CLOSED"},
	}

	// 5a. Fight with NO backup_stages skips known closed permanent resource stage CE-6 on Monday.
	fightNoBackupClosedResource := model.NewTask("Fight")
	fightNoBackupClosedResource.Params = map[string]any{
		"stage": "CE-6",
	}

	// 5b. Fight with NO backup_stages keeps non-rotation / event stage EX-CLOSED untouched
	//     and preserves higher medicine_expire_days (9 > 7).
	fightNoBackup := model.NewTask("Fight")
	fightNoBackup.Params = map[string]any{
		"stage":                "EX-CLOSED",
		"extend_medicine":      true,
		"medicine_expire_days": 9, // already > 7, must stay 9
	}

	// 6. Stock skipped due to skip_events while ZZ-8 is open.
	stockSkipEvent := model.NewTask("Stock")
	stockSkipEvent.Params = map[string]any{
		"skip_events": true,
		"plans":       []any{map[string]any{"item": "30012", "stage": "1-7", "target": 10}},
	}

	// 7. Stock filtering closed plans (CA-5, EX-CLOSED) and keeping open plans (PR-A-1, ZZ-8, UNLISTED-1),
	//    plus extend_medicine bumping 0 -> 7.
	stockKeep := model.NewTask("Stock")
	stockKeep.Params = map[string]any{
		"extend_medicine":      true,
		"medicine_expire_days": 0,
		"plans": []any{
			map[string]any{"item": "a", "stage": "CA-5", "target": 5},
			map[string]any{"item": "b", "stage": "EX-CLOSED", "target": 5},
			map[string]any{"item": "c", "stage": "PR-A-1", "target": 5},
			map[string]any{"item": "d", "stage": "ZZ-8", "target": 5},
			map[string]any{"item": "e", "stage": "UNLISTED-1", "target": 5},
			map[string]any{"item": "missing-stage", "target": 5},
		},
	}

	// 8. Stock with all plans closed -> skipped.
	stockAllClosed := model.NewTask("Stock")
	stockAllClosed.Params = map[string]any{
		"plans": []map[string]any{
			{"item": "x", "stage": "CE-6", "target": 5},
			{"item": "y", "stage": "EX-CLOSED", "target": 5},
		},
	}

	p.Tasks = []model.Task{
		disabled,
		offDay,
		fightFallback,
		fightNone,
		fightNoBackupClosedResource,
		fightNoBackup,
		stockSkipEvent,
		stockKeep,
		stockAllClosed,
	}

	var logs []string
	Apply(layers, &p, mon, func(s string) { logs = append(logs, s) })

	if len(p.Tasks) != 3 {
		t.Fatalf("kept %d tasks, want 3 (logs=%v)", len(p.Tasks), logs)
	}

	// Task 0: fightFallback
	if p.Tasks[0].ID != fightFallback.ID {
		t.Fatalf("task 0 ID mismatch")
	}
	if got := p.Tasks[0].Params["stage"]; got != "MA-NEW" {
		t.Fatalf("fallback stage = %v, want MA-NEW", got)
	}
	if got := p.Tasks[0].Params["medicine_expire_days"]; got != 7 {
		t.Fatalf("extended medicine_expire_days = %v (%T), want 7", got, got)
	}
	// Ensure plan.Params compatibility after calendar.Apply.
	coreParams := plan.Params(p.Tasks[0].Kind, p.Tasks[0].Params, p.Device)
	if coreParams["stage"] != "MA-NEW" || coreParams["backup_stages"] != nil || coreParams["extend_medicine"] != nil {
		t.Fatalf("unexpected plan.Params output: %#v", coreParams)
	}

	// Task 1: fightNoBackup
	if p.Tasks[1].ID != fightNoBackup.ID {
		t.Fatalf("task 1 ID mismatch")
	}
	if got := p.Tasks[1].Params["stage"]; got != "EX-CLOSED" {
		t.Fatalf("no-backup stage = %v, want EX-CLOSED", got)
	}
	if got := p.Tasks[1].Params["medicine_expire_days"]; got != 9 {
		t.Fatalf("medicine_expire_days should preserve higher value 9, got %v", got)
	}

	// Task 2: stockKeep
	if p.Tasks[2].ID != stockKeep.ID {
		t.Fatalf("task 2 ID mismatch")
	}
	if got := p.Tasks[2].Params["medicine_expire_days"]; got != 7 {
		t.Fatalf("stock medicine_expire_days = %v, want 7", got)
	}
	keptPlans, ok := p.Tasks[2].Params["plans"].([]any)
	if !ok || len(keptPlans) != 3 {
		t.Fatalf("kept stock plans = %#v, want 3 rows", p.Tasks[2].Params["plans"])
	}
	gotStages := []string{
		keptPlans[0].(map[string]any)["stage"].(string),
		keptPlans[1].(map[string]any)["stage"].(string),
		keptPlans[2].(map[string]any)["stage"].(string),
	}
	if !reflect.DeepEqual(gotStages, []string{"PR-A-1", "ZZ-8", "UNLISTED-1"}) {
		t.Fatalf("kept stock stages = %v", gotStages)
	}

	wantLogs := []string{
		"跳过 · 周一不换班 · 今天不在任务周计划内",
		"理智作战 · 使用备用关卡 MA-NEW",
		"跳过 · 理智作战 · 今天没有开放的候选关卡",
		"跳过 · 理智作战 · CE-6 今天未开放",
		"按活动条件跳过库存保持",
		"库存计划中的关卡今天均未开放",
	}
	if !reflect.DeepEqual(logs, wantLogs) {
		t.Fatalf("logs =\n%#v\nwant:\n%#v", logs, wantLogs)
	}
}

func TestApplyExtendMedicineThresholdAndSkipResource(t *testing.T) {
	dir := t.TempDir()
	// Event ends at 2026-12-29 20:00:00Z -> exactly 48h after mon (2026-12-27 20:00:00Z).
	writeFixture(t, dir, "gui/StageActivityV2.json", `{
		"Official": {
			"resourceCollection": {"UtcStartTime": "2026/12/27 20:00:00", "UtcExpireTime": "2026/12/28 20:00:00"},
			"sideStoryStage": {
				"ev": {
					"Activity": {"UtcStartTime": "2026/12/27 00:00:00", "UtcExpireTime": "2026/12/29 20:00:00"},
					"Stages": [{"Value": "EV-1"}]
				}
			}
		}
	}`)
	mon := mondayResetCN()

	// At exactly 48h remaining: extend_medicine must NOT trigger (< 48h is strict).
	p1 := model.BlankProfile("Exact48h")
	f1 := model.NewTask("Fight")
	f1.Params = map[string]any{"stage": "1-7", "extend_medicine": true, "medicine_expire_days": 1}
	s1 := model.NewTask("Stock")
	s1.Params = map[string]any{"skip_resource": true, "plans": []any{map[string]any{"stage": "1-7"}}}
	p1.Tasks = []model.Task{f1, s1}

	var logs []string
	Apply([]string{dir}, &p1, mon, func(s string) { logs = append(logs, s) })
	if len(p1.Tasks) != 1 || p1.Tasks[0].Params["medicine_expire_days"] != 1 {
		t.Fatalf("at exact 48h remaining expected no medicine extension and stock skipped; tasks=%#v", p1.Tasks)
	}
	if !slices.Contains(logs, "按活动条件跳过库存保持") {
		t.Fatalf("expected skip_resource log, got %v", logs)
	}

	// 1 second later (47h59m59s remaining): extend_medicine MUST trigger.
	p2 := model.BlankProfile("Under48h")
	f2 := model.NewTask("Fight")
	f2.Params = map[string]any{"stage": "1-7", "extend_medicine": true, "medicine_expire_days": 1}
	p2.Tasks = []model.Task{f2}
	Apply([]string{dir}, &p2, mon.Add(time.Second), nil)
	if len(p2.Tasks) != 1 || p2.Tasks[0].Params["medicine_expire_days"] != 7 {
		t.Fatalf("under 48h expected medicine_expire_days=7, got %#v", p2.Tasks)
	}

	// During resourceCollection all-open window, no-backup CE-6 stays open on Monday;
	// on Tuesday after the window ends, no-backup AP-5 is skipped.
	p3 := model.BlankProfile("AllOpenResource")
	fCE := model.NewTask("Fight")
	fCE.Params = map[string]any{"stage": "CE-6"}
	p3.Tasks = []model.Task{fCE}
	Apply([]string{dir}, &p3, mon.Add(time.Hour), nil)
	if len(p3.Tasks) != 1 || p3.Tasks[0].Params["stage"] != "CE-6" {
		t.Fatalf("expected CE-6 kept during all-open window, got %#v", p3.Tasks)
	}

	p4 := model.BlankProfile("TuesdayAP5")
	fAP := model.NewTask("Fight")
	fAP.Params = map[string]any{"stage": "ap-5"}
	fChip := model.NewTask("Fight")
	fChip.Params = map[string]any{"stage": "PR-A-2"}
	fLast := model.NewTask("Fight")
	fLast.Params = map[string]any{"stage": ""}
	p4.Tasks = []model.Task{fAP, fChip, fLast}
	logs = nil
	tue := mon.Add(24*time.Hour + time.Second)
	Apply([]string{dir}, &p4, tue, func(s string) { logs = append(logs, s) })
	if len(p4.Tasks) != 1 || p4.Tasks[0].ID != fLast.ID {
		t.Fatalf("expected closed AP-5 and PR-A-2 skipped on Tuesday and empty stage kept, got %#v", p4.Tasks)
	}
	wantTueLogs := []string{
		"跳过 · 理智作战 · ap-5 今天未开放",
		"跳过 · 理智作战 · PR-A-2 今天未开放",
	}
	if !reflect.DeepEqual(logs, wantTueLogs) {
		t.Fatalf("Tuesday logs = %#v, want %#v", logs, wantTueLogs)
	}
}

func TestApplyEmptyAndAllFilteredLists(t *testing.T) {
	mon := mondayResetCN()

	// Nil profile should not panic.
	Apply(nil, nil, mon, nil)

	// Empty task slice stays empty with no logs (caller decides how to handle empty list).
	pEmpty := model.BlankProfile("空列表")
	pEmpty.Tasks = nil
	var logs []string
	Apply(nil, &pEmpty, mon, func(s string) { logs = append(logs, s) })
	if len(pEmpty.Tasks) != 0 || len(logs) != 0 {
		t.Fatalf("empty profile tasks=%v logs=%v", pEmpty.Tasks, logs)
	}

	// All tasks filtered out -> p.Tasks becomes empty without logging an extra empty-queue message.
	pAllSkipped := model.BlankProfile("全跳过")
	t1 := model.NewTask("Fight")
	t1.Params = map[string]any{"stage": "CE-6", "backup_stages": []any{"CA-5"}}
	t2 := model.NewTask("Award")
	t2.Days[0] = false
	pAllSkipped.Tasks = []model.Task{t1, t2}

	logs = nil
	Apply(nil, &pAllSkipped, mon, func(s string) { logs = append(logs, s) })
	if len(pAllSkipped.Tasks) != 0 {
		t.Fatalf("expected empty tasks, got %d", len(pAllSkipped.Tasks))
	}
	if len(logs) != 2 {
		t.Fatalf("expected only per-task skip logs (2), got %v", logs)
	}
}

func TestStageCatalogMenuAndSearch(t *testing.T) {
	core := t.TempDir()
	ota := t.TempDir()

	writeFixture(t, core, "resource/item_index.json", `{
		"30012": {"name": "旧固源岩"},
		"30022": {"name": "糖"}
	}`)
	writeFixture(t, ota, "resource/item_index.json", `{
		"30012": {"name": "固源岩"}
	}`)
	writeFixture(t, core, "resource/stages.json", `[
		{"stageId": "tough_12-12", "code": "12-12"},
		{"stageId": "main_01-07", "code": "1-7", "apCost": 6, "dropInfos": [{"dropType": "NORMAL_DROP", "itemId": "30012"}]},
		{"stageId": "main_01-07_dup", "code": "1-7"},
		{"stageId": "other", "code": "XY-6"}
	]`)
	writeFixture(t, ota, "resource/Arknights-Tile-Pos/overview.json", `{
		"1": {"stageId": "main_01-07", "name": "暴君"}
	}`)
	writeFixture(t, ota, "gui/StageActivityV2.json", `{
		"Official": {
			"sideStoryStage": {
				"SS": {
					"Activity": {"StageName": "春日", "UtcStartTime": "2026/02/01 00:00:00", "UtcExpireTime": "2026/02/10 00:00:00"},
					"MinimumRequired": "v6.9.0",
					"Stages": [
						{"Value": "XY-8", "Drop": "30012"},
						{"Value": "XY-7", "MinimumRequired": "v6.11.0"},
						{"Value": "XY-8"},
						{"Value": "XY-9", "Activity": {"StageName": "春日二期", "UtcStartTime": "2026/02/07 00:00:00", "UtcExpireTime": "2026/02/14 00:00:00"}}
					]
				}
			}
		},
		"YoStarEN": {"sideStoryStage": []}
	}`)

	layers := []string{core, ota}
	cat := LoadCatalog(layers, "v6.10.0")

	// MainStages checks: sorted order, item override from ota, overview name, apCost, HARD suffix.
	main := cat.MainStages()
	if len(main) != 2 {
		t.Fatalf("MainStages len = %d, want 2", len(main))
	}
	if main[0].Code != "1-7" || !main[0].Matches("暴君") || !main[0].Matches("固源岩") || !main[0].Matches("6 理智") {
		t.Fatalf("unexpected main[0]: %+v", main[0])
	}
	if main[1].Code != "12-12-HARD" {
		t.Fatalf("main[1].Code = %q, want 12-12-HARD", main[1].Code)
	}

	// Menu states across clients and timestamps.
	now := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	for _, client := range []string{"Official", "Bilibili"} {
		m := cat.Menu(client, now)
		if len(m.Events) != 2 {
			t.Fatalf("%s events len = %d, want 2", client, len(m.Events))
		}
		if !m.Events[0].Matches("固源岩") || !m.Events[0].Matches("春日") || !m.Events[0].Matches("xy-8") || !m.Events[0].Matches("30012") {
			t.Fatalf("unexpected event[0]: %+v", m.Events[0])
		}
		if m.Events[0].Required != "" {
			t.Fatalf("event[0] should satisfy v6.9.0 with core v6.10.0, got %q", m.Events[0].Required)
		}
		if m.Events[1].Required != "v6.11.0" {
			t.Fatalf("event[1].Required = %q, want v6.11.0", m.Events[1].Required)
		}
	}

	gap := cat.Menu("YoStarEN", now)
	if len(gap.Events) != 0 || !strings.Contains(gap.Summary, "暂无") {
		t.Fatalf("unexpected gap menu: %+v", gap)
	}
	if !strings.Contains(cat.Menu("YoStarJP", now).Summary, "未同步") {
		t.Fatalf("expected unsynced summary for YoStarJP")
	}
	late := cat.Menu("Official", time.Date(2026, 2, 12, 0, 0, 0, 0, time.UTC))
	if len(late.Events) != 1 || late.Events[0].Code != "XY-9" {
		t.Fatalf("unexpected late events: %+v", late.Events)
	}
	ended := cat.Menu("Official", time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC))
	if !strings.Contains(ended.Empty, "春日二期") {
		t.Fatalf("expected recent activity name in empty msg, got %q", ended.Empty)
	}
	upcoming := cat.Menu("Official", time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC))
	if !strings.Contains(upcoming.Summary, "即将") {
		t.Fatalf("expected upcoming summary, got %q", upcoming.Summary)
	}

	// Picker Search checks:
	// 1. ActivitiesOnly returns only event stages and marks disabled when core version is insufficient.
	actChoices := cat.Search("Official", now, "", SearchOptions{ActivitiesOnly: true})
	if len(actChoices) != 2 || actChoices[0].Code != "XY-8" || actChoices[0].Disabled || !actChoices[1].Disabled || !strings.Contains(actChoices[1].Info, "v6.11.0") {
		t.Fatalf("unexpected activities search: %+v", actChoices)
	}

	// 2. OnlyOpen on Monday filters out CE-6 (closed on Monday) while keeping AP-5.
	mon := mondayResetCN()
	openOnly := cat.Search("Official", mon, "CE-6", SearchOptions{OnlyOpen: true})
	for _, c := range openOnly {
		if c.Code == "CE-6" {
			t.Fatalf("CE-6 should be excluded when OnlyOpen=true on Monday")
		}
	}

	// 3. Exact & manual code search (using convenience top-level Search).
	manual := Search(layers, "Official", mon, "v6.10.0", "  ex －9 ", SearchOptions{})
	if len(manual) == 0 || manual[0].Code != "EX-9" || manual[0].Group != "手动输入" {
		t.Fatalf("expected manual entry EX-9 first, got %+v", manual)
	}

	// 4. AllowLast controls empty "" ("上次作战") visibility.
	withLast := cat.Search("Official", mon, "上次作战", SearchOptions{AllowLast: true})
	if len(withLast) != 1 || withLast[0].Code != "" || withLast[0].Label != "上次作战" {
		t.Fatalf("expected 上次作战 when AllowLast=true, got %+v", withLast)
	}
	withoutLast := cat.Search("Official", mon, "上次作战", SearchOptions{AllowLast: false})
	if len(withoutLast) != 0 {
		t.Fatalf("expected no 上次作战 when AllowLast=false, got %+v", withoutLast)
	}

	// 5. Normalization & manual code validation.
	if NormalizeStage("  ce －6 ") != "CE-6" ||
		NormalizeStage("  ssreopen-ad ") != "SSReopen-AD" ||
		NormalizeStage("剿灭") != "Annihilation" ||
		NormalizeStage("龙门市区") != "LungmenDowntown@Annihilation" ||
		NormalizeStage("上次作战") != "" {
		t.Fatal("NormalizeStage failed")
	}
	if !ValidManualCode("EX-9") || !ValidManualCode("Custom@MyStage") || ValidManualCode("未许之地") || ValidManualCode("../../a") {
		t.Fatal("ValidManualCode failed")
	}
}

func TestResourcePrefixesFollowNumberedStages(t *testing.T) {
	mon := mondayResetCN()
	for day := range 7 {
		cal := New(nil, "Official", mon.AddDate(0, 0, day))
		for _, code := range []string{"CE", "AP", "LS", "CA", "SK"} {
			if cal.Open(code) != cal.Open(code+"-5") {
				t.Errorf("day %d: %s disagrees with numbered stage", day, code)
			}
		}
	}
	cat := NewCatalog(nil, nil, nil, "")
	for _, code := range []string{"ce", "ce-4", "ce-6"} {
		if rows := cat.Search("Official", mon, code, SearchOptions{OnlyOpen: true}); len(rows) > 0 {
			t.Errorf("closed resource stage offered: %v", rows)
		}
	}
	rows := cat.Search("Official", mon, "ap", SearchOptions{OnlyOpen: true})
	if len(rows) < 2 || rows[0].Code != "AP" || rows[1].Code != "AP-5" {
		t.Errorf("missing highest or exact resource stage: %v", rows)
	}
	task := model.NewTask("Fight")
	task.Params = map[string]any{"stage": "CE", "backup_stages": []any{"AP", "1-7"}}
	if stage, ok := cat.Calendar("Official", mon).FightStage(task); !ok || stage != "AP" {
		t.Fatalf("selected %q on Monday", stage)
	}
}

func TestAlternateStagePlanSelectsOneOrSkips(t *testing.T) {
	cal := New(nil, "Official", mondayResetCN())
	for _, tc := range []struct {
		name, first string
		rest        []any
		want        string
		skip        bool
	}{
		{"first open wins", "CE", []any{"AP", "1-7"}, "AP", false},
		{"permanent blocks later choices", "1-7", []any{"AP", "CE"}, "1-7", false},
		{"current as fallback", "CE", []any{"", "1-7"}, "", false},
		{"current as first", "", []any{"AP"}, "", false},
		{"all closed", "CE", []any{"CA", "PR-D-1"}, "", true},
		{"one closed row", "CE", []any{}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := model.NewTask("Fight")
			task.Params = map[string]any{"stage": tc.first, "backup_stages": tc.rest}
			profile := model.BlankProfile("test")
			profile.Tasks = []model.Task{task}
			cal.Apply(&profile, nil)
			if tc.skip {
				if len(profile.Tasks) != 0 {
					t.Fatal("closed plan was scheduled")
				}
				return
			}
			if len(profile.Tasks) != 1 {
				t.Fatalf("scheduled %d tasks", len(profile.Tasks))
			}
			params := plan.Params("Fight", profile.Tasks[0].Params, profile.Device)
			if params["stage"] != tc.want || params["backup_stages"] != nil {
				t.Fatalf("executor received %v, expected only %q", params, tc.want)
			}
		})
	}
}
