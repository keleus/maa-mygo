package transfer

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/jsondoc"
	"github.com/keleus/maa-mygo/internal/model"
)

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func exampleWindows() map[string]any {
	return map[string]any{
		"Current":       "日常托管",
		"ConfigVersion": 1,
		"Configurations": map[string]any{
			"日常托管": map[string]any{
				"Gui": map[string]any{
					"ConnectSettings": map[string]any{
						"AdbPath":   "C:/windows/adb.exe",
						"Address":   "127.0.0.1:7555",
						"TouchMode": "MiniTouch",
					},
					"RuntimeSettings": map[string]any{
						"ClientType":              "JP",
						"DeployWithPause":         true,
						"PreRunScript":            "dangerous",
						"EnableRunDurationLimit":  true,
						"RunDurationLimitMinutes": 30,
					},
				},
				"TaskQueue": []any{
					map[string]any{"$type": "StartUpTask", "AccountSwitchEnabled": true, "AccountName": "一号"},
					map[string]any{
						"$type":             "FightTask",
						"Name":              "周一作战",
						"IsEnable":          true,
						"UseOptionalStage":  true,
						"StagePlan":         []any{"CE-6", "1-7"},
						"EnableTimesLimit":  true,
						"TimesLimit":        8,
						"UseWeeklySchedule": true,
						"WeeklySchedule": map[string]any{
							"Monday": true, "Tuesday": false, "Wednesday": false, "Thursday": false,
							"Friday": false, "Saturday": false, "Sunday": false,
						},
					},
					map[string]any{
						"$type":        "RecruitTask",
						"Level3Choose": true, "Level4Choose": true, "Level5Choose": false, "Level6Choose": false,
						"MaxTimes": 2,
					},
					map[string]any{"$type": "AwardTask", "IsEnable": false, "Award": true, "FreeGacha": true},
					map[string]any{"$type": "FightTask", "StagePlan": []any{"1-7"}, "UseStone": true, "StoneCount": 30},
					map[string]any{"$type": "UnknownTask"},
				},
			},
			"基建": map[string]any{
				"TaskQueue": []any{
					map[string]any{
						"$type": "InfrastTask",
						"RoomList": []any{
							map[string]any{"Room": "Trade"},
							map[string]any{"Room": "Dorm", "IsEnabled": false},
							map[string]any{"Room": "Mfg"},
						},
						"DormThreshold": 25,
					},
					map[string]any{"$type": "UserDataUpdateTask", "TriggerInterval": "Weekly", "UpdateDepot": true, "UpdateOperBox": false},
					map[string]any{"$type": "MallTask", "FirstList": "招聘许可; 龙门币", "BlackList": "家具零件", "Shopping": true},
					map[string]any{
						"$type":    "DepotMaintainTask",
						"PlanList": []any{map[string]any{"Stage": "1-7", "DropId": "30012", "DropCount": 30}},
					},
				},
			},
		},
		"Timers": map[string]any{
			"CustomConfig": true,
			"List": []any{
				map[string]any{"Config": "日常托管", "Hour": 8, "Minute": 5, "IsEnabled": true},
				map[string]any{"Config": "基建", "Hour": 20, "Minute": 0, "IsEnabled": true},
			},
		},
	}
}

