package copilot

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func ordinaryDoc(difficulty int) map[string]any {
	return map[string]any{
		"stage_name": "main_01-07",
		"difficulty": difficulty,
		"doc":        map[string]any{"title": "主线 · 1-7"},
		"opers":      []any{map[string]any{"name": "棘刺", "skill": 3}},
		"groups":     []any{map[string]any{"name": "先锋", "opers": []any{map[string]any{"name": "芬"}}}},
		"actions":    []any{map[string]any{"type": "SpeedUp"}},
	}
}

func paradoxDoc(stage string) map[string]any {
	return map[string]any{
		"stage_name": stage,
		"opers":      []any{},
		"actions":    []any{},
	}
}

func sssDoc() map[string]any {
	return map[string]any{
		"type":       "SSS",
		"stage_name": "在建地块",
		"equipment":  []any{"A", "B", "a", "b"},
		"tool_men":   map[string]any{"Warrior": 2, "Caster": 0},
		"stages": []any{
			map[string]any{
				"stage_name":       "lt_01-01",
				"strategies":       []any{map[string]any{"tool_men": map[string]any{"Warrior": 1}, "location": []any{3, 4}}},
				"draw_as_possible": true,
				"actions":          []any{map[string]any{"type": "Deploy"}},
			},
		},
	}
}

func setupOverview(t *testing.T, layer string) {
	t.Helper()
	writeJSON(t, filepath.Join(layer, "resource", "Arknights-Tile-Pos", "overview.json"), map[string]any{
		"stage":  map[string]any{"levelId": "obt/main/level_main_01-07", "stageId": "main_01-07", "code": "1-7", "name": "暴君"},
		"memory": map[string]any{"stageId": "mem_12fce_1", "code": "悖论·12F", "name": "记忆"},
		"sss":    map[string]any{"stageId": "lt_01-01", "code": "LT-1", "name": "第一层"},
	})
}

