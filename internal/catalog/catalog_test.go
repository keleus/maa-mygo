package catalog_test

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/assets"
	"github.com/keleus/maa-mygo/internal/catalog"
)

func mustLookup(t *testing.T, kind string) catalog.Spec {
	t.Helper()
	spec, ok := catalog.Lookup(kind)
	if !ok {
		t.Fatalf("expected spec %q to exist", kind)
	}
	return spec
}

func mustField(t *testing.T, kind, key string) catalog.Field {
	t.Helper()
	spec := mustLookup(t, kind)
	for _, f := range spec.Fields {
		if f.Key == key {
			return f
		}
	}
	t.Fatalf("expected field %s.%s to exist", kind, key)
	return catalog.Field{}
}

func decodeJSON(t *testing.T, raw string, useNumber bool) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	if useNumber {
		dec.UseNumber()
	}
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("decode JSON %q failed: %v", raw, err)
	}
	return m
}

func snapshotJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal snapshot failed: %v", err)
	}
	return string(b)
}

func parseAssetDefaults(t *testing.T) map[string]map[string]any {
	t.Helper()
	defaults := make(map[string]map[string]any)
	for _, rawLine := range strings.Split(string(assets.Tasks), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if line == "" || strings.HasPrefix(line, "#") || !strings.HasPrefix(line, "@") {
			continue
		}
		parts := strings.SplitN(line, "|", 4)
		if len(parts) != 4 {
			t.Fatalf("unexpected spec line: %q", line)
		}
		kind := strings.TrimPrefix(parts[0], "@")
		defaults[kind] = decodeJSON(t, parts[3], true)
	}
	return defaults
}

func TestSpecsOrderLookupAndImmutability(t *testing.T) {
	wantOrder := []string{
		"StartUp",
		"Fight",
		"Recruit",
		"Infrast",
		"Mall",
		"Award",
		"Roguelike",
		"CloseDown",
		"SwitchTheme",
		"Copilot",
		"SSSCopilot",
		"ParadoxCopilot",
		"Depot",
		"OperBox",
		"OperProgress",
		"Reclamation",
		"StrongholdProtocol",
		"Custom",
		"VideoRecognition",
		"SingleStep",
		"Stock",
		"UserDataUpdate",
	}

	got := catalog.Specs()
	if len(got) != 22 {
		t.Fatalf("len(Specs()) = %d, want 22", len(got))
	}

	seenKinds := make(map[string]bool, len(got))
	for i, s := range got {
		if s.Kind != wantOrder[i] {
			t.Fatalf("Specs()[%d].Kind = %q, want %q", i, s.Kind, wantOrder[i])
		}
		if seenKinds[s.Kind] {
			t.Fatalf("duplicate kind %q", s.Kind)
		}
		seenKinds[s.Kind] = true
		if s.Title == "" || s.Hint == "" {
			t.Fatalf("spec %q missing title or hint: %+v", s.Kind, s)
		}

		seenFields := make(map[string]bool, len(s.Fields))
		for _, f := range s.Fields {
			if seenFields[f.Key] {
				t.Fatalf("duplicate field %s.%s", s.Kind, f.Key)
			}
			seenFields[f.Key] = true
			if f.Key == "" || f.Title == "" || f.Type == "" {
				t.Fatalf("incomplete field metadata in %s: %+v", s.Kind, f)
			}
		}

		looked, ok := catalog.Lookup(s.Kind)
		if !ok {
			t.Fatalf("Lookup(%q) returned false", s.Kind)
		}
		if !reflect.DeepEqual(looked, s) {
			t.Fatalf("Lookup(%q) != Specs()[%d]", s.Kind, i)
		}
	}

	if _, ok := catalog.Lookup("NoSuchTask"); ok {
		t.Fatalf("Lookup(NoSuchTask) should return false")
	}

	// Mutating returned specs and fields must not affect subsequent calls.
	origTitle := got[1].Title
	origFieldKey := got[1].Fields[0].Key
	got[1].Title = "mutated"
	got[1].Fields[0].Key = "mutated"
	got = append(got, catalog.Spec{Kind: "Extra"})

	fresh := catalog.Specs()
	if len(fresh) != 22 {
		t.Fatalf("Specs() mutated: len = %d", len(fresh))
	}
	if fresh[1].Title != origTitle || fresh[1].Fields[0].Key != origFieldKey {
		t.Fatalf("Specs() returned shared backing data")
	}

	looked := mustLookup(t, "Fight")
	looked.Fields[0].Title = "mutated"
	looked2 := mustLookup(t, "Fight")
	if looked2.Fields[0].Title == "mutated" {
		t.Fatalf("Lookup() returned shared backing slice")
	}
}