func TestWindowsNamesOrderWeekdaysTimerMappingAndDisabledBudgets(t *testing.T) {
	original := model.Default()
	before := original.Clone()

	result, note, err := Import(original, mustMarshal(t, exampleWindows()))
	if err != nil {
		t.Fatalf("Import failed: %v", err)
	}
	if !reflect.DeepEqual(original, before) {
		t.Fatalf("current was mutated on Import")
	}
	if len(result.Profiles) != 3 {
		t.Fatalf("got %d profiles, want 3", len(result.Profiles))
	}
	if result.Profiles[0].ID != original.Profiles[0].ID {
		t.Fatalf("existing profile ID changed")
	}
	p := result.Profiles[result.Selected]
	if p.Name != "日常托管 2" {
		t.Fatalf("selected profile name = %q, want 日常托管 2", p.Name)
	}
	if len(p.Timers) != 1 || p.Timers[0].Time != "08:05" {
		t.Fatalf("timers = %+v, want [08:05]", p.Timers)
	}
	if p.Device["client"] != "YoStarJP" || p.Device["pause"] != true ||
		p.Device["touch"] != "minitouch" || p.Device["address"] != "127.0.0.1:7555" {
		t.Fatalf("unexpected device: %+v", p.Device)
	}
	if p.RunLimitMinutes != 30 {
		t.Fatalf("run_limit_minutes = %d, want 30", p.RunLimitMinutes)
	}
	if len(p.Tasks) != 5 {
		t.Fatalf("tasks len = %d, want 5", len(p.Tasks))
	}
	if p.Tasks[0].Params["account_name"] != "一号" {
		t.Fatalf("account_name = %v, want 一号", p.Tasks[0].Params["account_name"])
	}
	if p.Tasks[1].Name != "周一作战" {
		t.Fatalf("task[1].Name = %q, want 周一作战", p.Tasks[1].Name)
	}
	if n, ok := asInt64(p.Tasks[1].Params["times"]); !ok || n != 8 {
		t.Fatalf("times = %v, want 8", p.Tasks[1].Params["times"])
	}
	if !reflect.DeepEqual(p.Tasks[1].Params["backup_stages"], []any{"1-7"}) {
		t.Fatalf("backup_stages = %#v, want [1-7]", p.Tasks[1].Params["backup_stages"])
	}
	wantDays := [7]bool{true, false, false, false, false, false, false}
	if p.Tasks[1].Days != wantDays {
		t.Fatalf("days = %v, want %v", p.Tasks[1].Days, wantDays)
	}
	if !reflect.DeepEqual(p.Tasks[2].Params["confirm"], []any{int64(3), int64(4)}) {
		t.Fatalf("confirm = %#v, want [3, 4]", p.Tasks[2].Params["confirm"])
	}
	if p.Tasks[3].Enabled || p.Tasks[4].Enabled {
		t.Fatalf("expected task[3] and task[4] disabled, got %v / %v", p.Tasks[3].Enabled, p.Tasks[4].Enabled)
	}
	if n, ok := asInt64(p.Tasks[4].Params["stone"]); !ok || n != 0 {
		t.Fatalf("stone = %v, want 0", p.Tasks[4].Params["stone"])
	}
	if !strings.Contains(note, "跳过 1 项") || !strings.Contains(note, "停用待复核 1 项") {
		t.Fatalf("unexpected note: %s", note)
	}

	encoded, err := model.Encode(result)
	if err != nil {
		t.Fatalf("Encode result: %v", err)
	}
	if bytes.Contains(encoded, []byte("dangerous")) || bytes.Contains(encoded, []byte("windows/adb")) {
		t.Fatalf("leaked dangerous Windows field into encoded settings")
	}

	var base *model.Profile
	for i := range result.Profiles {
		if result.Profiles[i].Name == "基建" {
			base = &result.Profiles[i]
			break
		}
	}
	if base == nil {
		t.Fatalf("missing profile 基建")
	}
	if len(base.Timers) != 1 || base.Timers[0].Time != "20:00" {
		t.Fatalf("base timers = %+v", base.Timers)
	}
	if !reflect.DeepEqual(base.Tasks[0].Params["facility"], []any{"Trade", "Mfg"}) {
		t.Fatalf("facility = %#v", base.Tasks[0].Params["facility"])
	}
	if base.Tasks[0].Params["threshold"] != 0.25 {
		t.Fatalf("threshold = %v, want 0.25", base.Tasks[0].Params["threshold"])
	}
	if base.Tasks[1].Params["interval"] != "weekly" {
		t.Fatalf("interval = %v, want weekly", base.Tasks[1].Params["interval"])
	}
	if !reflect.DeepEqual(base.Tasks[2].Params["buy_first"], []any{"招聘许可", "龙门币"}) {
		t.Fatalf("buy_first = %#v", base.Tasks[2].Params["buy_first"])
	}
	plans := base.Tasks[3].Params["plans"].([]any)
	if plans[0].(map[string]any)["item"] != "30012" {
		t.Fatalf("stock item = %v", plans[0])
	}

	for _, profile := range result.Profiles {
		if err := profile.Validate(); err != nil {
			t.Fatalf("profile %s validate: %v", profile.Name, err)
		}
		for _, task := range profile.Tasks {
			if task.Enabled {
				if err := catalog.Validate(task.Kind, task.Params); err != nil {
					t.Fatalf("profile %s enabled task %s invalid: %v", profile.Name, task.Kind, err)
				}
			}
		}
		for _, timer := range profile.Timers {
			if timer.Enabled {
				t.Fatalf("imported timer must be disabled")
			}
		}
	}
}

