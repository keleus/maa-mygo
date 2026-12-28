package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

func runtimeProfile() model.Profile {
	p := model.BlankProfile("运行")
	p.ID = "00000000-0000-4000-8000-000000000001"
	return p
}

func writeResult(t *testing.T, home, id, name, data string) {
	t.Helper()
	dir := filepath.Join(home, "results", id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestUserDataUsesServerDayAndIndependentMarkers(t *testing.T) {
	home := t.TempDir()
	p := runtimeProfile()
	p.Device["client"] = "Official"
	task := model.NewTask("UserDataUpdate")
	task.Params["interval"] = "daily"
	p.Tasks = []model.Task{task}
	now := time.Date(2026, 12, 28, 20, 30, 0, 0, time.UTC) // 04:30 UTC+8 next game day
	writeResult(t, home, p.ID, "DepotSync.json", `"2026-12-28T20:01:00Z"`)
	writeResult(t, home, p.ID, "Depot.json", `{"30012":1}`)
	writeResult(t, home, p.ID, "OperBox.json", `{}`)
	old := now.Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(home, "results", p.ID, "OperBox.json"), old, old); err != nil {
		t.Fatal(err)
	}
	got := UserDataTasks(home, p, task, now)
	if len(got) != 1 || got[0].Kind != "OperBox" || got[0].ID != task.ID {
		t.Fatalf("due tasks = %#v", got)
	}
	if day := GameDay(time.Date(2026, 12, 27, 19, 59, 0, 0, time.UTC), "Official"); day.Format(time.DateOnly) != "2026-12-27" {
		t.Fatal(day)
	}
	if day := GameDay(time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC), "Official"); day.Format(time.DateOnly) != "2026-12-28" {
		t.Fatal(day)
	}
}

func TestStockDeficitsSortingDualAndInventoryFight(t *testing.T) {
	s := model.NewTask("Stock")
	s.Params = map[string]any{
		"plans": []any{
			map[string]any{"item": "30012", "target": json.Number("10"), "stage": "1-7"},
			map[string]any{"item": "3212", "target": json.Number("20"), "stage": "PR-A-1", "medicine": json.Number("2")},
		},
		"count_dual": true, "sort": true, "first_only": false,
		"medicine": json.Number("1"), "series": json.Number("3"),
	}
	tasks, err := StockTasks(s, map[string]any{
		"30012": json.Number("5"), "3212": json.Number("2"), "3213": json.Number("4"),
	})
	if err != nil || len(tasks) != 2 {
		t.Fatal(tasks, err)
	}
	// 3212 has 2 + 4*2 of 20 (50%), 30012 has 5/10 (50%); stable order wins.
	if tasks[0].Params["stage"] != "1-7" || tasks[0].Params["drops"].(map[string]any)["30012"] != int64(5) ||
		tasks[1].Params["drops"].(map[string]any)["3212"] != int64(10) || tasks[1].Params["medicine"] != 2 {
		t.Fatal(tasks)
	}
	fight := model.NewTask("Fight")
	fight.Params["drops"] = map[string]any{"30012": json.Number("8"), "30013": json.Number("2")}
	adjusted, err := InventoryFight(fight, map[string]any{"30012": json.Number("5"), "30013": json.Number("2")})
	if err != nil || adjusted == nil || len(adjusted.Params["drops"].(map[string]any)) != 1 || adjusted.Params["drops"].(map[string]any)["30012"] != int64(3) {
		t.Fatal(adjusted, err)
	}
}

func TestRecruitPlannerNeverTreatsUnknownAsCapacity(t *testing.T) {
	task := model.NewTask("Recruit")
	task.Params["times"], task.Params["recruit_limit"] = 4, 2
	states := [4]string{"Running", "Unknown", "Done", "Empty"}
	got, summary, err := RecruitTask(task, states)
	if err != nil || got == nil || summary.Times != 0 || got.Kind != "Custom" || summary.Unknown != 1 || summary.Done != 1 {
		t.Fatal(got, summary, err)
	}
	states[1] = ""
	if _, _, err := RecruitTask(task, states); err == nil {
		t.Fatal("accepted incomplete probe results")
	}
	var recorded [4]string
	RecordRecruitState(&recorded, "MaaMacRecruitSlot2Locked")
	RecordRecruitState(&recorded, "MaaMacRecruitSlot9Empty")
	if recorded[2] != "Locked" {
		t.Fatal(recorded)
	}
}

func TestMallAndShiftStateCommitOnlyProduceSnapshots(t *testing.T) {
	home := t.TempDir()
	p := runtimeProfile()
	mall := model.NewTask("Mall")
	mall.Params["visit_friends_once"], mall.Params["credit_fight_once"] = true, true
	mall.Params["visit_friends"], mall.Params["credit_fight"], mall.Params["shopping"] = true, true, false
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	day := GameDay(now, "Official").Format(time.DateOnly)
	writeResult(t, home, p.ID, "Mall-Official.json", `{"visit_friends":"`+day+`"}`)
	state := PrepareMall(home, p, mall, now)
	if state.Empty() || state.Task.Params["visit_friends"] != false || state.Task.Params["credit_fight"] != true {
		t.Fatal(state)
	}
	if done := state.Complete(); done["visit_friends"] != day || done["credit_fight"] != day {
		t.Fatal(done)
	}

	shiftFile := filepath.Join(home, "shift.json")
	if err := os.WriteFile(shiftFile, []byte(`{"plans":[{}, {}, {}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	source := model.NewTask("Infrast")
	source.Params["mode"], source.Params["filename"], source.Params["plan_index"] = 10000, "builtin://a.json", 1
	source.Params["cycle_plan"], source.Params["plan_by_time"] = true, false
	resolved := source.Clone()
	resolved.Params["filename"] = shiftFile
	writeResult(t, home, p.ID, "Shifts.json", `{"builtin://a.json#1":2}`)
	cycle, err := PrepareShiftCycle(home, p.ID, source, resolved)
	if err != nil || !cycle.Active || cycle.Task.Params["plan_index"] != 2 || cycle.Complete()[cycle.Key] != 0 {
		t.Fatal(cycle, err)
	}
}