func TestDefaultsSchemaAndDisplayParseRoundTrip(t *testing.T) {
	defaults := parseAssetDefaults(t)
	for _, spec := range catalog.Specs() {
		params, ok := defaults[spec.Kind]
		if !ok {
			t.Fatalf("missing defaults for %s", spec.Kind)
		}
		fieldKeys := make(map[string]bool, len(spec.Fields))
		for _, f := range spec.Fields {
			fieldKeys[f.Key] = true
			val, exists := params[f.Key]
			if !exists {
				continue
			}
			displayed := catalog.Display(f, val)
			parsed, err := catalog.Parse(f, displayed)
			if err != nil {
				t.Fatalf("%s.%s round-trip Parse(%q) failed: %v", spec.Kind, f.Key, displayed, err)
			}
			if parsed == nil {
				t.Fatalf("%s.%s round-trip Parse(%q) returned nil", spec.Kind, f.Key, displayed)
			}
			// Compare via JSON canonical form to verify semantic equality across number types.
			if snapshotJSON(t, parsed) != snapshotJSON(t, val) {
				t.Fatalf("%s.%s round-trip mismatch: got %s, want %s (displayed %q)",
					spec.Kind, f.Key, snapshotJSON(t, parsed), snapshotJSON(t, val), displayed)
			}
		}
		for k := range params {
			if !fieldKeys[k] {
				t.Fatalf("default key %s.%s not declared in spec fields", spec.Kind, k)
			}
		}
	}
}

func TestParseAndDisplayAllTypesAndErrors(t *testing.T) {
	// Blank input returns (nil, nil) for every field type.
	blankSamples := []catalog.Field{
		mustField(t, "Fight", "stage"),
		mustField(t, "Fight", "times"),
		mustField(t, "Infrast", "threshold"),
		mustField(t, "Infrast", "filename"),
		mustField(t, "Recruit", "select"),
		mustField(t, "Mall", "buy_first"),
		mustField(t, "Fight", "drops"),
		mustField(t, "Stock", "plans"),
		mustField(t, "StartUp", "start_game_enabled"),
	}
	for _, f := range blankSamples {
		for _, blank := range []string{"", "   ", "\t\r\n"} {
			v, err := catalog.Parse(f, blank)
			if err != nil || v != nil {
				t.Fatalf("Parse(%s, %q) = (%v, %v), want (nil, nil)", f.Key, blank, v, err)
			}
		}
		if got := catalog.Display(f, nil); got != "" {
			t.Fatalf("Display(%s, nil) = %q, want empty", f.Key, got)
		}
	}

	// Chinese commas, ASCII commas, and newlines.
	gotNums, err := catalog.Parse(mustField(t, "Recruit", "select"), "3, 4，5\n 6 ")
	if err != nil {
		t.Fatalf("Parse numbers failed: %v", err)
	}
	if snapshotJSON(t, gotNums) != "[3,4,5,6]" {
		t.Fatalf("Parse numbers = %s, want [3,4,5,6]", snapshotJSON(t, gotNums))
	}
	if d := catalog.Display(mustField(t, "Recruit", "select"), gotNums); d != "3, 4, 5, 6" {
		t.Fatalf("Display numbers = %q, want %q", d, "3, 4, 5, 6")
	}

	gotStrs, err := catalog.Parse(mustField(t, "Mall", "buy_first"), "龙门币，招聘许可\n加急许可, ")
	if err != nil {
		t.Fatalf("Parse strings failed: %v", err)
	}
	if snapshotJSON(t, gotStrs) != `["龙门币","招聘许可","加急许可"]` {
		t.Fatalf("Parse strings = %s", snapshotJSON(t, gotStrs))
	}
	if d := catalog.Display(mustField(t, "Mall", "buy_first"), []string{"龙门币", "招聘许可"}); d != "龙门币, 招聘许可" {
		t.Fatalf("Display []string = %q", d)
	}
	if d := catalog.Display(mustField(t, "Recruit", "select"), []int{4, 5, 6}); d != "4, 5, 6" {
		t.Fatalf("Display []int = %q", d)
	}
	if d := catalog.Display(mustField(t, "Fight", "stage"), "1-7"); d != "1-7" {
		t.Fatalf("Display text = %q", d)
	}
	if d := catalog.Display(mustField(t, "Fight", "stage"), 123); d != "" {
		t.Fatalf("Display non-string text = %q, want empty", d)
	}
	if d := catalog.Display(mustField(t, "Fight", "drops"), map[string]any{"30012": json.Number("10")}); d != `{"30012":10}` {
		t.Fatalf("Display object = %q", d)
	}
	if d := catalog.Display(mustField(t, "Fight", "series"), json.Number("-1")); d != "-1" {
		t.Fatalf("Display int json.Number = %q", d)
	}
	if d := catalog.Display(mustField(t, "Mall", "buy_first"), ([]string)(nil)); d != "" {
		t.Fatalf("Display typed nil slice = %q, want empty", d)
	}

	// Only separators produce empty slices (matches Rust Field::parse).
	emptyStrs, err := catalog.Parse(mustField(t, "Mall", "buy_first"), ", ，\n")
	if err != nil || snapshotJSON(t, emptyStrs) != "[]" {
		t.Fatalf("Parse separators strings = (%v, %v)", emptyStrs, err)
	}
	emptyNums, err := catalog.Parse(mustField(t, "Recruit", "select"), ", ，")
	if err != nil || snapshotJSON(t, emptyNums) != "[]" {
		t.Fatalf("Parse separators numbers = (%v, %v)", emptyNums, err)
	}

	// Special negative -1 allowed for series and difficulty.
	for _, tc := range []struct {
		kind, key, input string
		want             string
	}{
		{"Fight", "series", "-1", "-1"},
		{"Fight", "series", "10", "10"},
		{"Roguelike", "difficulty", "-1", "-1"},
		{"Roguelike", "difficulty", "18", "18"},
		{"Infrast", "threshold", "0", "0"},
		{"Infrast", "threshold", "1", "1"},
		{"Infrast", "threshold", "0.35", "0.35"},
		{"StartUp", "start_game_enabled", "true", "true"},
		{"StartUp", "start_game_enabled", "false", "false"},
		{"Fight", "drops", `{"30012": 10}`, `{"30012":10}`},
		{"Stock", "plans", `[{"item":"30012","target":30,"stage":"1-7"}]`, `[{"item":"30012","stage":"1-7","target":30}]`},
		{"Copilot", "loop_times", "1", "1"},
		{"Copilot", "loop_times", "9999", "9999"},
		{"Roguelike", "blackflow_start_rewards", "4095", "4095"},
		{"Recruit", "extra_tags_mode", "2", "2"},
		{"Copilot", "support_unit_usage", "3", "3"},
		{"StrongholdProtocol", "runs", "1", "1"},
		{"Roguelike", "starts_count", "1", "1"},
	} {
		v, err := catalog.Parse(mustField(t, tc.kind, tc.key), tc.input)
		if err != nil {
			t.Fatalf("Parse(%s.%s, %q) unexpected error: %v", tc.kind, tc.key, tc.input, err)
		}
		if snapshotJSON(t, v) != tc.want {
			t.Fatalf("Parse(%s.%s, %q) = %s, want %s", tc.kind, tc.key, tc.input, snapshotJSON(t, v), tc.want)
		}
	}

	// Invalid parse inputs.
	badCases := []struct {
		kind, key, bad string
	}{
		{"Fight", "medicine", "-1"},
		{"Fight", "stone", "2.5"},
		{"Fight", "stone", "1_0"},
		{"Fight", "stone", "2147483648"},
		{"Fight", "series", "-2"},
		{"Fight", "series", "11"},
		{"Fight", "medicine_expire_days", "8"},
		{"Recruit", "select", "0"},
		{"Recruit", "select", "7"},
		{"Recruit", "select", "8"},
		{"Recruit", "select", "3, abc"},
		{"Recruit", "recruit_limit", "-1"},
		{"Recruit", "recruit_limit", "5"},
		{"Recruit", "recruit_limit", "1.5"},
		{"Recruit", "extra_tags_mode", "3"},
		{"Mall", "formation_index", "5"},
		{"Copilot", "formation_index", "5"},
		{"Copilot", "support_unit_usage", "4"},
		{"Copilot", "loop_times", "0"},
		{"Copilot", "loop_times", "10000"},
		{"StrongholdProtocol", "runs", "0"},
		{"Roguelike", "starts_count", "0"},
		{"Roguelike", "difficulty", "-2"},
		{"Roguelike", "blackflow_start_rewards", "4096"},
		{"Infrast", "threshold", "NaN"},
		{"Infrast", "threshold", "Inf"},
		{"Infrast", "threshold", "-Inf"},
		{"Infrast", "threshold", "-0.01"},
		{"Infrast", "threshold", "1.2"},
		{"Infrast", "threshold", "0.5_0"},
		{"Infrast", "threshold", "abc"},
		{"Fight", "drops", "[]"},
		{"Fight", "drops", "{bad"},
		{"Fight", "drops", `{} {}`},
		{"Stock", "plans", `{}`},
		{"StartUp", "start_game_enabled", "1"},
		{"StartUp", "start_game_enabled", "null"},
		{"StartUp", "start_game_enabled", "true false"},
	}
	for _, tc := range badCases {
		if _, err := catalog.Parse(mustField(t, tc.kind, tc.key), tc.bad); err == nil {
			t.Fatalf("Parse(%s.%s, %q) expected error, got nil", tc.kind, tc.key, tc.bad)
		}
	}

	if _, err := catalog.Parse(catalog.Field{Key: "x", Title: "未知", Type: "mystery"}, "abc"); err == nil {
		t.Fatalf("Parse unsupported type expected error")
	}
}