func TestBadWindowsScheduleAndUnknownFormatRejectedAtomically(t *testing.T) {
	original := model.Default()
	before, err := model.Encode(original)
	if err != nil {
		t.Fatal(err)
	}

	invalid := exampleWindows()
	invalid["Timers"].(map[string]any)["List"].([]any)[1].(map[string]any)["Minute"] = 80
	for _, payload := range [][]byte{
		mustMarshal(t, invalid),
		[]byte(`{"Configurations":{}}`),
		[]byte(`{"Current":"only"}`),
		[]byte(`not json`),
		[]byte(`{"Configurations":{"A":{"TaskQueue":[]}}} trailing`),
		[]byte(`{"Configurations":{"A":{"TaskQueue":[]}}` + "\xff}"),
		[]byte(`{"Configurations":{"\ud800":{"TaskQueue":[]}}}`),
	} {
		if next, note, err := Import(original, payload); err == nil || next != nil || note != "" {
			t.Fatalf("expected error for %q, got next=%v note=%q err=%v", string(payload), next, note, err)
		}
	}
	if next, _, err := Import(nil, mustMarshal(t, exampleWindows())); err == nil || next != nil {
		t.Fatalf("expected error on nil current")
	}
	oversized := make([]byte, maxImportBytes)
	if next, _, err := Import(original, oversized); err == nil || next != nil {
		t.Fatalf("expected error on >= 16 MiB payload")
	}

	after, err := model.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) || len(original.Profiles) != 1 {
		t.Fatalf("current mutated after failed imports")
	}
}

func TestImportedLocalSettingsNewIDsSanitizationAndGlobalIsolation(t *testing.T) {
	original := model.Default()
	foreign := model.Default()
	foreign.AutoCore = true
	foreign.AutoCoreML = true
	foreign.AutoInstallClient = true
	fp := &foreign.Profiles[0]
	fp.Timers[0].Enabled = true
	fp.ScheduledPower = true
	fp.AfterQueue = model.Actions{"close_emulator", "shutdown"}
	fp.Device["launch"] = "/example.app"
	fp.Device["adb"] = "/from/elsewhere/adb"
	fp.Tasks[1].Params["report_to_penguin"] = true
	fp.Tasks[1].Params["penguin_id"] = "secret-penguin"
	fp.Tasks[2].Params["report_to_yituliu"] = true
	fp.Tasks[2].Params["yituliu_id"] = "private"
	fp.Push = map[string]any{
		"bark":    map[string]any{"enabled": true, "target": "https://api.day.app/privateBarkKey"},
		"webhook": map[string]any{"enabled": true, "target": "https://example.org/privateHook"},
	}

	// Timer with scoped TaskIDs should remap to new task IDs.
	scoped := model.NewTimer("12:00")
	scoped.Enabled = true
	scopedIDs := []string{fp.Tasks[3].ID}
	scoped.TaskIDs = &scopedIDs
	fp.Timers = append(fp.Timers, scoped)

	settingsBytes, err := model.Encode(foreign)
	if err != nil {
		t.Fatal(err)
	}
	profileBytes, err := json.Marshal(foreign.Profiles[0])
	if err != nil {
		t.Fatal(err)
	}
	// Also test UTF-8 BOM stripping.
	bomProfile := append([]byte{0xef, 0xbb, 0xbf}, profileBytes...)

	for name, raw := range map[string][]byte{
		"profile":     profileBytes,
		"bom-profile": bomProfile,
		"settings":    settingsBytes,
	} {
		t.Run(name, func(t *testing.T) {
			result, note, err := Import(original, raw)
			if err != nil {
				t.Fatalf("Import failed: %v", err)
			}
			if !strings.Contains(note, "已导入 1 套配置") || strings.Contains(note, "Windows") {
				t.Fatalf("unexpected note: %s", note)
			}
			if result.AutoCore || result.AutoCoreML || result.AutoInstallClient {
				t.Fatalf("global preferences leaked from foreign settings")
			}
			p := result.Profiles[result.Selected]
			if p.ID == fp.ID {
				t.Fatalf("profile ID not regenerated")
			}
			if p.Device["adb"] != model.DefaultADB {
				t.Fatalf("adb = %v, want %v", p.Device["adb"], model.DefaultADB)
			}
			if p.Device["launch"] != "" {
				t.Fatalf("launch not cleared: %v", p.Device["launch"])
			}
			if len(p.AfterQueue) != 0 {
				t.Fatalf("after_queue not cleared: %v", p.AfterQueue)
			}
			if p.ScheduledPower {
				t.Fatalf("scheduled_power not cleared")
			}
			if len(p.Push) != 0 {
				t.Fatalf("push not cleared: %v", p.Push)
			}
			if p.Timers[0].Enabled || p.Timers[1].Enabled {
				t.Fatalf("timers not disabled")
			}
			if p.Timers[0].TaskIDs != nil {
				t.Fatalf("nil timer scope should stay nil")
			}
			if !p.Timers[1].Includes(p.Tasks[3]) || p.Timers[1].Includes(p.Tasks[1]) {
				t.Fatalf("scoped timer did not remap task IDs properly")
			}
			if p.Tasks[3].ID == fp.Tasks[3].ID {
				t.Fatalf("task ID not regenerated")
			}
			for _, k := range []string{"report_to_penguin", "penguin_id"} {
				if _, exists := p.Tasks[1].Params[k]; exists {
					t.Fatalf("key %s should be removed", k)
				}
			}
			for _, k := range []string{"report_to_yituliu", "yituliu_id"} {
				if _, exists := p.Tasks[2].Params[k]; exists {
					t.Fatalf("key %s should be removed", k)
				}
			}
		})
	}

	// Duplicate task IDs in single profile must be rejected.
	dup := foreign.Profiles[0].Clone()
	dup.Tasks = append(dup.Tasks, dup.Tasks[0].Clone())
	dupBytes := mustMarshal(t, dup)
	if _, _, err := Import(original, dupBytes); err == nil {
		t.Fatalf("expected error on duplicate task IDs")
	}

	// Out-of-range task field in MaaMac profile must be rejected.
	badField := foreign.Profiles[0].Clone()
	badField.Tasks[1].Params["series"] = 99
	if _, _, err := Import(original, mustMarshal(t, badField)); err == nil {
		t.Fatalf("expected error on out-of-range task field")
	}
}

