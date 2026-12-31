package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	profileID   = "01234567-89ab-4cde-8fab-0123456789ab"
	taskA       = "11111111-1111-4111-8111-111111111111"
	taskB       = "22222222-2222-4222-8222-222222222222"
	allDays     = `[true,true,true,true,true,true,true]`
	taskJSON    = `{"id":"` + taskA + `","kind":"Fight","enabled":true,"params":{"stage":"1-7"}}`
	timerJSON   = `{"enabled":false,"time":"08:00","days":` + allDays + `}`
	profileJSON = `{"id":"` + profileID + `","name":"日常","device":{},"tasks":[` + taskJSON + `],"timers":[` + timerJSON + `]}`
	baseJSON    = `{"profiles":[` + profileJSON + `]}`
)

func readSettings(t *testing.T, data string) *Settings {
	t.Helper()
	s, err := Decode([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func writeSettings(t *testing.T, s *Settings) string {
	t.Helper()
	b, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLocalCompilationRequiresOptIn(t *testing.T) {
	s := readSettings(t, `{"core_channel":"alpha","auto_core":true,"auto_resource":true}`)
	if s.AutoCoreML || s.AutoPrebuilt {
		t.Fatal("automatic compilation enabled by a legacy profile")
	}
	s.AutoCoreML = true
	if !readSettings(t, writeSettings(t, s)).AutoCoreML {
		t.Fatal("lost explicit opt-in")
	}
	s.AutoPrebuilt = true
	if _, err := Encode(s); err == nil {
		t.Fatal("two mutually exclusive automatic modes")
	}
	s.AutoCoreML = false
	if got := readSettings(t, writeSettings(t, s)); !got.AutoPrebuilt || got.AutoCoreML {
		t.Fatal("prebuilt enabled source compilation")
	}
}

func TestSettingsDefaultsAndLegacyIDs(t *testing.T) {
	s := readSettings(t, `{"app_repo":"old/repo","auto_client":true,"VERSION":99,"unknown":1,"unknown":2}`)
	if s.Version != 1 || s.Selected != 0 || s.CoreChannel != "stable" || s.Onboarding != "welcome" ||
		!s.PreventSleep || !s.AutoResource || !s.AutoClient || s.AutoInstallClient || s.AutoCore ||
		s.MenuBar || s.Dark || s.UpdateHours != 6 || s.UpdateLeadMinutes != 5 || len(s.Profiles) != 1 {
		t.Fatal("incorrect settings defaults")
	}
	p := s.Profiles[0]
	if p.Name != "日常托管" || len(p.Tasks) != 7 || len(p.Timers) != 1 || p.Timers[0].Time != "08:00" ||
		p.Timers[0].Enabled || p.Device["adb"] != DefaultADB || p.Device["address"] != "127.0.0.1:5555" ||
		p.Device["wait_seconds"] != json.Number("10") || p.ScheduledStart != "queue" {
		t.Fatal("incorrect profile defaults")
	}
	for i, kind := range []string{"StartUp", "Fight", "Recruit", "Infrast", "Mall", "Award", "Roguelike"} {
		task := p.Tasks[i]
		if task.Kind != kind || task.Enabled != (kind != "Mall" && kind != "Roguelike") || task.Days != everyDay() ||
			!validID(task.ID) || task.ID[14] != '4' || !strings.ContainsRune("89ab", rune(task.ID[19])) {
			t.Fatalf("bad starter %s", kind)
		}
	}
	p.Tasks[2].Params["select"].([]any)[0] = 0
	if NewTask("Recruit").Params["select"].([]any)[0] != json.Number("4") {
		t.Fatal("starter mutated the catalog")
	}
	data := writeSettings(t, s)
	for _, key := range []string{"app_repo", "VERSION", "unknown", "copilot", "push", "task_ids"} {
		if strings.Contains(data, `"`+key+`":`) {
			t.Fatalf("unexpected field %s", key)
		}
	}
	for _, part := range []string{`"auto_install_client": false`, `"after_queue": "none"`, `"last": null`, `"once": false`} {
		if !strings.Contains(data, part) {
			t.Fatalf("missing %s", part)
		}
	}
	old := strings.Replace(baseJSON, `"id":"`+taskA+`",`, "", 1)
	legacy := readSettings(t, old)
	first := legacy.Profiles[0].Tasks[0]
	if !validID(first.ID) || first.Days != everyDay() {
		t.Fatal("invalid legacy defaults")
	}
	one := writeSettings(t, legacy)
	two := writeSettings(t, readSettings(t, one))
	if one != two {
		t.Fatal("legacy ID changed on round trip")
	}
}

func TestFullRoundTrip(t *testing.T) {
	const input = `{
	"version":1,"auto_client":false,"auto_install_client":true,"update_lead_minutes":0,
	"prevent_sleep":false,"auto_core":true,"auto_resource":false,"menu_bar":true,"dark":true,
	"update_hours":168,"onboarding":"complete","core_channel":"alpha","selected":0,
	"profiles":[{
		"id":"{01234567-89AB-4CDE-8FAB-0123456789AB}","name":"中文<>&\ud83d\udc31",
		"device":{"touch":"MacPlayTools","adb":"","client":"YoStarEN","capture":"MacBGR","wait_seconds":0,
			"launch":"/应用程序/中文.app","gpu":true,"bluestacks_fullscreen":true,"unknown_device":true},
		"tasks":[{"id":"11111111111141118111111111111111","name":"同名","kind":"Fight","enabled":false,
			"params":{"times":"legacy","n":1,"n":2,"upstream":{"rows":[null,true,18446744073709551615,-9223372036854775808,1.2e-10,"\\ud800"]}}}],
		"timers":[{"id":"temporary","time":"23:59","days":[false,false,true,true,false,true,false],
			"last":"2024-02-29","once":true,"enabled":true,"task_ids":[]}],
		"notify":true,"back_home":true,"scheduled_power":true,"scheduled_start":"interrupt",
		"run_limit_minutes":10080,"reminder_minutes":120,"after_queue":["sleep","close_emulator","close_game","sleep"],
		"push":{"bark":{"enabled":true,"target":"sentinel"},"webhook":{}},
		"copilot":{"multi":true,"single":null,"skip_additional":true,
			"items":[{"filename":"maa://4294967295","stage":"EX-1","title":"测试","kind":"Normal","checked":true,"is_raid":false,
				"windows_id":4294967295,"nav_name_override":"EX-1","id":10}],
			"options":{"loop_times":9999,"user_additional":[{"name":"远山","module":-1,"skill":3,"extra":9007199254740993}]}}
	}]}`
	s := readSettings(t, input)
	p := s.Profiles[0]
	if p.ID != profileID || p.Tasks[0].ID != taskA || p.Name != "中文<>&🐱" || p.Tasks[0].Params["n"] != json.Number("2") ||
		p.Device["wait_seconds"] != json.Number("0") || !s.AutoInstallClient || s.AutoClient || s.PreventSleep || s.UpdateLeadMinutes != 0 {
		t.Fatal("explicit settings lost")
	}
	rows := p.Tasks[0].Params["upstream"].(map[string]any)["rows"].([]any)
	if rows[2] != json.Number("18446744073709551615") || rows[3] != json.Number("-9223372036854775808") ||
		rows[4] != json.Number("1.2e-10") || rows[5] != `\ud800` {
		t.Fatal("nested parameter values changed")
	}
	if !slices.Equal(p.AfterQueue, Actions{"close_game", "close_emulator", "sleep"}) {
		t.Fatal("incorrect action order")
	}
	data := writeSettings(t, s)
	if !strings.HasPrefix(data, "{\n  \"onboarding\": ") || !strings.HasSuffix(data, "}\n") || !strings.Contains(data, "中文<>&🐱") ||
		strings.Contains(data, "unknown_device") || strings.Contains(data, "temporary") || !strings.Contains(data, `"single": null`) ||
		!strings.Contains(data, `"task_ids": []`) || !strings.Contains(data, "18446744073709551615") || !strings.Contains(data, "9007199254740993") {
		t.Fatal("settings output did not match the v1 JSON contract")
	}
	if writeSettings(t, readSettings(t, data)) != data {
		t.Fatal("settings changed on second encode")
	}
	cloned := s.Clone()
	*cloned.Profiles[0].Copilot.Items[0].WindowsID = 42
	cloned.Profiles[0].Copilot.Options["user_additional"].([]any)[0].(map[string]any)["name"] = "改名"
	cloned.Profiles[0].AfterQueue[0] = "sleep"
	*cloned.Profiles[0].Timers[0].Last = "2025-01-01"
	cloned.Profiles[0].Push["bark"].(map[string]any)["target"] = "changed"
	if writeSettings(t, s) != data {
		t.Fatal("clone mutated the original")
	}
}

func TestTimerScopeAndActions(t *testing.T) {
	for _, tc := range []struct {
		field string
		want  *[]string
	}{
		{"", nil}, {`,"task_ids":null`, nil}, {`,"task_ids":[]`, &[]string{}},
		{`,"task_ids":["` + taskB + `","` + taskA + `","` + taskB + `"]`, &[]string{taskA, taskB}},
	} {
		input := strings.Replace(baseJSON, timerJSON, strings.TrimSuffix(timerJSON, "}")+tc.field+"}", 1)
		s := readSettings(t, input)
		timer := s.Profiles[0].Timers[0]
		if !reflect.DeepEqual(timer.TaskIDs, tc.want) || timer.Includes(s.Profiles[0].Tasks[0]) != (tc.want == nil || len(*tc.want) > 0) {
			t.Fatalf("incorrect scope for %s", tc.field)
		}
		data := writeSettings(t, s)
		if strings.Contains(data, `"task_ids"`) != (tc.want != nil) || strings.Contains(data, timer.ID) {
			t.Fatal("wrong serialized timer fields")
		}
	}
	var explicit []string
	timer := NewTimer("00:00")
	timer.TaskIDs = &explicit
	b, err := json.Marshal(timer)
	if err != nil || !bytes.Contains(b, []byte(`"task_ids":[]`)) {
		t.Fatal("nil backing slice widened selection")
	}
	for input, want := range map[string]string{
		`"none"`: `"none"`, `[]`: `"none"`, `["shutdown","shutdown"]`: `"shutdown"`, `"close_game"`: `"close_game"`,
		`["shutdown","close_game","close_game"]`: `["close_game","shutdown"]`,
	} {
		var a Actions
		if err := json.Unmarshal([]byte(input), &a); err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(a)
		if err != nil || string(out) != want {
			t.Fatalf("actions %s -> %s", input, out)
		}
	}
}

func TestMalformedSettings(t *testing.T) {
	bad := []string{
		"", "null", "[]", "{", "\ufeff{}", "{}{}", "{} garbage", `{"dark":true,"d\u0061rk":false}`,
		`{"profiles":null}`, `{"profiles":[]}`, `{"profiles":[null]}`, `{"profiles":[{}]}`, `{"auto_install_client":null}`,
		`{"version":0}`, `{"version":2}`, `{"version":1.0}`, `{"version":1e0}`, `{"version":4294967297}`,
		`{"selected":1}`, `{"selected":-0}`, `{"selected":-1}`, `{"selected":18446744073709551615}`,
		`{"core_channel":"Stable"}`, `{"onboarding":1}`, `{"update_hours":0}`, `{"update_hours":169}`, `{"update_lead_minutes":61}`,
		`{"update_lead_minutes":1e500}`, `{"update_hours":null}`, `{"auto_client":1}`,
	}
	for _, data := range bad {
		if _, err := Decode([]byte(data)); err == nil {
			t.Errorf("bad settings accepted: %q", data)
		}
	}
	tests := [][2]string{
		{`"name":"日常",`, ""}, {`"name":"日常"`, `"name":"   "`}, {`"name":"日常"`, `"name":"\ud800"`},
		{`"name":"日常"`, `"name":"\udf00"`}, {"日常", string([]byte{0xff})}, {`"device":{},`, ""},
		{`"device":{}`, `"device":null`}, {`"device":{}`, `"device":{"gpu":null}`}, {`"device":{}`, `"device":{"client":1}`},
		{`"device":{}`, `"device":{"gpu":true,"gpu":false}`}, {`"device":{}`, `"device":{"wait_seconds":1e2}`},
		{`"device":{}`, `"device":{"adb":"/bad$path"}`}, {`"device":{}`, `"device":{"touch":"MaaTouch"}`},
		{`"device":{}`, `"device":{"address":"-command"}`}, {`"device":{}`, `"device":{"launch":"file.app"}`},
		{`"name":"日常"`, `"name":"日常","name":"别名"`}, {`"tasks":`, `"Tasks":`}, {`"timers":`, `"TIMERS":`},
		{profileID, "broken"}, {taskA, ""}, {`"id":"` + taskA + `"`, `"id":null`}, {taskJSON, taskJSON + "," + taskJSON},
		{`"enabled":true,`, ""}, {`"enabled":true`, `"enabled":null`}, {`"kind":"Fight",`, ""}, {`"kind":"Fight"`, `"kind":"fight"`},
		{`"params":{"stage":"1-7"}`, `"params":null`}, {`"params":{"stage":"1-7"}`, `"params":[]`},
		{`"params":{"stage":"1-7"}`, `"params":{},"params":{}`}, {`"stage":"1-7"`, `"x":1e999`},
		{allDays, `[true,true,true,true,true,true]`}, {allDays, `[true,true,true,true,true,true,true,false]`},
		{allDays, `[true,true,true,true,true,true,null]`}, {allDays, `[false,false,false,false,false,false,false]`},
		{`"time":"08:00",`, ""}, {"08:00", "8:00"}, {"08:00", "24:00"},
		{`"time":"08:00"`, `"time":"08:00","last":"2025-02-29"`}, {`"time":"08:00"`, `"time":"08:00","task_ids":[null]`},
		{profileJSON, profileJSON + "," + strings.Replace(profileJSON, "日常", "其他", 1)},
		{profileJSON, profileJSON + "," + strings.Replace(strings.Replace(profileJSON, profileID, taskB, 1), "日常", " 日常 ", 1)},
	}
	for i, tc := range tests {
		input := strings.Replace(baseJSON, tc[0], tc[1], 1)
		if input == baseJSON {
			t.Fatalf("invalid test variation %d", i)
		}
		if _, err := Decode([]byte(input)); err == nil {
			t.Errorf("accepted invalid variation %d: %q", i, tc)
		}
	}
	for _, field := range []string{
		`"reminder_minutes":121`, `"run_limit_minutes":10081`, `"scheduled_start":"Queue"`, `"scheduled_power":null`,
		`"after_queue":["none"]`, `"after_queue":["sleep","shutdown"]`, `"after_queue":null`, `"after_queue":"CloseGame"`,
		`"push":{"Bark":{}}`, `"push":{"bark":null}`, `"push":{"webhook":{"target":false}}`,
		`"push":{"bark":{"additional":null}}`, `"push":{"bark":{"additional":[null]}}`,
		`"push":{"bark":{"additional":[{"enabled":"yes"}]}}`, `"push":{"webhook":{"additional":[]}}`,
		`"copilot":null`, `"copilot":{"items":null}`, `"copilot":{"options":{"unknown":true}}`,
		`"copilot":{"options":{"user_additional":[{"name":"甲","skill":4}]}}`, `"copilot":{"single":{"filename":"a"}}`,
	} {
		data := strings.Replace(baseJSON, `"device":{}`, `"device":{},`+field, 1)
		if _, err := Decode([]byte(data)); err == nil {
			t.Errorf("invalid profile field accepted: %s", field)
		}
	}
}

func TestEncodeRejectsInvalidEdits(t *testing.T) {
	for _, edit := range []func(*Settings){
		func(s *Settings) { s.Selected = -1 },
		func(s *Settings) { s.Profiles[0].Tasks[0].Days = [7]bool{} },
		func(s *Settings) { s.Profiles[0].Tasks[0].Params["bad"] = json.Number("1e500") },
		func(s *Settings) { s.Profiles[0].Tasks[0].Params["bad"] = math.NaN() },
		func(s *Settings) { s.Profiles[0].Tasks[0].Params["bad"] = []any{string([]byte{0xff})} },
		func(s *Settings) { s.Profiles[0].Device["wait_seconds"] = 601 },
		func(s *Settings) { s.Profiles[0].Timers[0].Time = "00:60" },
	} {
		s := Default()
		edit(s)
		if out, err := Encode(s); err == nil || len(out) > 0 {
			t.Error("invalid in-memory edit encoded")
		}
	}
}

func TestWorkerAndPushIsolation(t *testing.T) {
	data := strings.Replace(baseJSON, `"device":{}`, `"device":{},"push":{"webhook":{"target":"TEST_SENTINEL","enabled":true}}`, 1)
	s := readSettings(t, data)
	p := s.Profiles[0]
	if !strings.Contains(writeSettings(t, s), "TEST_SENTINEL") {
		t.Fatal("settings lost local push credentials")
	}
	for _, debug := range []string{fmt.Sprint(p), fmt.Sprintf("%#v", p), fmt.Sprintf("%+v", s)} {
		if strings.Contains(debug, "TEST_SENTINEL") {
			t.Fatal("credentials in diagnostics")
		}
	}
	job := p.WithoutPush()
	job.Timers = nil
	job.Tasks[0].Params["payload"] = json.Number("18446744073709551615")
	b, err := json.Marshal(job)
	if err != nil || bytes.Contains(b, []byte("TEST_SENTINEL")) || bytes.Contains(b, []byte(`"push"`)) {
		t.Fatal("worker has push credentials")
	}
	var roundTrip Profile
	if err := json.Unmarshal(b, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.Tasks[0].Params["payload"] != json.Number("18446744073709551615") || roundTrip.Timers == nil {
		t.Fatal("invalid worker round trip")
	}
	if p.Tasks[0].Params["payload"] != nil || len(p.Push) != 1 {
		t.Fatal("worker snapshot mutated saved profile")
	}
	bad := strings.Replace(data, `"enabled":true`, `"enabled":"TEST_SENTINEL"`, 1)
	if _, err := Decode([]byte(bad)); err == nil || strings.Contains(err.Error(), "TEST_SENTINEL") {
		t.Fatal("malformed destination leaked credentials")
	}
}

func TestAVDSettings(t *testing.T) {
	s := readSettings(t, baseJSON)
	if strings.Contains(writeSettings(t, s), "avd_name") {
		t.Fatal("changed legacy device output")
	}
	d := s.Profiles[0].Device
	d["address"], d["avd_name"] = "emulator-5564", "Test_CN-1.2"
	if readSettings(t, writeSettings(t, s)).Profiles[0].Device["avd_name"] != "Test_CN-1.2" {
		t.Fatal("lost AVD name")
	}
	for k, values := range map[string][]string{
		"avd_name": {"-wipe-data", "../Other", "two words", "foo\n", "x;cmd"},
		"address":  {"emulator-5565", "emulator-05554", "emulator-5684", "127.0.0.1:5555"},
		"launch":   {"/Applications/Test.app"},
		"touch":    {"MacPlayTools"},
	} {
		for _, v := range values {
			bad := s.Clone()
			bad.Profiles[0].Device[k] = v
			if _, err := Encode(bad); err == nil {
				t.Fatalf("accepted %s=%q", k, v)
			}
		}
	}
}