func TestValidateNativeTypesUnknownFieldsAndNoMutation(t *testing.T) {
	// Native Go numeric types, json.Number, typed slices, typed maps, plus unknown fields.
	params := map[string]any{
		"stage":                "1-7",
		"times":                int32(5),
		"series":               json.Number("0"),
		"medicine":             uint16(2),
		"medicine_expire_days": int8(7),
		"stone":                float64(0),
		"DrGrandet":            false,
		"inventory_target":     true,
		"drops":                map[string]json.Number{"30012": "10", "30021": "3"},
		"backup_stages":        []string{"CE-6", "CA-5"},
		"unknown_flag":         "keep-me",
		"unknown_nested":       map[string]any{"x": []int{1, 2, 3}},
	}
	before := snapshotJSON(t, params)
	if err := catalog.Validate("Fight", params); err != nil {
		t.Fatalf("Validate(Fight) unexpected error: %v", err)
	}
	after := snapshotJSON(t, params)
	if before != after {
		t.Fatalf("Validate mutated params:\nbefore: %s\nafter:  %s", before, after)
	}
	if params["unknown_flag"] != "keep-me" {
		t.Fatalf("unknown field was not preserved")
	}

	// Ensure invalid validation also does not mutate params.
	badParams := map[string]any{
		"stage":         "1-7",
		"times":         json.Number("0"),
		"unknown_field": 42,
	}
	badBefore := snapshotJSON(t, badParams)
	if err := catalog.Validate("Fight", badParams); err == nil {
		t.Fatalf("expected Fight times=0 error")
	}
	if snapshotJSON(t, badParams) != badBefore {
		t.Fatalf("Validate mutated params on error")
	}

	// Validate nil params and unknown task kind.
	if err := catalog.Validate("StartUp", nil); err == nil || !strings.Contains(err.Error(), "JSON 对象") {
		t.Fatalf("Validate(nil) = %v, want JSON 对象 error", err)
	}
	if err := catalog.Validate("UnknownKind", map[string]any{}); err == nil || !strings.Contains(err.Error(), "未知任务") {
		t.Fatalf("Validate(UnknownKind) = %v, want 未知任务 error", err)
	}

	// Explicit null for a known field must fail checkField (matching Rust).
	if err := catalog.Validate("Fight", map[string]any{"times": nil}); err == nil {
		t.Fatalf("explicit nil for known field should fail")
	}

	// Float non-integer and NaN/Inf/overflow rejections.
	for _, bad := range []any{
		float64(1.5),
		float32(1.5),
		math.NaN(),
		math.Inf(1),
		math.Inf(-1),
		json.Number("1.0"),
		json.Number("+1"),
		json.Number("1_0"),
		json.Number(""),
		int64(math.MaxInt32) + 1,
		uint64(math.MaxUint64),
		"1",
	} {
		if err := catalog.Validate("Fight", map[string]any{"medicine": bad}); err == nil {
			t.Fatalf("medicine=%#v expected error", bad)
		}
	}
	for _, badRatio := range []any{
		math.NaN(),
		math.Inf(1),
		math.Inf(-1),
		float32(1.5),
		float64(-0.1),
		json.Number("1.1"),
		json.Number("+0.5"),
		"0.3",
	} {
		p := map[string]any{"facility": []string{"Mfg"}, "threshold": badRatio}
		if err := catalog.Validate("Infrast", p); err == nil {
			t.Fatalf("threshold=%#v expected error", badRatio)
		}
	}
}