func TestVerifyCoreOfflineScenarios(t *testing.T) {
	home := t.TempDir()
	coreLayer := filepath.Join(home, "runtime", "v6.23.5")
	setupOverview(t, coreLayer)
	layers := []string{coreLayer}

	ordinary := filepath.Join(coreLayer, "resource", "copilot", "OF-1_credit_fight.json")
	sssFile := filepath.Join(coreLayer, "resource", "copilot", "常驻", "SSS_example.json")
	paradox := filepath.Join(home, "paradox.json")
	writeJSON(t, ordinary, ordinaryDoc(1))
	writeJSON(t, sssFile, sssDoc())
	writeJSON(t, paradox, paradoxDoc("mem_12fce_1"))
	writeJSON(t, filepath.Join(home, "copilot", "42.json"), ordinaryDoc(1))
	writeJSON(t, filepath.Join(home, "copilot", "s14.json"), []any{42})

	pid := "11111111-1111-4111-8111-111111111111"
	rosterPath := filepath.Join(home, "results", pid, "OperBox.json")
	writeJSON(t, rosterPath, map[string]any{
		"own_opers": []any{map[string]any{"name": "芬", "id": "char_123_fang", "own": true, "level": 55, "elite": 1}},
	})

	// 1. Default Copilot
	got, err := Resolve(home, layers, pid, "Copilot", map[string]any{
		"filename": ordinary, "loop_times": 1, "formation": false, "use_sanity_potion": false,
	})
	if err != nil {
		t.Fatalf("Copilot single failed: %v", err)
	}
	if got["filename"] != ordinary || got["loop_times"] != 1 {
		t.Fatalf("unexpected Copilot single: %#v", got)
	}

	// 2. Default ParadoxCopilot (list of strings -> id: -1)
	got, err = Resolve(home, layers, pid, "ParadoxCopilot", map[string]any{"list": []any{paradox}})
	if err != nil {
		t.Fatalf("ParadoxCopilot default failed: %v", err)
	}
	list := got["list"].([]any)
	if len(list) != 1 || !reflect.DeepEqual(list[0], map[string]any{"filename": paradox, "id": -1}) {
		t.Fatalf("unexpected ParadoxCopilot list: %#v", list)
	}

	// 3. Default SSSCopilot
	got, err = Resolve(home, layers, pid, "SSSCopilot", map[string]any{"filename": sssFile, "loop_times": 1})
	if err != nil {
		t.Fatalf("SSSCopilot failed: %v", err)
	}
	if got["filename"] != sssFile || got["loop_times"] != 1 {
		t.Fatalf("unexpected SSSCopilot: %#v", got)
	}

	// 4. Copilot batch
	batchIn := map[string]any{
		"copilot_list":       []any{map[string]any{"filename": ordinary, "nav_name_override": "OF-1", "is_raid": false}},
		"formation":          true,
		"formation_index":    1,
		"support_unit_usage": 2,
		"support_unit_name":  "艾雅法拉",
		"user_additional":    []any{map[string]any{"name": "芬", "skill": 1}},
	}
	got, err = Resolve(home, layers, pid, "Copilot", batchIn)
	if err != nil {
		t.Fatalf("Copilot batch failed: %v", err)
	}
	items := got["copilot_list"].([]any)
	wantItem := map[string]any{"filename": ordinary, "id": 0, "is_raid": false, "nav_name_override": "OF-1"}
	if len(items) != 1 || !reflect.DeepEqual(items[0], wantItem) {
		t.Fatalf("unexpected Copilot batch items: %#v", items)
	}

	// 5. Copilot roster
	got, err = Resolve(home, layers, pid, "Copilot", map[string]any{
		"filename": ordinary, "formation": true, "assist_operbox": true, "loop_times": 1,
	})
	if err != nil {
		t.Fatalf("Copilot roster failed: %v", err)
	}
	if got["operbox_data_path"] != rosterPath {
		t.Fatalf("expected operbox_data_path=%q, got %#v", rosterPath, got["operbox_data_path"])
	}

	// 6. Paradox batch with explicit id
	got, err = Resolve(home, layers, pid, "ParadoxCopilot", map[string]any{
		"list": []any{map[string]any{"filename": paradox, "id": json.Number("1")}},
	})
	if err != nil {
		t.Fatalf("Paradox batch failed: %v", err)
	}
	if !reflect.DeepEqual(got["list"], []any{map[string]any{"filename": paradox, "id": 1}}) {
		t.Fatalf("unexpected Paradox batch: %#v", got["list"])
	}

	// 7. Copilot cached URIs maa://42 + maa://s14
	got, err = Resolve(home, layers, pid, "Copilot", map[string]any{
		"copilot_list": []any{
			map[string]any{"filename": "maa://42"},
			map[string]any{"filename": "maa://s14"},
		},
	})
	if err != nil {
		t.Fatalf("Copilot cached URIs failed: %v", err)
	}
	cached42 := filepath.Join(home, "copilot", "42.json")
	wantCached := []any{
		map[string]any{"filename": cached42, "id": 0, "is_raid": false},
		map[string]any{"filename": cached42, "id": 1, "is_raid": false},
	}
	if !reflect.DeepEqual(got["copilot_list"], wantCached) {
		t.Fatalf("unexpected cached URIs: %#v", got["copilot_list"])
	}
}