func TestExportOnlyStripsPushAndRoundTrips(t *testing.T) {
	s := model.Default()
	p := s.Profiles[0].Clone()
	p.Device["adb"] = "/custom/path/adb"
	p.Device["launch"] = "/Applications/MuMu.app"
	p.AfterQueue = model.Actions{"close_game", "sleep"}
	p.Timers[0].Enabled = true
	p.Tasks[1].Params["report_to_penguin"] = true
	p.Push = map[string]any{
		"bark": map[string]any{"enabled": true, "target": "https://api.day.app/secret"},
	}
	origPush := maps.Clone(p.Push)

	out, err := Export(p)
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	if !reflect.DeepEqual(p.Push, origPush) {
		t.Fatalf("Export mutated caller's Push map")
	}
	if bytes.Contains(out, []byte("secret")) || bytes.Contains(out, []byte(`"push"`)) {
		t.Fatalf("Export leaked push: %s", out)
	}

	var decoded model.Profile
	if err := jsondoc.Decode(out, &decoded); err != nil {
		t.Fatalf("exported JSON failed to decode: %v", err)
	}
	if decoded.ID != p.ID || decoded.Name != p.Name {
		t.Fatalf("Export altered identity")
	}
	if decoded.Device["adb"] != "/custom/path/adb" || decoded.Device["launch"] != "/Applications/MuMu.app" {
		t.Fatalf("Export must preserve device paths, got %+v", decoded.Device)
	}
	if !reflect.DeepEqual(decoded.AfterQueue, model.Actions{"close_game", "sleep"}) {
		t.Fatalf("Export must preserve after_queue, got %v", decoded.AfterQueue)
	}
	if !decoded.Timers[0].Enabled {
		t.Fatalf("Export must preserve timer enabled state")
	}
	if decoded.Tasks[1].Params["report_to_penguin"] != true {
		t.Fatalf("Export must preserve task params")
	}

	// Re-importing the exported bytes sanitizes and creates new IDs.
	imported, _, err := Import(s, out)
	if err != nil {
		t.Fatalf("Import of exported profile failed: %v", err)
	}
	got := imported.Profiles[imported.Selected]
	if got.ID == p.ID || got.Device["adb"] != model.DefaultADB || got.Device["launch"] != "" || len(got.AfterQueue) != 0 || got.Timers[0].Enabled {
		t.Fatalf("re-imported profile was not sanitized")
	}

	// Export rejects invalid profile.
	invalid := model.BlankProfile("   ")
	if _, err := Export(invalid); err == nil {
		t.Fatalf("expected Export to fail on invalid profile")
	}
}