func TestValidateFight(t *testing.T) {
	okCases := []map[string]any{
		{},
		{"stage": "1-7", "series": 0, "medicine": 0, "stone": 0, "medicine_expire_days": 0},
		{"stage": "1-7", "times": 3, "backup_stages": []any{"CE-6", "CA-5"}},
		{"stage": "1-7", "backup_stages": []any{}},
		{"stage": "", "backup_stages": []any{"1-7"}},
		{"stage": "CE", "backup_stages": []any{""}},
		{"inventory_target": true, "drops": map[string]any{"30012": 10}},
		{"drops": map[string]any{}}, // allowed when inventory_target is not true
	}
	for i, p := range okCases {
		if err := catalog.Validate("Fight", p); err != nil {
			t.Fatalf("Fight ok[%d] failed: %v", i, err)
		}
	}

	errCases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{"times=0", map[string]any{"times": 0}, "作战次数应大于 0"},
		{"times=0 json.Number", map[string]any{"times": json.Number("0")}, "作战次数应大于 0"},
		{"backup without stage", map[string]any{"backup_stages": []any{"CE-6"}}, "首选关卡"},
		{"backup with blank stage", map[string]any{"stage": "   ", "backup_stages": []any{"CE-6"}}, "首选关卡"},
		{"blank backup item", map[string]any{"stage": "1-7", "backup_stages": []any{"CE-6", "  "}}, "备用关卡不能为空"},
		{"inventory_target empty drops", map[string]any{"inventory_target": true, "drops": map[string]any{}}, "至少一项材料"},
		{"inventory_target missing drops", map[string]any{"inventory_target": true}, "至少一项材料"},
		{"drop zero", map[string]any{"drops": map[string]any{"30012": 0}}, "正整数"},
		{"drop negative", map[string]any{"drops": map[string]any{"30012": -2}}, "正整数"},
		{"drop float", map[string]any{"drops": map[string]any{"30012": 1.5}}, "正整数"},
		{"drop overflow", map[string]any{"drops": map[string]any{"30012": int64(math.MaxInt32) + 1}}, "正整数"},
	}
	for _, tc := range errCases {
		err := catalog.Validate("Fight", tc.params)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("Fight %s: err = %v, want substring %q", tc.name, err, tc.want)
		}
	}
}

func TestValidateInfrast(t *testing.T) {
	if err := catalog.Validate("Infrast", map[string]any{
		"mode": 0, "facility": []any{"Mfg", "Trade"}, "threshold": 0.3,
	}); err != nil {
		t.Fatalf("Infrast smart mode failed: %v", err)
	}
	if err := catalog.Validate("Infrast", map[string]any{
		"mode": json.Number("10000"), "facility": []string{"Mfg"}, "filename": "/tmp/shift.json",
	}); err != nil {
		t.Fatalf("Infrast schedule mode failed: %v", err)
	}
	if err := catalog.Validate("Infrast", map[string]any{"mode": 0, "facility": []any{}}); err == nil || !strings.Contains(err.Error(), "设施") {
		t.Fatalf("empty facility err = %v", err)
	}
	if err := catalog.Validate("Infrast", map[string]any{"mode": 10000, "facility": []any{"Mfg"}}); err == nil || !strings.Contains(err.Error(), "排班表") {
		t.Fatalf("missing filename err = %v", err)
	}
	if err := catalog.Validate("Infrast", map[string]any{"mode": 10000, "facility": []any{"Mfg"}, "filename": "   "}); err == nil || !strings.Contains(err.Error(), "排班表") {
		t.Fatalf("blank filename err = %v", err)
	}
}