func TestCachedSetsDifficultyAndMissingCacheErrors(t *testing.T) {
	home := t.TempDir()
	writeJSON(t, filepath.Join(home, "copilot", "1.json"), ordinaryDoc(3))
	writeJSON(t, filepath.Join(home, "copilot", "2.json"), ordinaryDoc(2))
	writeJSON(t, filepath.Join(home, "copilot", "3.json"), ordinaryDoc(0))
	writeJSON(t, filepath.Join(home, "copilot", "s8.json"), []any{2, "1", 2})
	writeJSON(t, filepath.Join(home, "copilot", "s9.json"), map[string]any{
		"name": "活动 EX", "copilot_ids": []any{3, 1},
	})

	// Single filename pointing to a set converts to batch & strips filename + loop_times
	in := map[string]any{"filename": "prts://s9", "loop_times": 5, "formation": true}
	got, err := Resolve(home, nil, "", "Copilot", in)
	if err != nil {
		t.Fatalf("set expand failed: %v", err)
	}
	if in["filename"] != "prts://s9" || in["loop_times"] != 5 {
		t.Fatalf("input params mutated: %#v", in)
	}
	if _, ok := got["filename"]; ok {
		t.Fatalf("expected filename removed on set expansion: %#v", got)
	}
	if _, ok := got["loop_times"]; ok {
		t.Fatalf("expected loop_times removed on set expansion: %#v", got)
	}
	items := got["copilot_list"].([]any)
	if len(items) != 3 {
		t.Fatalf("expected 3 items (3 normal + 1 normal/raid), got %d: %#v", len(items), items)
	}
	if items[0].(map[string]any)["is_raid"] != false ||
		items[1].(map[string]any)["is_raid"] != false ||
		items[2].(map[string]any)["is_raid"] != true ||
		items[2].(map[string]any)["id"] != 2 {
		t.Fatalf("unexpected difficulty expansion: %#v", items)
	}

	// Share links, case-insensitive prefixes, bare numbers, old array format
	got, err = Resolve(home, nil, "", "Copilot", map[string]any{
		"copilot_list": []any{
			"https://zoot.plus/set/8",
			"https://prts.plus/operation/3?from=share",
			"https://zoot.plus/#/operation/2",
			"https://www.prts.plus/?copilotId=3",
			"maA://003",
		},
	})
	if err != nil {
		t.Fatalf("share links failed: %v", err)
	}
	if len(got["copilot_list"].([]any)) != 8 {
		t.Fatalf("expected 8 expanded entries, got %d", len(got["copilot_list"].([]any)))
	}

	// Missing cache returns Chinese offline message
	for _, tc := range []struct {
		src, want string
	}{
		{"maa://999", "未在本地缓存"},
		{"maa://s999", "未在本地缓存"},
		{"https://example.org/operation/3", "只支持作业站分享链接"},
		{"prts://0", "正整数"},
	} {
		_, err := Resolve(home, nil, "", "Copilot", map[string]any{"filename": tc.src})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("source %q: expected error containing %q, got %v", tc.src, tc.want, err)
		}
	}
}