func TestWindowsRogueAndFightConversion(t *testing.T) {
	sample := map[string]any{
		"$type":                        "RoguelikeTask",
		"Theme":                        "BlackFlow",
		"Mode":                         "BlackFlowStartRun",
		"BlackFlowStartAnimal1":        "FeatheredSerpent",
		"BlackFlowStartAnimal2":        "Cat",
		"BlackFlowStartRewards":        "Pegasus, SurveyAdvance",
		"BlackFlowStartRewardPriority": []any{"SurveyAdvance", "Pegasus"},
		"BlackFlowStartUtopia":         true,
		"StartingOpers": []any{
			map[string]any{"Name": "芬", "UseSupport": true},
			map[string]any{"Name": "维什戴尔", "UseSupport": false},
		},
		"UseAdditionalStartingOpers": true,
	}
	task, ok := convertTask(sample, map[string]any{})
	if !ok {
		t.Fatalf("convertTask returned false")
	}
	if err := catalog.Validate(task.Kind, task.Params); err != nil {
		t.Fatalf("validateTask failed: %v", err)
	}
	if mode, _ := asInt64(task.Params["mode"]); mode != 30003 {
		t.Fatalf("mode = %v, want 30003", task.Params["mode"])
	}
	if rewards, _ := asUint64(task.Params["blackflow_start_rewards"]); rewards != 66 {
		t.Fatalf("blackflow_start_rewards = %v, want 66", task.Params["blackflow_start_rewards"])
	}
	if !reflect.DeepEqual(task.Params["blackflow_start_reward_priority"], []any{"survey_advance", "pegasus"}) {
		t.Fatalf("priority = %#v", task.Params["blackflow_start_reward_priority"])
	}
	if !reflect.DeepEqual(task.Params["blackflow_start_animals"], []any{"swaddled_feathered_serpent", "swaddled_cat"}) {
		t.Fatalf("animals = %#v", task.Params["blackflow_start_animals"])
	}
	opers := task.Params["core_char_list"].([]any)
	if opers[1].(map[string]any)["name"] != "维什戴尔" {
		t.Fatalf("core_char_list[1] = %#v", opers[1])
	}

	fight, ok := convertTask(map[string]any{
		"$type":                 "FightTask",
		"StagePlan":             []any{"Annihilation"},
		"UseCustomAnnihilation": true,
		"AnnihilationStage":     "LungmenDowntown@Annihilation",
		"IsInventoryTarget":     true,
		"EnableTargetDrop":      true,
		"DropId":                "30012",
		"DropCount":             20,
	}, map[string]any{})
	if !ok {
		t.Fatalf("Fight convertTask failed")
	}
	if fight.Kind != "Fight" || fight.Params["inventory_target"] != true || fight.Params["stage"] != "LungmenDowntown@Annihilation" {
		t.Fatalf("unexpected fight params: %+v", fight.Params)
	}
}

func TestWindowsStockBudgetsAndDailyMall(t *testing.T) {
	stock, ok := convertTask(map[string]any{
		"$type":       "DepotMaintainTask",
		"UpdateDepot": false,
		"PlanList": []any{
			map[string]any{
				"Stage": "1-7", "DropId": "30012", "DropCount": 30,
				"UseMedicine": true, "MedicineCount": 2,
				"UseStone": true, "StoneCount": 30,
			},
		},
	}, map[string]any{})
	if !ok {
		t.Fatalf("Stock convertTask failed")
	}
	if stock.Enabled {
		t.Fatalf("stock with stone/medicine must be disabled")
	}
	if stock.Params["update_depot"] != false {
		t.Fatalf("update_depot = %v, want false", stock.Params["update_depot"])
	}
	row := stock.Params["plans"].([]any)[0].(map[string]any)
	if _, hasStone := row["stone"]; hasStone {
		t.Fatalf("stock plan must not include stone")
	}
	if med, _ := asUint64(row["medicine"]); med != 2 {
		t.Fatalf("stock medicine = %v, want 2", row["medicine"])
	}

	mall, ok := convertTask(map[string]any{
		"$type":                "MallTask",
		"VisitFriendsOnceADay": true,
		"CreditFightOnceADay":  true,
	}, map[string]any{})
	if !ok {
		t.Fatalf("Mall convertTask failed")
	}
	if mall.Params["visit_friends_once"] != true || mall.Params["credit_fight_once"] != true {
		t.Fatalf("unexpected mall params: %+v", mall.Params)
	}
}