func TestValidateRecruit(t *testing.T) {
	valid := map[string]any{
		"times":            0,
		"select":           []int{},
		"confirm":          []int{},
		"recruitment_time": map[string]any{"3": 460, "4": json.Number("540"), "5": 60, "6": float64(540)},
	}
	if err := catalog.Validate("Recruit", valid); err != nil {
		t.Fatalf("Recruit valid failed: %v", err)
	}

	if err := catalog.Validate("Recruit", map[string]any{"select": []any{4}}); err == nil || !strings.Contains(err.Error(), "星级列表") {
		t.Fatalf("missing confirm err = %v", err)
	}
	if err := catalog.Validate("Recruit", map[string]any{"confirm": []any{3}}); err == nil || !strings.Contains(err.Error(), "星级列表") {
		t.Fatalf("missing select err = %v", err)
	}

	for _, rt := range []map[string]any{
		{"2": 460},
		{"7": 460},
		{"3": 0},
		{"4": 59},
		{"4": 462},
		{"4": 541},
		{"4": -60},
		{"4": "460"},
	} {
		p := map[string]any{"select": []int{4}, "confirm": []int{3}, "recruitment_time": rt}
		if err := catalog.Validate("Recruit", p); err == nil || !strings.Contains(err.Error(), "公招时间") {
			t.Fatalf("recruitment_time=%v err = %v", rt, err)
		}
	}
}

func TestValidateCopilotFamily(t *testing.T) {
	// Valid single files, codes, links, builtin/local paths, and lists.
	validSingle := []string{
		"/tmp/op.json",
		"relative.json",
		"builtin://常驻/首选.json",
		"local://" + strings.Repeat("a", 64),
		`{"stage_name":"1-7","actions":[]}`,
		"42",
		"prts://123",
		"maA://00123",
		"S123",
		"s/123",
		"PrTs://s123",
		"maa://s/123",
		"https://prts.plus/operation/123?from=share",
		"https://zoot.plus/#/operation/123",
		"https://www.prts.plus/?copilotId=123",
		"https://zoot.plus/set/123",
		"https://www.zoot.plus/?operationSetId=88",
	}
	for _, src := range validSingle {
		if err := catalog.Validate("Copilot", map[string]any{"filename": src}); err != nil {
			t.Fatalf("Copilot filename=%q unexpected err: %v", src, err)
		}
	}

	// Valid Copilot list with unknown fields, unchecked broken row, formation + support + user_additional.
	complexCopilot := map[string]any{
		"copilot_list": []any{
			map[string]any{"filename": "17", "nav_name_override": "EX-1", "is_raid": true, "extra_row_key": "ok"},
			map[string]any{"filename": "", "checked": false, "nav_name_override": "bad,nav"},
			"prts://99",
		},
		"formation":          true,
		"support_unit_usage": 2,
		"support_unit_name":  "玛恩纳",
		"user_additional": []any{
			map[string]any{"name": "芬", "skill": 0, "module": -1},
			map[string]any{"name": "棘刺", "skill": 3, "module": 5},
		},
		"loop_times":        2,
		"operbox_data_path": "/a/foreign/file",
		"custom_unknown":    map[string]any{"filename": "unrelated"},
	}
	if err := catalog.Validate("Copilot", complexCopilot); err != nil {
		t.Fatalf("complex Copilot failed: %v", err)
	}

	// ParadoxCopilot uses "list".
	if err := catalog.Validate("ParadoxCopilot", map[string]any{
		"list": []any{"/tmp/a.json", map[string]any{"filename": "maa://10", "id": 1}},
	}); err != nil {
		t.Fatalf("ParadoxCopilot list failed: %v", err)
	}

	// SSSCopilot single file ok, set code or list rejected.
	if err := catalog.Validate("SSSCopilot", map[string]any{"filename": "prts://4", "loop_times": 3}); err != nil {
		t.Fatalf("SSSCopilot single failed: %v", err)
	}
	if err := catalog.Validate("SSSCopilot", map[string]any{"filename": "s2"}); err == nil || !strings.Contains(err.Error(), "保全派驻仅支持单个作业") {
		t.Fatalf("SSSCopilot set code err = %v", err)
	}
	if err := catalog.Validate("SSSCopilot", map[string]any{"copilot_list": []any{"4"}}); err == nil || !strings.Contains(err.Error(), "保全派驻仅支持单个作业") {
		t.Fatalf("SSSCopilot list err = %v", err)
	}

	// Invalid codes/URLs.
	for _, bad := range []string{
		"0",
		"s0",
		"maa://0",
		"maa://s",
		"maa://s/-1",
		"maa://not-a-number",
		"maa://3/4",
		"prts://",
		"prts://4294967296",
		"prts://12x",
		"https://example.org/operation/3",
		"https://prts.plus.evil.invalid/operation/13",
		"https://zoot.plus/unknown/123",
		"https:///operation/1",
	} {
		if err := catalog.Validate("Copilot", map[string]any{"filename": bad}); err == nil {
			t.Fatalf("Copilot bad filename=%q expected error", bad)
		}
	}

	// Copilot list and mutual exclusion errors.
	overLimit := make([]any, 201)
	for i := range overLimit {
		overLimit[i] = "1"
	}
	errCases := []struct {
		name   string
		kind   string
		params map[string]any
		want   string
	}{
		{"empty", "Copilot", map[string]any{}, "请选择作业文件或填写列表"},
		{"both filename and list", "Copilot", map[string]any{"filename": "1", "copilot_list": []any{"2"}}, "只能设置一项"},
		{"both filename and empty list", "Copilot", map[string]any{"filename": "1", "copilot_list": []any{}}, "只能设置一项"},
		{"paradox both", "ParadoxCopilot", map[string]any{"filename": "1", "list": []any{"2"}}, "只能设置一项"},
		{"over 200", "Copilot", map[string]any{"copilot_list": overLimit}, "200"},
		{"none checked", "Copilot", map[string]any{"copilot_list": []any{map[string]any{"filename": "1", "checked": false}}}, "至少勾选"},
		{"bad checked type", "Copilot", map[string]any{"copilot_list": []any{map[string]any{"filename": "1", "checked": "yes"}}}, "勾选或突袭"},
		{"bad is_raid type", "Copilot", map[string]any{"copilot_list": []any{map[string]any{"filename": "1", "is_raid": 1}}}, "勾选或突袭"},
		{"empty row item", "Copilot", map[string]any{"copilot_list": []any{map[string]any{}}}, "空作业"},
		{"blank row filename", "Copilot", map[string]any{"copilot_list": []any{map[string]any{"filename": "  "}}}, "作业码"},
		{"non-string nav", "Copilot", map[string]any{"copilot_list": []any{map[string]any{"filename": "1", "nav_name_override": 123}}}, "导航关卡应为文本"},
		{"bad nav punct", "Copilot", map[string]any{"copilot_list": []any{map[string]any{"filename": "1", "nav_name_override": "EX-1？, EX-2"}}}, "导航关卡名"},
		{"bad nav control", "Copilot", map[string]any{"copilot_list": []any{map[string]any{"filename": "1", "nav_name_override": "EX-1\n"}}}, "导航关卡名"},
		{"bad nav too long", "Copilot", map[string]any{"copilot_list": []any{map[string]any{"filename": "1", "nav_name_override": strings.Repeat("A", 97)}}}, "导航关卡名"},
		{"missing support name", "Copilot", map[string]any{"filename": "1", "formation": true, "support_unit_usage": 2}, "助战干员"},
		{"extra missing name", "Copilot", map[string]any{"filename": "1", "formation": true, "user_additional": []any{map[string]any{"name": " ", "skill": 1}}}, "额外干员需要姓名"},
		{"extra bad skill", "Copilot", map[string]any{"filename": "1", "formation": true, "user_additional": []any{map[string]any{"name": "芬", "skill": 4}}}, "技能应为 0 至 3"},
		{"extra bad module high", "Copilot", map[string]any{"filename": "1", "formation": true, "user_additional": []any{map[string]any{"name": "芬", "module": 6}}}, "模组编号应为 -1 至 5"},
		{"extra bad module low", "Copilot", map[string]any{"filename": "1", "formation": true, "user_additional": []any{map[string]any{"name": "芬", "module": -2}}}, "模组编号应为 -1 至 5"},
	}
	for _, tc := range errCases {
		err := catalog.Validate(tc.kind, tc.params)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s (%s): err = %v, want %q", tc.name, tc.kind, err, tc.want)
		}
	}

	// When formation is false, support_unit_name and user_additional constraints are not enforced (matching Rust).
	if err := catalog.Validate("Copilot", map[string]any{
		"filename":           "1",
		"formation":          false,
		"support_unit_usage": 2,
		"user_additional":    []any{map[string]any{"name": "", "skill": 9}},
	}); err != nil {
		t.Fatalf("formation=false should skip formation-only checks: %v", err)
	}
}