func TestLocalAndBuiltinOverlaysAndLegacyCP437(t *testing.T) {
	home := t.TempDir()
	core := filepath.Join(home, "runtime", "v6.23.5")
	res := filepath.Join(home, "resources", "2026-12-28")
	ota := filepath.Join(home, "ota", "2026-12-28")
	layers := []string{core, res, ota}

	// local:// valid + invalid
	hex64 := strings.Repeat("a1", 32)
	localFile := filepath.Join(home, "copilot", "local", hex64+".json")
	writeJSON(t, localFile, ordinaryDoc(1))
	got, err := Resolve(home, layers, "", "Copilot", map[string]any{"filename": "local://" + hex64})
	if err != nil || got["filename"] != localFile {
		t.Fatalf("local:// failed: got=%#v err=%v", got, err)
	}
	for _, bad := range []string{"local://../outside", "local://short", "local://" + strings.Repeat("z", 64)} {
		if _, err := Resolve(home, layers, "", "Copilot", map[string]any{"filename": bad}); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}

	// builtin:// legacy CP437 in core, then overridden by UTF-8 in resource, then ota
	legacy := "Θ¢╖τÑ₧σ╖ÑΣ╕Ü/SSS_Θ¢╖τÑ₧σ╖ÑΣ╕Ü.json"
	utf8Key := "雷神工业/SSS_雷神工业.json"
	if builtinKey(legacy) != utf8Key || builtinKey(utf8Key) != utf8Key {
		t.Fatalf("builtinKey mismatch: %q", builtinKey(legacy))
	}
	coreLegacy := filepath.Join(core, "resource", "copilot", legacy)
	writeJSON(t, coreLegacy, sssDoc())
	got, err = Resolve(home, layers, "", "SSSCopilot", map[string]any{"filename": "builtin://" + utf8Key})
	if err != nil || got["filename"] != coreLegacy {
		t.Fatalf("expected legacy core match %q, got %#v err=%v", coreLegacy, got, err)
	}

	resFresh := filepath.Join(res, "resource", "copilot", utf8Key)
	writeJSON(t, resFresh, sssDoc())
	got, err = Resolve(home, layers, "", "SSSCopilot", map[string]any{"filename": "builtin://" + legacy})
	if err != nil || got["filename"] != resFresh {
		t.Fatalf("expected resource overlay %q, got %#v err=%v", resFresh, got, err)
	}

	otaFresh := filepath.Join(ota, "resource", "copilot", utf8Key)
	writeJSON(t, otaFresh, sssDoc())
	got, err = Resolve(home, layers, "", "SSSCopilot", map[string]any{"filename": "builtin://" + utf8Key})
	if err != nil || got["filename"] != otaFresh {
		t.Fatalf("expected ota overlay %q, got %#v err=%v", otaFresh, got, err)
	}

	// Builtin traversal and symlink escape
	outside := filepath.Join(core, "resource", "outside.json")
	writeJSON(t, outside, ordinaryDoc(1))
	if err := os.Symlink(outside, filepath.Join(core, "resource", "copilot", "alias.json")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"builtin://../outside.json",
		"builtin:///abs.json",
		"builtin://alias.json",
		"builtin://a/../b.json",
		"builtin://note.txt",
		"builtin://missing.json",
	} {
		if _, err := Resolve(home, layers, "", "Copilot", map[string]any{"filename": bad}); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestUncheckedFilteringImmutabilityAndKinds(t *testing.T) {
	home := t.TempDir()
	core := filepath.Join(home, "runtime", "v6.23.5")
	setupOverview(t, core)
	layers := []string{core}

	writeJSON(t, filepath.Join(home, "copilot", "1.json"), ordinaryDoc(3))
	writeJSON(t, filepath.Join(home, "copilot", "10.json"), paradoxDoc("悖论·12F"))
	writeJSON(t, filepath.Join(home, "copilot", "11.json"), paradoxDoc("obt/memory/12fce"))
	writeJSON(t, filepath.Join(home, "copilot", "20.json"), sssDoc())

	origRow0 := map[string]any{"checked": false, "filename": "/does/not/exist.json", "nav_name_override": "BAD:NAV"}
	origRow1 := map[string]any{"checked": true, "filename": "1", "id": 7, "is_raid": true, "nav_name_override": " EX-1 "}
	in := map[string]any{
		"copilot_list": []any{origRow0, origRow1},
		"loop_times":   3,
		"formation":    true,
	}
	got, err := Resolve(home, layers, "", "Copilot", in)
	if err != nil {
		t.Fatalf("unchecked filtering failed: %v", err)
	}
	// Verify input was not mutated
	if origRow1["filename"] != "1" || origRow1["nav_name_override"] != " EX-1 " || in["loop_times"] != 3 {
		t.Fatalf("input mutated: in=%#v row1=%#v", in, origRow1)
	}
	items := got["copilot_list"].([]any)
	want := []any{map[string]any{
		"filename":          filepath.Join(home, "copilot", "1.json"),
		"id":                7,
		"is_raid":           true,
		"nav_name_override": "EX-1",
	}}
	if !reflect.DeepEqual(items, want) {
		t.Fatalf("got %#v, want %#v", items, want)
	}

	// All unchecked rejected
	_, err = Resolve(home, layers, "", "Copilot", map[string]any{
		"copilot_list": []any{map[string]any{"checked": false, "filename": "1"}},
	})
	if err == nil || !strings.Contains(err.Error(), "勾选") {
		t.Fatalf("expected checked error, got %v", err)
	}

	// Paradox classified via overview.json ("悖论·12F" -> mem_12fce_1) & obt/memory/
	got, err = Resolve(home, layers, "", "ParadoxCopilot", map[string]any{
		"list": []any{"maa://10", map[string]any{"filename": "maa://11", "id": 0, "nav_name_override": "EX-1"}},
	})
	if err != nil {
		t.Fatalf("Paradox classification failed: %v", err)
	}
	wantParadox := []any{
		map[string]any{"filename": filepath.Join(home, "copilot", "10.json"), "id": -1},
		map[string]any{"filename": filepath.Join(home, "copilot", "11.json"), "id": 0},
	}
	if !reflect.DeepEqual(got["list"], wantParadox) {
		t.Fatalf("unexpected Paradox output: %#v", got["list"])
	}

	// Kind mismatches
	if _, err := Resolve(home, layers, "", "Copilot", map[string]any{"filename": "10"}); err == nil || !strings.Contains(err.Error(), "悖论") {
		t.Fatalf("expected paradox mismatch error, got %v", err)
	}
	if _, err := Resolve(home, layers, "", "ParadoxCopilot", map[string]any{"filename": "1"}); err == nil || !strings.Contains(err.Error(), "自动战斗") {
		t.Fatalf("expected normal mismatch error, got %v", err)
	}
	if _, err := Resolve(home, layers, "", "Copilot", map[string]any{"copilot_list": []any{"20"}}); err == nil || !strings.Contains(err.Error(), "保全派驻") {
		t.Fatalf("expected SSS-in-batch error, got %v", err)
	}
	if _, err := Resolve(home, layers, "", "SSSCopilot", map[string]any{"filename": "s8"}); err == nil || !strings.Contains(err.Error(), "保全派驻") {
		t.Fatalf("expected SSS set error, got %v", err)
	}
}

func TestRosterPreflightAndSafety(t *testing.T) {
	home := t.TempDir()
	ordinary := filepath.Join(home, "ordinary.json")
	writeJSON(t, ordinary, ordinaryDoc(1))
	pid := "22222222-2222-4222-8222-222222222222"

	// Missing local OperBox.json
	_, err := Resolve(home, nil, pid, "Copilot", map[string]any{
		"filename": ordinary, "formation": true, "assist_operbox": true,
	})
	if err == nil || !strings.Contains(err.Error(), "请先运行干员识别") {
		t.Fatalf("expected missing local roster error, got %v", err)
	}

	// Missing imported OperBoxData.json
	_, err = Resolve(home, nil, pid, "Copilot", map[string]any{
		"filename": ordinary, "formation": true, "assist_operbox": true, "use_imported_roster": true,
	})
	if err == nil || !strings.Contains(err.Error(), "导入 Windows 干员名册") {
		t.Fatalf("expected missing imported roster error, got %v", err)
	}

	// Present imported OperBoxData.json
	importedPath := filepath.Join(home, "results", pid, "OperBoxData.json")
	writeJSON(t, importedPath, map[string]any{"own_opers": []any{}})
	got, err := Resolve(home, nil, pid, "Copilot", map[string]any{
		"filename": ordinary, "formation": true, "assist_operbox": true, "use_imported_roster": true,
	})
	if err != nil || got["operbox_data_path"] != importedPath {
		t.Fatalf("expected imported roster %q, got %#v err=%v", importedPath, got, err)
	}

	// Formation false or assist_operbox false removes stale operbox_data_path
	got, err = Resolve(home, nil, pid, "Copilot", map[string]any{
		"filename": ordinary, "formation": false, "assist_operbox": true, "operbox_data_path": "/foreign/file.json",
	})
	if err != nil {
		t.Fatalf("unexpected error when formation=false: %v", err)
	}
	if _, exists := got["operbox_data_path"]; exists {
		t.Fatalf("stale operbox_data_path should be stripped: %#v", got)
	}

	// Profile traversal & symlink escape rejected
	if _, err := Resolve(home, nil, "../evil", "Copilot", map[string]any{
		"filename": ordinary, "formation": true, "assist_operbox": true,
	}); err == nil {
		t.Fatal("expected profileID traversal to fail")
	}
	evilPid := "33333333-3333-4333-8333-333333333333"
	if err := os.MkdirAll(filepath.Join(home, "results", evilPid), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ordinary, filepath.Join(home, "results", evilPid, "OperBox.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(home, nil, evilPid, "Copilot", map[string]any{
		"filename": ordinary, "formation": true, "assist_operbox": true,
	}); err == nil {
		t.Fatal("expected symlink roster to fail")
	}
}

func TestFileSafetySchemaAndNonCopilotPassThrough(t *testing.T) {
	home := t.TempDir()

	// UTF-8 BOM accepted
	bomFile := filepath.Join(home, "bom.json")
	raw, _ := json.Marshal(ordinaryDoc(1))
	if err := os.WriteFile(bomFile, append([]byte{0xef, 0xbb, 0xbf}, raw...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(home, nil, "", "Copilot", map[string]any{"filename": bomFile}); err != nil {
		t.Fatalf("BOM file should succeed: %v", err)
	}

	// Symlink absolute path, relative path, file:// URI, inline JSON, directory, >8MB rejected
	symFile := filepath.Join(home, "sym.json")
	if err := os.Symlink(bomFile, symFile); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(home, "big.json")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte(" "), maxFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{symFile, "relative.json", "file:///bad.json", `{"stage_name":"1-7","actions":[]}`, home, bigFile} {
		if _, err := Resolve(home, nil, "", "Copilot", map[string]any{"filename": bad}); err == nil {
			t.Fatalf("expected failure for %q", bad)
		}
	}

	// Directory symlink inside home/copilot pointing outside home rejected
	outsideDir := t.TempDir()
	writeJSON(t, filepath.Join(outsideDir, "77.json"), ordinaryDoc(1))
	if err := os.Symlink(outsideDir, filepath.Join(home, "copilot")); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(home, nil, "", "Copilot", map[string]any{"filename": "maa://77"}); err == nil {
		t.Fatal("expected symlinked copilot dir to fail")
	}

	// Schema checks (including null inside actions/tool_men/location)
	for i, badDoc := range []map[string]any{
		{"actions": []any{}},
		{"stage_name": "1-7"},
		{"stage_name": "1-7", "actions": []any{nil}},
		{"stage_name": "1-7", "opers": []any{map[string]any{}}, "actions": []any{}},
		{"stage_name": "1-7", "groups": []any{map[string]any{"name": "g", "opers": []any{}}}, "actions": []any{}},
		{"type": "SSS", "stage_name": "s", "equipment": []any{"X"}, "tool_men": map[string]any{}, "stages": []any{}},
		{"type": "SSS", "stage_name": "s", "tool_men": map[string]any{"Warrior": nil}, "stages": []any{
			map[string]any{"stage_name": "lt_1", "draw_as_possible": true, "actions": []any{}, "strategies": []any{}},
		}},
		{"type": "SSS", "stage_name": "s", "tool_men": map[string]any{}, "stages": []any{
			map[string]any{"stage_name": "lt_1", "draw_as_possible": true, "actions": []any{}, "strategies": []any{
				map[string]any{"tool_men": map[string]any{}, "location": []any{1}},
			}},
		}},
	} {
		p := filepath.Join(home, "bad_schema.json")
		writeJSON(t, p, badDoc)
		kind := "Copilot"
		if badDoc["type"] == "SSS" {
			kind = "SSSCopilot"
		}
		if _, err := Resolve(home, nil, "", kind, map[string]any{"filename": p}); err == nil {
			t.Fatalf("bad schema case %d should fail", i)
		}
	}

	// Non-numeric difficulty or non-string type in community JSON is tolerated
	quirky := filepath.Join(home, "quirky.json")
	writeJSON(t, quirky, map[string]any{"stage_name": "1-7", "type": 1, "difficulty": "normal", "actions": []any{}})
	if _, err := Resolve(home, nil, "", "Copilot", map[string]any{"filename": quirky}); err != nil {
		t.Fatalf("quirky community JSON should succeed: %v", err)
	}

	// Expansion over 200 items rejected
	home2 := t.TempDir()
	writeJSON(t, filepath.Join(home2, "copilot", "1.json"), ordinaryDoc(3))
	ids := make([]any, 101)
	for i := range ids {
		ids[i] = 1
	}
	writeJSON(t, filepath.Join(home2, "copilot", "s2.json"), ids)
	if _, err := Resolve(home2, nil, "", "Copilot", map[string]any{"filename": "maa://s2"}); err == nil || !strings.Contains(err.Error(), "200") {
		t.Fatalf("expected >200 expansion error, got %v", err)
	}

	// Non-copilot pass-through does not mutate input
	fightIn := map[string]any{"stage": "1-7", "times": 2}
	fightOut, err := Resolve("", nil, "", "Fight", fightIn)
	if err != nil || !reflect.DeepEqual(fightOut, fightIn) {
		t.Fatalf("unexpected non-copilot pass-through: %#v err=%v", fightOut, err)
	}
	fightOut["stage"] = "changed"
	if fightIn["stage"] != "1-7" {
		t.Fatal("pass-through mutated input")
	}
}