func TestWindowsCopilotInMemoryImport(t *testing.T) {
	payload := map[string]any{
		"Current": "旧配置",
		"Configurations": map[string]any{
			"旧配置": map[string]any{
				"TaskQueue": []any{},
				"Copilot": map[string]any{
					"TaskList": []any{
						map[string]any{
							"Name": "EX-1", "CopilotId": 42, "FilePath": `C:\ignored.json`,
							"IsRaid": true, "IsChecked": false, "IsNavNameOverride": true,
						},
						map[string]any{
							"name": "1-7", "file_path": `config\copilot\a.json`,
							"is_checked": true, "is_raid": false,
						},
						map[string]any{
							"Name": "12F", "FilePath": "config/copilot/mem_12fce_1.json", "CopilotId": 65,
						},
					},
					"UseFormation":         true,
					"SelectFormation":      3,
					"LoopTimes":            5,
					"SupportMode":          "Random",
					"EnableUserAdditional": false,
					"UserAdditional":       []any{map[string]any{"Name": "芬", "Skill": 1, "Module": 4}},
					"UseSanityPotion":      true,
				},
			},
		},
	}

	next, note, err := Import(model.Default(), mustMarshal(t, payload))
	if err != nil {
		t.Fatalf("Import failed: %v", err)
	}
	if !strings.Contains(note, "已迁移 2 份作业") ||
		!strings.Contains(note, "2 项只有编号") ||
		!strings.Contains(note, "另有 1 份需") {
		t.Fatalf("unexpected note: %s", note)
	}
	b := next.Profiles[next.Selected].Copilot
	if !b.Multi || !b.SkipAdditional {
		t.Fatalf("multi=%v skip_additional=%v", b.Multi, b.SkipAdditional)
	}
	if len(b.Items) != 2 {
		t.Fatalf("items len = %d, want 2", len(b.Items))
	}
	if b.Items[0].Filename != "maa://42" || b.Items[0].NavNameOverride != "EX-1" ||
		b.Items[0].Checked || !b.Items[0].IsRaid || b.Items[0].WindowsID == nil || *b.Items[0].WindowsID != 42 {
		t.Fatalf("unexpected item[0]: %+v", b.Items[0])
	}
	if b.Items[1].Filename != "maa://65" || b.Items[1].Kind != "Paradox" || !b.Items[1].Checked {
		t.Fatalf("unexpected item[1]: %+v", b.Items[1])
	}
	if n, _ := asInt64(b.Options["formation_index"]); n != 3 {
		t.Fatalf("formation_index = %v", b.Options["formation_index"])
	}
	if n, _ := asInt64(b.Options["support_unit_usage"]); n != 3 {
		t.Fatalf("support_unit_usage = %v", b.Options["support_unit_usage"])
	}
	if n, _ := asInt64(b.Options["loop_times"]); n != 5 {
		t.Fatalf("loop_times = %v", b.Options["loop_times"])
	}
	if b.Options["formation"] != false {
		t.Fatalf("formation should be false")
	}
	if _, hasPotion := b.Options["use_sanity_potion"]; hasPotion {
		t.Fatalf("use_sanity_potion should not be copied")
	}
	extra := b.Options["user_additional"].([]any)[0].(map[string]any)
	if extra["name"] != "芬" {
		t.Fatalf("user_additional = %+v", extra)
	}
	if m, _ := asInt64(extra["module"]); m != 4 {
		t.Fatalf("module = %v", extra["module"])
	}
}

func TestWindowsHighRiskTasksDisabledAndWeeklyScheduleEdgeCases(t *testing.T) {
	payload := map[string]any{
		"Current": "安全检查",
		"Configurations": map[string]any{
			"安全检查": map[string]any{
				"TaskQueue": []any{
					map[string]any{"$type": "CustomTask", "CustomTaskName": "SS@Store@Begin, Extra"},
					map[string]any{
						"$type": "OperProgressTask",
						"Plans": []any{map[string]any{
							"Name": "芬", "Role": "Unknown", "Elite": 0, "SkillLevel": 7, "SkillMastery": []any{1, 2, 3},
						}},
					},
					map[string]any{
						"$type": "InfrastTask", "Mode": "Custom", "PlanSelect": 2, "CustomFileType": "153.json",
					},
					map[string]any{
						"$type": "SingleStepTask",
					},
					map[string]any{
						"$type": "AwardTask", "Award": true, "UseWeeklySchedule": true,
						"WeeklySchedule": map[string]any{
							"Monday": false, "Tuesday": false, "Wednesday": false, "Thursday": false,
							"Friday": false, "Saturday": false, "Sunday": false,
						},
					},
					map[string]any{
						"$type": "RoguelikeTask", "Theme": "Phantom", "Mode": "UnknownFutureMode",
					},
				},
			},
		},
	}

	next, note, err := Import(model.Default(), mustMarshal(t, payload))
	if err != nil {
		t.Fatalf("Import failed: %v", err)
	}
	p := next.Profiles[next.Selected]
	if len(p.Tasks) != 6 {
		t.Fatalf("tasks len = %d, want 6", len(p.Tasks))
	}
	for i, task := range p.Tasks {
		if task.Enabled {
			t.Fatalf("task[%d] (%s) should be disabled", i, task.Kind)
		}
	}
	if !strings.Contains(note, "停用待复核 6 项") {
		t.Fatalf("expected 6 needs_review in note: %s", note)
	}
	if !reflect.DeepEqual(p.Tasks[0].Params["task_names"], []any{"SS@Store@Begin", "Extra"}) {
		t.Fatalf("custom task_names = %#v", p.Tasks[0].Params["task_names"])
	}
	plan := p.Tasks[1].Params["plans"].([]any)[0].(map[string]any)
	if _, hasRole := plan["role"]; hasRole {
		t.Fatalf("Unknown role should be stripped")
	}
	if _, hasElite := plan["elite"]; hasElite {
		t.Fatalf("zero elite should be stripped")
	}
	if sl, _ := asInt64(plan["skill_level"]); sl != 7 {
		t.Fatalf("skill_level = %v, want 7", plan["skill_level"])
	}
	if p.Tasks[2].Params["filename"] != "builtin://153.json" {
		t.Fatalf("infrast filename = %v", p.Tasks[2].Params["filename"])
	}
	if p.Tasks[4].Days != [7]bool{true, true, true, true, true, true, true} {
		t.Fatalf("all-false weekly schedule should reset days to every day")
	}
}