func TestValidateOperProgressStockUserDataAndSimpleTasks(t *testing.T) {
	// OperProgress
	if err := catalog.Validate("OperProgress", map[string]any{
		"plans": []any{
			map[string]any{"name": "芬", "skill_level": 2},
			map[string]any{"name": "维什戴尔", "elite": 2, "skill_mastery": []int{0, 0, 3}, "note": "extra"},
		},
	}); err != nil {
		t.Fatalf("OperProgress valid failed: %v", err)
	}
	for _, p := range []map[string]any{
		{},
		{"plans": []any{}},
		{"plans": []any{map[string]any{"name": "", "elite": 2}}},
		{"plans": []any{map[string]any{"name": "芬", "skill_level": 1}}},
		{"plans": []any{map[string]any{"name": "芬", "skill_level": 8}}},
		{"plans": []any{map[string]any{"name": "芬", "elite": 0}}},
		{"plans": []any{map[string]any{"name": "芬", "elite": 3}}},
		{"plans": []any{map[string]any{"name": "芬", "skill_mastery": []int{0, 4, 0}}}},
		{"plans": []any{map[string]any{"name": "芬", "skill_mastery": []int{1, 2}}}},
		{"plans": []any{map[string]any{"name": "芬", "skill_mastery": []int{-1, 0, 0}}}},
	} {
		if err := catalog.Validate("OperProgress", p); err == nil {
			t.Fatalf("OperProgress %v expected error", p)
		}
	}

	// UserDataUpdate
	for _, interval := range []string{"always", "daily", "weekly"} {
		if err := catalog.Validate("UserDataUpdate", map[string]any{"operators": true, "depot": false, "interval": interval}); err != nil {
			t.Fatalf("UserDataUpdate(%s) failed: %v", interval, err)
		}
	}
	if err := catalog.Validate("UserDataUpdate", map[string]any{"operators": false, "depot": false, "interval": "daily"}); err == nil || !strings.Contains(err.Error(), "至少选择一项") {
		t.Fatalf("UserDataUpdate none selected err = %v", err)
	}
	if err := catalog.Validate("UserDataUpdate", map[string]any{"depot": true, "interval": "monthly"}); err == nil || !strings.Contains(err.Error(), "同步频率") {
		t.Fatalf("UserDataUpdate bad interval err = %v", err)
	}

	// Stock
	if err := catalog.Validate("Stock", map[string]any{
		"plans": []any{
			map[string]any{"item": "30012", "stage": "1-7", "target": 30, "medicine": 0, "stone": 2},
		},
		"series": 1,
	}); err != nil {
		t.Fatalf("Stock valid failed: %v", err)
	}
	for _, tc := range []struct {
		p    map[string]any
		want string
	}{
		{map[string]any{"plans": []any{}}, "至少一种材料"},
		{map[string]any{"plans": []any{map[string]any{"stage": "1-7", "target": 10}}}, "材料 ID"},
		{map[string]any{"plans": []any{map[string]any{"item": "30012", "target": 10}}}, "关卡"},
		{map[string]any{"plans": []any{map[string]any{"item": "30012", "stage": "1-7", "target": 0}}}, "正整数"},
		{map[string]any{"plans": []any{map[string]any{"item": "30012", "stage": "1-7", "target": 10, "medicine": -1}}}, "非负整数"},
		{map[string]any{"plans": []any{map[string]any{"item": "30012", "stage": "1-7", "target": 10, "stone": int64(math.MaxInt32) + 1}}}, "非负整数"},
	} {
		err := catalog.Validate("Stock", tc.p)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("Stock %v: err = %v, want %q", tc.p, err, tc.want)
		}
	}

	// VideoRecognition, SwitchTheme, Custom, SingleStep
	if err := catalog.Validate("VideoRecognition", map[string]any{"filename": "/tmp/a.mp4"}); err != nil {
		t.Fatalf("VideoRecognition valid failed: %v", err)
	}
	if err := catalog.Validate("VideoRecognition", map[string]any{}); err == nil || !strings.Contains(err.Error(), "请选择文件") {
		t.Fatalf("VideoRecognition empty err = %v", err)
	}

	if err := catalog.Validate("SwitchTheme", map[string]any{"themes": []string{"夜间"}}); err != nil {
		t.Fatalf("SwitchTheme valid failed: %v", err)
	}
	if err := catalog.Validate("SwitchTheme", map[string]any{"themes": []string{}}); err == nil || !strings.Contains(err.Error(), "主题") {
		t.Fatalf("SwitchTheme empty err = %v", err)
	}

	if err := catalog.Validate("Custom", map[string]any{"task_names": []string{"SS@Store@Begin"}, "params": map[string]any{"a": 1}}); err != nil {
		t.Fatalf("Custom valid failed: %v", err)
	}
	if err := catalog.Validate("Custom", map[string]any{}); err == nil || !strings.Contains(err.Error(), "任务入口") {
		t.Fatalf("Custom empty err = %v", err)
	}

	if err := catalog.Validate("SingleStep", map[string]any{"type": "copilot", "subtype": "stage", "details": map[string]any{"stage_name": "1-7"}}); err != nil {
		t.Fatalf("SingleStep stage failed: %v", err)
	}
	if err := catalog.Validate("SingleStep", map[string]any{"type": "copilot", "subtype": "stage", "details": map[string]any{}}); err == nil || !strings.Contains(err.Error(), "地图关卡") {
		t.Fatalf("SingleStep stage missing err = %v", err)
	}
	if err := catalog.Validate("SingleStep", map[string]any{"type": "copilot", "subtype": "action", "details": map[string]any{"actions": []any{map[string]any{"type": "SpeedUp"}}}}); err != nil {
		t.Fatalf("SingleStep action failed: %v", err)
	}
	if err := catalog.Validate("SingleStep", map[string]any{"type": "copilot", "subtype": "action", "details": map[string]any{"actions": []any{}}}); err == nil || !strings.Contains(err.Error(), "作业动作") {
		t.Fatalf("SingleStep action empty err = %v", err)
	}
	if err := catalog.Validate("SingleStep", map[string]any{"type": "copilot", "subtype": "start", "details": map[string]any{}}); err != nil {
		t.Fatalf("SingleStep start failed: %v", err)
	}

	// Remaining task kinds with valid params + unknown fields.
	for _, kind := range []string{"StartUp", "Mall", "Award", "CloseDown", "Depot", "OperBox", "Reclamation", "StrongholdProtocol"} {
		if err := catalog.Validate(kind, map[string]any{"unknown_keep": true}); err != nil {
			t.Fatalf("%s minimal valid failed: %v", kind, err)
		}
	}
}