func TestUniqueAndAdditionalWindowsMappings(t *testing.T) {
	s := model.Default()
	if got := Unique(s, " 日常托管 "); got != "日常托管 2" {
		t.Fatalf("Unique = %q, want 日常托管 2", got)
	}
	s.Profiles = append(s.Profiles, model.BlankProfile("日常托管 2"))
	if got := Unique(s, "日常托管"); got != "日常托管 3" {
		t.Fatalf("Unique = %q, want 日常托管 3", got)
	}

	// Windows timers with CustomConfig=false attach to Current.
	payload := map[string]any{
		"Current": "主号",
		"Configurations": map[string]any{
			"主号": map[string]any{
				"Gui": map[string]any{
					"RuntimeSettings": map[string]any{"ClientType": "Bilibili", "StartGame": true},
					"ConnectSettings": map[string]any{"TouchMode": "MaaFwAdb", "EnableAdbLite": true},
				},
				"TaskQueue": []any{
					map[string]any{"$type": "StartUpTask"},
					map[string]any{
						"$type":      "RecruitTask",
						"Level3Time": 460, "Level4Time": 540,
						"Level3RecruitmentPermitReserveEnabled": true, "Level3RecruitmentPermitReserve": 5,
						"PreferTagEnabled": true, "Level3PreferTags": []any{"治疗"},
						"PreserveTagEnabled": true, "PreserveTagList": []any{"支援机械"},
					},
					map[string]any{
						"$type": "InfrastTask", "Mode": "Rotation",
						"FiammettaTarget1": "巫恋", "FiammettaTarget2": "", "FiammettaTarget3": "龙舌兰",
					},
					map[string]any{
						"$type": "RoguelikeTask", "Theme": "Sami", "Mode": "Collectible",
						"SamiNewSquad2StartingFoldartal": true, "SamiNewSquad2StartingFoldartals": "密文A，密文B|密文C",
						"SamiFirstFloorFoldartal": true, "SamiFirstFloorFoldartals": "首层板",
						"ExpectedCollapsalParadigms": "范式1;范式2",
						"CollectibleStartAwards":     "HotWater|Hope|Key",
					},
					map[string]any{
						"$type": "RoguelikeTask", "Theme": "JieGarden", "Mode": "FindPlaytime",
						"FindPlaytimeTarget": "Shu",
					},
					map[string]any{
						"$type": "RoguelikeTask", "Theme": "BlackFlow", "Mode": "BlackFlowBabyAnimal",
						"BlackFlowCultivationTarget": "Cerberus",
					},
					map[string]any{
						"$type": "RoguelikeTask", "Theme": "BlackFlow", "Mode": "Exp",
						"BlackFlowEnding": "Ending2", "StartWithSeed": true, "Seed": "ABC123",
					},
					map[string]any{"$type": "SwitchThemeTask", "Themes": []any{"银凇"}},
				},
			},
			"小号": map[string]any{"TaskQueue": []any{}},
		},
		"Timers": map[string]any{
			"CustomConfig": false,
			"List":         []any{map[string]any{"Config": "小号", "Hour": 7, "Minute": 30}},
		},
	}

	next, _, err := Import(model.Default(), mustMarshal(t, payload))
	if err != nil {
		t.Fatalf("Import failed: %v", err)
	}
	p := next.Profiles[next.Selected]
	if p.Name != "主号" || p.Device["client"] != "Bilibili" || p.Device["touch"] != "MaaFwAdb" || p.Device["lite"] != true {
		t.Fatalf("unexpected profile/device: %s %+v", p.Name, p.Device)
	}
	if len(p.Timers) != 1 || p.Timers[0].Time != "07:30" {
		t.Fatalf("expected timer on Current when CustomConfig=false, got %+v", p.Timers)
	}
	if p.Tasks[0].Params["start_game_enabled"] != true {
		t.Fatalf("StartUp start_game_enabled = %v", p.Tasks[0].Params["start_game_enabled"])
	}
	if !reflect.DeepEqual(p.Tasks[1].Params["first_tags"], []any{"治疗"}) ||
		!reflect.DeepEqual(p.Tasks[1].Params["preserve_tags"], []any{"支援机械"}) {
		t.Fatalf("Recruit tags = %+v", p.Tasks[1].Params)
	}
	if m, _ := asInt64(p.Tasks[2].Params["mode"]); m != 20000 {
		t.Fatalf("Infrast rotation mode = %v", p.Tasks[2].Params["mode"])
	}
	if !reflect.DeepEqual(p.Tasks[2].Params["fiammetta_targets"], []any{"巫恋", "龙舌兰"}) {
		t.Fatalf("fiammetta_targets = %#v", p.Tasks[2].Params["fiammetta_targets"])
	}
	// Sami should keep hot_water & hope, drop Mizuki-only key.
	samiAwards := p.Tasks[3].Params["collectible_mode_start_list"].(map[string]any)
	if samiAwards["hot_water"] != true || samiAwards["hope"] != true || samiAwards["key"] != nil {
		t.Fatalf("unexpected Sami awards: %+v", samiAwards)
	}
	if !reflect.DeepEqual(p.Tasks[3].Params["start_foldartal_list"], []any{"密文A", "密文B", "密文C"}) {
		t.Fatalf("start_foldartal_list = %#v", p.Tasks[3].Params["start_foldartal_list"])
	}
	if p.Tasks[3].Params["first_floor_foldartal"] != "首层板" {
		t.Fatalf("first_floor_foldartal = %v", p.Tasks[3].Params["first_floor_foldartal"])
	}
	if target, _ := asInt64(p.Tasks[4].Params["find_playTime_target"]); target != 2 {
		t.Fatalf("find_playTime_target = %v, want 2", p.Tasks[4].Params["find_playTime_target"])
	}
	if p.Tasks[5].Params["blackflow_strategy"] != "baby_animal" || p.Tasks[5].Params["blackflow_cultivation_target"] != "swaddled_cerberus" {
		t.Fatalf("baby_animal params = %+v", p.Tasks[5].Params)
	}
	if p.Tasks[6].Params["blackflow_strategy"] != "ending2" || p.Tasks[6].Params["start_with_seed"] != "ABC123" {
		t.Fatalf("ending2 params = %+v", p.Tasks[6].Params)
	}

	// Unknown client type and invalid run duration limit must fail cleanly.
	badClient := map[string]any{
		"Configurations": map[string]any{
			"A": map[string]any{
				"Gui":       map[string]any{"RuntimeSettings": map[string]any{"ClientType": "Mars"}},
				"TaskQueue": []any{},
			},
		},
	}
	if _, _, err := Import(model.Default(), mustMarshal(t, badClient)); err == nil {
		t.Fatalf("expected error on unknown ClientType")
	}
	badLimit := map[string]any{
		"Configurations": map[string]any{
			"A": map[string]any{
				"Gui": map[string]any{"RuntimeSettings": map[string]any{
					"EnableRunDurationLimit": true, "RunDurationLimitMinutes": 0,
				}},
				"TaskQueue": []any{},
			},
		},
	}
	if _, _, err := Import(model.Default(), mustMarshal(t, badLimit)); err == nil {
		t.Fatalf("expected error on invalid RunDurationLimitMinutes")
	}
}

func TestWindowsStagePlanKeepsCurrentStage(t *testing.T) {
	task, ok := convertTask(map[string]any{
		"$type": "FightTask", "UseOptionalStage": true,
		"StagePlan": []any{"CE", "", "1-7"},
	}, nil)
	if !ok || task.Params["stage"] != "CE" || !reflect.DeepEqual(task.Params["backup_stages"], []any{"", "1-7"}) {
		t.Fatalf("Windows stage priority changed: %v", task.Params)
	}
	if err := catalog.Validate("Fight", task.Params); err != nil {
		t.Fatal(err)
	}
}

func TestImportStripsAVDStartup(t *testing.T) {
	p := model.BlankProfile("external")
	p.ADBDebug = model.ADBDebug{Address: "127.0.0.1:5555", ADB: "/untrusted/adb", Launch: "/untrusted.app"}
	p.Device["address"], p.Device["avd_name"] = "emulator-5564", "Test_CN"
	if data, err := Export(p); err != nil || strings.Contains(string(data), "untrusted") {
		t.Fatal("export included inactive paths", err)
	}
	next, _, err := Import(model.Default(), mustMarshal(t, p))
	if err != nil {
		t.Fatal(err)
	}
	if next.Profiles[next.Selected].Device["avd_name"] != "" {
		t.Fatal("import retained AVD startup")
	}
	if next.Profiles[next.Selected].ADBDebug != (model.ADBDebug{}) {
		t.Fatal("import retained manual ADB executable paths")
	}
}