func TestValidateRoguelike(t *testing.T) {
	// Valid theme/mode combinations.
	for _, tc := range []map[string]any{
		{"theme": "Phantom", "mode": 0, "starts_count": 1, "difficulty": -1},
		{"theme": "Sami", "mode": 5},
		{"theme": "Sarkaz", "mode": 10001},
		{"theme": "JieGarden", "mode": 20001, "find_playTime_target": 2},
		{"theme": "BlackFlow", "mode": 30001},
		{
			"theme":                           "BlackFlow",
			"mode":                            30003,
			"blackflow_start_animals":         []string{"swaddled_cat", "swaddled_feathered_serpent"},
			"blackflow_start_rewards":         66,
			"blackflow_start_utopia":          true,
			"blackflow_start_reward_priority": []string{"unnumbered_item"},
			"difficulty":                      6,
			"collectible_mode_core_char_list": []any{map[string]any{"name": "维什戴尔"}},
		},
		// Inactive core_char_list when mode==6 or blackflow_flight==true is ignored.
		{
			"theme":          "Phantom",
			"mode":           6,
			"core_char_list": []any{map[string]any{"name": ""}, map[string]any{"name": ""}, map[string]any{"name": ""}, map[string]any{"name": ""}},
		},
		{
			"theme":            "BlackFlow",
			"mode":             0,
			"blackflow_flight": true,
			"core_char_list":   []any{map[string]any{"name": ""}},
		},
		{
			"theme":                           "BlackFlow",
			"mode":                            30003,
			"blackflow_prep_flight":           true,
			"blackflow_start_animals":         []string{},
			"blackflow_start_rewards":         0,
			"collectible_mode_core_char_list": []any{map[string]any{"name": ""}},
		},
	} {
		if err := catalog.Validate("Roguelike", tc); err != nil {
			t.Fatalf("Roguelike valid %v failed: %v", tc, err)
		}
	}

	errCases := []struct {
		name string
		p    map[string]any
		want string
	}{
		{"unsupported mode for Phantom", map[string]any{"theme": "Phantom", "mode": 5}, "不支持当前模式"},
		{"unsupported mode for BlackFlow", map[string]any{"theme": "BlackFlow", "mode": 4}, "不支持当前模式"},
		{"unsupported mode 20001 on Sami", map[string]any{"theme": "Sami", "mode": 20001}, "不支持当前模式"},
		{"more than 3 core chars", map[string]any{
			"theme": "Phantom", "mode": 0,
			"core_char_list": []any{
				map[string]any{"name": "A"},
				map[string]any{"name": "B"},
				map[string]any{"name": "C"},
				map[string]any{"name": "D"},
			},
		}, "最多指定三名干员"},
		{"empty name in core_char_list", map[string]any{
			"theme": "Phantom", "mode": 0,
			"core_char_list": []any{map[string]any{"name": "  "}},
		}, "最多指定三名干员"},
		{"JieGarden missing target", map[string]any{"theme": "JieGarden", "mode": 20001}, "常乐节点"},
		{"JieGarden target 0", map[string]any{"theme": "JieGarden", "mode": 20001, "find_playTime_target": 0}, "常乐节点"},
		{"JieGarden target 4", map[string]any{"theme": "JieGarden", "mode": 20001, "find_playTime_target": 4}, "常乐节点"},
		{"BlackFlow 30003 missing animals", map[string]any{"theme": "BlackFlow", "mode": 30003, "blackflow_start_rewards": 0}, "开局动物"},
		{"BlackFlow 30003 3 animals", map[string]any{
			"theme": "BlackFlow", "mode": 30003,
			"blackflow_start_animals": []string{"swaddled_cat", "swaddled_cat", "swaddled_dog"},
			"blackflow_start_rewards": 0,
		}, "羽蛇最多一只"},
		{"BlackFlow 30003 2 serpents", map[string]any{
			"theme": "BlackFlow", "mode": 30003,
			"blackflow_start_animals": []string{"swaddled_feathered_serpent", "swaddled_feathered_serpent"},
			"blackflow_start_rewards": 0,
		}, "羽蛇最多一只"},
		{"BlackFlow 30003 missing rewards", map[string]any{
			"theme": "BlackFlow", "mode": 30003,
			"blackflow_start_animals": []string{},
		}, "开局奖励"},
		{"BlackFlow utopia missing priority", map[string]any{
			"theme": "BlackFlow", "mode": 30003,
			"blackflow_start_animals": []string{},
			"blackflow_start_rewards": 0,
			"blackflow_start_utopia":  true,
		}, "奖励优先级"},
		{"BlackFlow utopia low difficulty", map[string]any{
			"theme":                           "BlackFlow",
			"mode":                            30003,
			"blackflow_start_animals":         []string{},
			"blackflow_start_rewards":         0,
			"blackflow_start_utopia":          true,
			"blackflow_start_reward_priority": []string{"unnumbered_item"},
			"difficulty":                      5,
		}, "难度 6 及以上"},
	}
	for _, tc := range errCases {
		err := catalog.Validate("Roguelike", tc.p)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("Roguelike %s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestValidateDecodedJSONBothModes(t *testing.T) {
	raw := `{
		"theme": "BlackFlow",
		"mode": 30003,
		"starts_count": 2,
		"difficulty": -1,
		"blackflow_start_animals": ["swaddled_cat", "swaddled_feathered_serpent"],
		"blackflow_start_rewards": 4095,
		"blackflow_start_utopia": true,
		"blackflow_start_reward_priority": ["pegasus"],
		"unknown_future_flag": {"nested": [1, 2, 3]}
	}`
	for _, useNum := range []bool{false, true} {
		dec := json.NewDecoder(bytes.NewBufferString(raw))
		if useNum {
			dec.UseNumber()
		}
		var params map[string]any
		if err := dec.Decode(&params); err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		if err := catalog.Validate("Roguelike", params); err != nil {
			t.Fatalf("Validate(useNumber=%v) failed: %v", useNum, err)
		}
	}
}
