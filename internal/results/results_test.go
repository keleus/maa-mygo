package results

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rosterFixture(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{
		"source":   "yituliu",
		"syncTime": "2026-03-10T23:15:01.122+08:00",
		"token":    "secret-root-token",
		"uid":      "secret-uid-999",
		"own_opers": []any{
			map[string]any{
				"id":             "char_002_amiya",
				"name":           "阿米娅",
				"elite":          2,
				"level":          80,
				"own":            true,
				"potential":      6,
				"rarity":         5,
				"mainSkillLevel": 7,
				"private":        "secret-oper-field",
				"skills": []any{
					map[string]any{"id": "skchr_amiya_1", "level": 3, "ignored": "secret-skill-field"},
				},
				"equips": []any{
					map[string]any{"id": "uniequip_002_amiya", "type": "X", "level": 2, "extra": "secret-equip-field"},
				},
			},
		},
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestImportRosterCleanFieldsAndIndependence(t *testing.T) {
	home := t.TempDir()
	pid := "11111111-1111-4111-8111-111111111111"
	other := "22222222-2222-4222-8222-222222222222"

	localPath := filepath.Join(home, "results", pid, "OperBox.json")
	writeFile(t, localPath, []byte(`{"done":true,"own_opers":[{"id":"char_002_amiya","name":"阿米娅","elite":1,"level":50,"potential":1}]}`))

	// Prepend UTF-8 BOM just like Windows exports.
	raw := append([]byte{0xef, 0xbb, 0xbf}, mustMarshal(t, rosterFixture(t))...)
	note, err := ImportRoster(home, pid, nil, raw)
	if err != nil {
		t.Fatalf("ImportRoster failed: %v", err)
	}
	if !strings.Contains(note, "1 名干员") || !strings.Contains(note, "同步于") {
		t.Fatalf("unexpected note: %q", note)
	}

	importedPath := filepath.Join(home, "results", pid, "OperBoxData.json")
	saved, err := os.ReadFile(importedPath)
	if err != nil {
		t.Fatalf("read saved OperBoxData.json: %v", err)
	}
	if strings.Contains(string(saved), "secret") {
		t.Fatalf("sensitive extra fields leaked into saved roster:\n%s", saved)
	}

	var doc map[string]any
	if err := json.Unmarshal(saved, &doc); err != nil {
		t.Fatalf("unmarshal saved: %v", err)
	}
	if doc["source"] != "yituliu" {
		t.Fatalf("source = %v", doc["source"])
	}
	if doc["syncTime"] != "2026-03-10T23:15:01.122+08:00" {
		t.Fatalf("syncTime = %v", doc["syncTime"])
	}
	ops := doc["own_opers"].([]any)
	op0 := ops[0].(map[string]any)
	if op0["skills"].([]any)[0].(map[string]any)["level"].(float64) != 3 {
		t.Fatalf("skills not preserved: %#v", op0["skills"])
	}
	if op0["equips"].([]any)[0].(map[string]any)["type"] != "X" {
		t.Fatalf("equips not preserved: %#v", op0["equips"])
	}

	// Local OperBox.json must remain untouched.
	localAfter, err := os.ReadFile(localPath)
	if err != nil || !strings.Contains(string(localAfter), `"level":50`) {
		t.Fatalf("local OperBox.json was modified: err=%v body=%s", err, localAfter)
	}
	// Other profile must not be touched.
	if _, err := os.Stat(filepath.Join(home, "results", other, "OperBoxData.json")); !os.IsNotExist(err) {
		t.Fatalf("other profile should not have OperBoxData.json")
	}
}

func TestImportRosterOptionalSyncTimeAndSkilllessOper(t *testing.T) {
	home := t.TempDir()
	pid := "profile-optional"

	doc := rosterFixture(t)
	delete(doc, "syncTime")
	ops := doc["own_opers"].([]any)
	// Include a 2-star operator with no skills alongside Amiya (who has skills).
	ops = append(ops, map[string]any{
		"id":    "char_009_12fce",
		"name":  "12F",
		"elite": 0,
		"level": 30,
		"own":   true,
	})
	doc["own_opers"] = ops

	note, err := ImportRoster(home, pid, nil, mustMarshal(t, doc))
	if err != nil {
		t.Fatalf("ImportRoster failed: %v", err)
	}
	if !strings.Contains(note, "2 名干员") || strings.Contains(note, "同步于") {
		t.Fatalf("unexpected note without syncTime: %q", note)
	}
	saved, err := os.ReadFile(filepath.Join(home, "results", pid, "OperBoxData.json"))
	if err != nil {
		t.Fatalf("read saved: %v", err)
	}
	if strings.Contains(string(saved), "syncTime") {
		t.Fatalf("syncTime should be omitted when absent:\n%s", saved)
	}
}

func TestImportRosterBattleDataLayers(t *testing.T) {
	home := t.TempDir()
	pid := "profile-layers"
	baseLayer := filepath.Join(t.TempDir(), "base")
	otaLayer := filepath.Join(t.TempDir(), "ota")

	// Base layer only knows char_002_amiya.
	writeFile(t, filepath.Join(baseLayer, "resource", "battle_data.json"),
		[]byte(`{"chars":{"char_002_amiya":{"name":"阿米娅"}}}`))

	// Roster containing an unknown char should fail against baseLayer.
	doc := rosterFixture(t)
	doc["own_opers"] = []any{
		map[string]any{
			"id":             "char_999_future",
			"name":           "未来干员",
			"elite":          2,
			"level":          90,
			"own":            true,
			"mainSkillLevel": 7,
			"skills":         []any{map[string]any{"id": "skchr_future_1", "level": 3}},
		},
	}
	if _, err := ImportRoster(home, pid, []string{baseLayer}, mustMarshal(t, doc)); err == nil || !strings.Contains(err.Error(), "未收录") {
		t.Fatalf("expected unknown char rejection, got: %v", err)
	}
	// Failed import must not create OperBoxData.json.
	if _, err := os.Stat(filepath.Join(home, "results", pid, "OperBoxData.json")); !os.IsNotExist(err) {
		t.Fatalf("failed import should not create target file")
	}

	// OTA layer adds char_999_future and overrides base layer.
	writeFile(t, filepath.Join(otaLayer, "resource", "battle_data.json"),
		[]byte(`{"chars":{"char_002_amiya":{},"char_999_future":{}}}`))
	if _, err := ImportRoster(home, pid, []string{baseLayer, otaLayer}, mustMarshal(t, doc)); err != nil {
		t.Fatalf("expected OTA layer override to allow char_999_future, got: %v", err)
	}
}

func TestImportRosterRejectsInvalidEntries(t *testing.T) {
	home := t.TempDir()
	pid := "profile-invalid"

	// Pre-populate a valid file to verify failed imports leave it intact.
	if _, err := ImportRoster(home, pid, nil, mustMarshal(t, rosterFixture(t))); err != nil {
		t.Fatalf("seed import: %v", err)
	}
	target := filepath.Join(home, "results", pid, "OperBoxData.json")
	before, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read seed: %v", err)
	}

	mutate := func(fn func(m map[string]any)) []byte {
		m := rosterFixture(t)
		fn(m)
		return mustMarshal(t, m)
	}
	op0 := func(m map[string]any) map[string]any {
		return m["own_opers"].([]any)[0].(map[string]any)
	}

	cases := []struct {
		name string
		data []byte
	}{
		{"empty", []byte("")},
		{"not-json", []byte("{bad")},
		{"non-object", []byte("[]")},
		{"trailing-garbage", append(mustMarshal(t, rosterFixture(t)), []byte(" {}")...)},
		{"invalid-utf8", []byte{0xff, 0xfe}},
		{"lone-surrogate", []byte(`{"source":"yituliu","own_opers":[{"id":"char_002_amiya","name":"\uD800","elite":2,"level":80,"own":true,"mainSkillLevel":7,"skills":[{"id":"sk_1","level":1}]}]}`)},
		{"dup-root-key", []byte(`{"source":"yituliu","source":"yituliu","own_opers":[{"id":"char_002_amiya","name":"阿米娅","elite":2,"level":80,"own":true,"mainSkillLevel":7,"skills":[{"id":"sk_1","level":1}]}]}`)},
		{"dup-oper-key", []byte(`{"source":"yituliu","own_opers":[{"id":"char_002_amiya","name":"阿米娅","elite":2,"elite":1,"level":80,"own":true,"mainSkillLevel":7,"skills":[{"id":"sk_1","level":1}]}]}`)},
		{"wrong-source", mutate(func(m map[string]any) { m["source"] = "local" })},
		{"bad-syncTime", mutate(func(m map[string]any) { m["syncTime"] = "not-a-time" })},
		{"empty-opers", mutate(func(m map[string]any) { m["own_opers"] = []any{} })},
		{"too-many-opers", func() []byte {
			ops := make([]any, maxOperators+1)
			for i := range ops {
				ops[i] = map[string]any{
					"id": fmt.Sprintf("char_%04d_test", i), "name": "干员",
					"elite": 1, "level": 10, "own": true,
					"mainSkillLevel": 7, "skills": []any{map[string]any{"id": "sk_1", "level": 1}},
				}
			}
			return mustMarshal(t, map[string]any{"source": "yituliu", "own_opers": ops})
		}()},
		{"dup-id", mutate(func(m map[string]any) {
			o := op0(m)
			m["own_opers"] = []any{o, o}
		})},
		{"unowned", mutate(func(m map[string]any) { op0(m)["own"] = false })},
		{"empty-id", mutate(func(m map[string]any) { op0(m)["id"] = "" })},
		{"non-char-prefix", mutate(func(m map[string]any) { op0(m)["id"] = "token_001" })},
		{"control-in-name", mutate(func(m map[string]any) { op0(m)["name"] = "阿米娅\n注入" })},
		{"long-name", mutate(func(m map[string]any) { op0(m)["name"] = strings.Repeat("a", 161) })},
		{"elite-over", mutate(func(m map[string]any) { op0(m)["elite"] = 3 })},
		{"elite-negative", mutate(func(m map[string]any) { op0(m)["elite"] = -1 })},
		{"level-zero", mutate(func(m map[string]any) { op0(m)["level"] = 0 })},
		{"level-over", mutate(func(m map[string]any) { op0(m)["level"] = 91 })},
		{"level-float", mutate(func(m map[string]any) { op0(m)["level"] = 80.5 })},
		{"potential-over", mutate(func(m map[string]any) { op0(m)["potential"] = 7 })},
		{"potential-null", mutate(func(m map[string]any) { op0(m)["potential"] = nil })},
		{"rarity-over", mutate(func(m map[string]any) { op0(m)["rarity"] = 7 })},
		{"main-skill-over", mutate(func(m map[string]any) { op0(m)["mainSkillLevel"] = 8 })},
		{"main-skill-zero-with-skills", mutate(func(m map[string]any) { op0(m)["mainSkillLevel"] = 0 })},
		{"no-skills", mutate(func(m map[string]any) { op0(m)["skills"] = nil })},
		{"empty-skills", mutate(func(m map[string]any) { op0(m)["skills"] = []any{} })},
		{"too-many-skills", mutate(func(m map[string]any) {
			op0(m)["skills"] = []any{
				map[string]any{"id": "s1", "level": 1},
				map[string]any{"id": "s2", "level": 1},
				map[string]any{"id": "s3", "level": 1},
				map[string]any{"id": "s4", "level": 1},
			}
		})},
		{"skill-level-over", mutate(func(m map[string]any) {
			op0(m)["skills"].([]any)[0].(map[string]any)["level"] = 4
		})},
		{"equip-level-neg", mutate(func(m map[string]any) {
			op0(m)["equips"].([]any)[0].(map[string]any)["level"] = -1
		})},
		{"equip-level-over", mutate(func(m map[string]any) {
			op0(m)["equips"].([]any)[0].(map[string]any)["level"] = 4
		})},
		{"equip-branch-long", mutate(func(m map[string]any) {
			op0(m)["equips"].([]any)[0].(map[string]any)["type"] = strings.Repeat("X", 17)
		})},
		{"equip-branch-ctrl", mutate(func(m map[string]any) {
			op0(m)["equips"].([]any)[0].(map[string]any)["type"] = "X\t"
		})},
		{"too-many-equips", mutate(func(m map[string]any) {
			eq := make([]any, 17)
			for i := range eq {
				eq[i] = map[string]any{"id": fmt.Sprintf("eq_%d", i), "type": "X", "level": 1}
			}
			op0(m)["equips"] = eq
		})},
		{"oversized-payload", bytes.Repeat([]byte(" "), maxRosterBytes+1)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ImportRoster(home, pid, nil, tc.data); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	after, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("failed imports modified existing OperBoxData.json")
	}
}

func TestImportRosterRejectsBadPathsAndSymlinks(t *testing.T) {
	validData := mustMarshal(t, rosterFixture(t))

	if _, err := ImportRoster("relative/home", "p1", nil, validData); err == nil {
		t.Fatal("expected error for relative home")
	}
	if _, err := ImportRoster("/", "p1", nil, validData); err == nil {
		t.Fatal("expected error for root home")
	}
	for _, badID := range []string{"", ".", "..", "../escape", "a/b", "a\\b", "id with space"} {
		if _, err := ImportRoster(t.TempDir(), badID, nil, validData); err == nil {
			t.Fatalf("expected error for bad profileID %q", badID)
		}
	}

	// Symlinked home
	realHome := t.TempDir()
	linkHome := filepath.Join(t.TempDir(), "home-link")
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportRoster(linkHome, "p1", nil, validData); err == nil {
		t.Fatal("expected error for symlinked home")
	}

	// Symlinked results dir
	home := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, "results")); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportRoster(home, "p1", nil, validData); err == nil {
		t.Fatal("expected error for symlinked results dir")
	}

	// Symlinked OperBoxData.json
	home2 := t.TempDir()
	dir2 := filepath.Join(home2, "results", "p1")
	if err := os.MkdirAll(dir2, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim.json")
	writeFile(t, victim, []byte("keep-me"))
	if err := os.Symlink(victim, filepath.Join(dir2, "OperBoxData.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportRoster(home2, "p1", nil, validData); err == nil {
		t.Fatal("expected error for symlinked OperBoxData.json")
	}
	if body, _ := os.ReadFile(victim); string(body) != "keep-me" {
		t.Fatal("symlink target was modified")
	}

	// Symlinked battle_data.json in layer
	layer := filepath.Join(t.TempDir(), "layer")
	if err := os.MkdirAll(filepath.Join(layer, "resource"), 0o700); err != nil {
		t.Fatal(err)
	}
	realBD := filepath.Join(t.TempDir(), "battle_data.json")
	writeFile(t, realBD, []byte(`{"chars":{"char_002_amiya":{}}}`))
	if err := os.Symlink(realBD, filepath.Join(layer, "resource", "battle_data.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportRoster(t.TempDir(), "p1", []string{layer}, validData); err == nil {
		t.Fatal("expected error for symlinked battle_data.json")
	}
}

func TestListEmptyAndFullSummaries(t *testing.T) {
	home := t.TempDir()
	pid := "profile-list"

	// Missing results dir returns empty slice without error.
	empty, err := List(home, pid, nil)
	if err != nil {
		t.Fatalf("List on missing dir failed: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected 0 results, got %d", len(empty))
	}

	// Build two synthetic resource layers to test item_index merging (later wins).
	layer1 := filepath.Join(t.TempDir(), "base")
	layer2 := filepath.Join(t.TempDir(), "ota")
	writeFile(t, filepath.Join(layer1, "resource", "item_index.json"), []byte(`{
		"30012": {"name": "旧固源岩", "classifyType": "MATERIAL"},
		"4001":  {"name": "龙门币", "classifyType": "NORMAL"},
		"meta":  "non-object-ignored"
	}`))
	writeFile(t, filepath.Join(layer2, "resource", "item_index.json"), []byte(`{
		"30012": {"name": "固源岩", "classifyType": "MATERIAL"}
	}`))

	dir := filepath.Join(home, "results", pid)
	// 1. Depot + DepotSync (with extra non-numeric sensitive key that must be ignored)
	writeFile(t, filepath.Join(dir, "Depot.json"), []byte(`{"30012":150,"4001":100000,"99999":7,"secret_token":"leaked-depot-secret"}`))
	writeFile(t, filepath.Join(dir, "DepotSync.json"), []byte(`"2026-03-11T08:30:00+08:00"`))

	// 2. Local OperBox.json (with sensitive field)
	writeFile(t, filepath.Join(dir, "OperBox.json"), []byte(`{
		"done": true,
		"token": "leaked-operbox-secret",
		"own_opers": [
			{"id":"char_002_amiya","name":"阿米娅","elite":2,"level":70,"potential":6,"private":"leaked-op-secret"}
		]
	}`))

	// 3. Imported OperBoxData.json via ImportRoster
	if _, err := ImportRoster(home, pid, nil, mustMarshal(t, rosterFixture(t))); err != nil {
		t.Fatalf("ImportRoster: %v", err)
	}

	// 4. RecruitResult.json
	writeFile(t, filepath.Join(dir, "RecruitResult.json"), []byte(`{
		"token": "leaked-recruit-secret",
		"tags": ["高级资深干员", "近战位", "输出"],
		"result": [
			{"level": 6, "tags": ["高级资深干员"], "opers": [{"name": "银灰"}, {"name": "能天使"}]},
			{"level": 4, "tags": ["近战位", "输出"], "opers": [{"name": "霜叶"}]}
		]
	}`))

	// 5. StageDrops.json (mix of itemName present and item_index fallback)
	writeFile(t, filepath.Join(dir, "StageDrops.json"), []byte(`{
		"token": "leaked-drops-secret",
		"stage": {"stageCode": "1-7"},
		"stats": [
			{"itemId": "30012", "quantity": 12},
			{"itemId": "4001", "itemName": "龙门币", "quantity": 3600}
		]
	}`))

	// 6. VideoRecognition.json
	writeFile(t, filepath.Join(dir, "VideoRecognition.json"), []byte(`{
		"token": "leaked-video-secret",
		"stage_name": "1-7",
		"opers": [{"name": "芬"}, {"name": "克洛丝"}],
		"actions": [{"type": "Deploy", "location": [1, 2]}, {"type": "Skill"}]
	}`))

	list, err := List(home, pid, []string{layer1, layer2})
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 6 {
		t.Fatalf("expected 6 results, got %d: %#v", len(list), list)
	}

	byName := make(map[string]Result, len(list))
	for _, r := range list {
		byName[r.Name] = r
		if strings.Contains(r.Summary, "secret") || strings.Contains(r.Summary, "leaked") {
			t.Fatalf("result %q leaked sensitive field:\n%s", r.Name, r.Summary)
		}
	}

	// Check Depot
	depot := byName["材料库存"]
	if depot.Path != filepath.Join(dir, "Depot.json") {
		t.Fatalf("depot path = %q", depot.Path)
	}
	for _, want := range []string{"共 3 项材料", "同步于", "固源岩 × 150", "龙门币 × 100000", "99999 × 7"} {
		if !strings.Contains(depot.Summary, want) {
			t.Fatalf("depot summary missing %q:\n%s", want, depot.Summary)
		}
	}
	if strings.Contains(depot.Summary, "旧固源岩") {
		t.Fatalf("layer2 should override layer1 item name:\n%s", depot.Summary)
	}

	// Check local OperBox
	local := byName["干员名册"]
	if local.Path != filepath.Join(dir, "OperBox.json") {
		t.Fatalf("local path = %q", local.Path)
	}
	for _, want := range []string{"共 1 名干员", "识别于", "阿米娅", "精英 2", "等级 70", "潜能 6"} {
		if !strings.Contains(local.Summary, want) {
			t.Fatalf("local roster summary missing %q:\n%s", want, local.Summary)
		}
	}

	// Check imported OperBoxData
	imported := byName["导入名册"]
	if imported.Path != filepath.Join(dir, "OperBoxData.json") {
		t.Fatalf("imported path = %q", imported.Path)
	}
	for _, want := range []string{"共 1 名干员", "同步于", "阿米娅", "等级 80", "技能 7", "专精 3", "模组 X2"} {
		if !strings.Contains(imported.Summary, want) {
			t.Fatalf("imported roster summary missing %q:\n%s", want, imported.Summary)
		}
	}

	// Check Recruit
	recruit := byName["公招组合"]
	if recruit.Path != filepath.Join(dir, "RecruitResult.json") {
		t.Fatalf("recruit path = %q", recruit.Path)
	}
	for _, want := range []string{"共 2 组公招组合", "高级资深干员", "6★ 高级资深干员：银灰、能天使", "4★ 近战位 + 输出：霜叶"} {
		if !strings.Contains(recruit.Summary, want) {
			t.Fatalf("recruit summary missing %q:\n%s", want, recruit.Summary)
		}
	}

	// Check StageDrops
	drops := byName["作战掉落"]
	if drops.Path != filepath.Join(dir, "StageDrops.json") {
		t.Fatalf("drops path = %q", drops.Path)
	}
	for _, want := range []string{"关卡 1-7", "共 2 项掉落", "固源岩 × 12", "龙门币 × 3600"} {
		if !strings.Contains(drops.Summary, want) {
			t.Fatalf("drops summary missing %q:\n%s", want, drops.Summary)
		}
	}

	// Check VideoRecognition
	video := byName["录像结果"]
	if video.Path != filepath.Join(dir, "VideoRecognition.json") {
		t.Fatalf("video path = %q", video.Path)
	}
	for _, want := range []string{"关卡 1-7", "2 名干员", "2 步操作", "干员：芬、克洛丝"} {
		if !strings.Contains(video.Summary, want) {
			t.Fatalf("video summary missing %q:\n%s", want, video.Summary)
		}
	}
}

func TestListFallbacksAndCorruptFiles(t *testing.T) {
	home := t.TempDir()
	pid := "profile-fallback"
	dir := filepath.Join(home, "results", pid)

	// OperBoxInfo.json fallback when OperBox.json does not exist.
	writeFile(t, filepath.Join(dir, "OperBoxInfo.json"), []byte(`{
		"own_opers": [{"id":"char_102_texas","name":"德克萨斯","elite":2,"level":50,"potential":4}]
	}`))
	// RecruitTagsDetected.json fallback when RecruitResult.json does not exist.
	writeFile(t, filepath.Join(dir, "RecruitTagsDetected.json"), []byte(`{
		"tags": ["近卫干员", "爆发", "生存"]
	}`))
	// Corrupt Depot.json (bounded regular UTF-8 file) produces safe fallback without leaking raw content.
	writeFile(t, filepath.Join(dir, "Depot.json"), []byte(`{not-json-secret-value`))

	list, err := List(home, pid, nil)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 results, got %d: %#v", len(list), list)
	}
	byName := make(map[string]Result, len(list))
	for _, r := range list {
		byName[r.Name] = r
	}
	if byName["材料库存"].Summary != "无法读取结果文件" {
		t.Fatalf("corrupt depot summary = %q", byName["材料库存"].Summary)
	}
	if byName["干员名册"].Path != filepath.Join(dir, "OperBoxInfo.json") || !strings.Contains(byName["干员名册"].Summary, "德克萨斯") {
		t.Fatalf("unexpected OperBoxInfo fallback: %#v", byName["干员名册"])
	}
	if byName["公招标签"].Path != filepath.Join(dir, "RecruitTagsDetected.json") || !strings.Contains(byName["公招标签"].Summary, "近卫干员、爆发、生存") {
		t.Fatalf("unexpected RecruitTagsDetected fallback: %#v", byName["公招标签"])
	}

	// StageDrops fallback using string stage and drops array (without stats).
	writeFile(t, filepath.Join(dir, "StageDrops.json"), []byte(`{
		"stage": "OF-F3",
		"drops": [{"itemId": "30012", "itemName": "固源岩", "quantity": 2}]
	}`))
	list2, err := List(home, pid, nil)
	if err != nil {
		t.Fatalf("List with drops fallback failed: %v", err)
	}
	foundDrops := false
	for _, r := range list2 {
		if r.Name == "作战掉落" {
			foundDrops = true
			if !strings.Contains(r.Summary, "关卡 OF-F3") || !strings.Contains(r.Summary, "固源岩 × 2") {
				t.Fatalf("unexpected drops fallback summary:\n%s", r.Summary)
			}
		}
	}
	if !foundDrops {
		t.Fatal("expected StageDrops fallback result")
	}
}

func TestListRejectsSymlinksOversizeAndBadPaths(t *testing.T) {
	if _, err := List("relative", "p1", nil); err == nil {
		t.Fatal("expected error for relative home")
	}
	if _, err := List(t.TempDir(), "../bad", nil); err == nil {
		t.Fatal("expected error for path traversal profileID")
	}

	// Symlinked result file
	home := t.TempDir()
	dir := filepath.Join(home, "results", "p1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.json")
	writeFile(t, outside, []byte(`{"30012":1}`))
	if err := os.Symlink(outside, filepath.Join(dir, "Depot.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := List(home, "p1", nil); err == nil {
		t.Fatal("expected error for symlinked Depot.json")
	}

	// Symlinked item_index.json in layer
	home2 := t.TempDir()
	writeFile(t, filepath.Join(home2, "results", "p1", "Depot.json"), []byte(`{"30012":1}`))
	layer := filepath.Join(t.TempDir(), "layer")
	if err := os.MkdirAll(filepath.Join(layer, "resource"), 0o700); err != nil {
		t.Fatal(err)
	}
	realIdx := filepath.Join(t.TempDir(), "item_index.json")
	writeFile(t, realIdx, []byte(`{"30012":{"name":"固源岩"}}`))
	if err := os.Symlink(realIdx, filepath.Join(layer, "resource", "item_index.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := List(home2, "p1", []string{layer}); err == nil {
		t.Fatal("expected error for symlinked item_index.json")
	}

	// Oversized result file (> 16 MiB sparse file)
	home3 := t.TempDir()
	bigPath := filepath.Join(home3, "results", "p1", "Depot.json")
	writeFile(t, bigPath, []byte(`{}`))
	if err := os.Truncate(bigPath, maxResultBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := List(home3, "p1", nil); err == nil {
		t.Fatal("expected error for oversized Depot.json")
	}

	// Oversized OperBoxData.json (> 8 MiB sparse file)
	home4 := t.TempDir()
	bigRoster := filepath.Join(home4, "results", "p1", "OperBoxData.json")
	writeFile(t, bigRoster, []byte(`{}`))
	if err := os.Truncate(bigRoster, maxRosterBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := List(home4, "p1", nil); err == nil {
		t.Fatal("expected error for oversized OperBoxData.json")
	}

	// Symlinked DepotSync.json
	home5 := t.TempDir()
	dir5 := filepath.Join(home5, "results", "p1")
	writeFile(t, filepath.Join(dir5, "Depot.json"), []byte(`{"30012":1}`))
	outsideSync := filepath.Join(t.TempDir(), "sync.json")
	writeFile(t, outsideSync, []byte(`"2026-03-11T08:30:00+08:00"`))
	if err := os.Symlink(outsideSync, filepath.Join(dir5, "DepotSync.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := List(home5, "p1", nil); err == nil {
		t.Fatal("expected error for symlinked DepotSync.json")
	}
}

func TestListTruncationForLargeDepotAndRoster(t *testing.T) {
	home := t.TempDir()
	pid := "profile-large"
	dir := filepath.Join(home, "results", pid)

	depot := make(map[string]int, maxDisplayItems+15)
	for i := 0; i < maxDisplayItems+15; i++ {
		depot[fmt.Sprintf("%05d", i)] = i + 1
	}
	writeFile(t, filepath.Join(dir, "Depot.json"), mustMarshal(t, depot))

	ops := make([]any, maxDisplayOpers+10)
	for i := 0; i < maxDisplayOpers+10; i++ {
		ops[i] = map[string]any{
			"id": fmt.Sprintf("char_%03d_op", i), "name": fmt.Sprintf("干员%02d", i),
			"elite": 2, "level": 60, "potential": 1,
		}
	}
	writeFile(t, filepath.Join(dir, "OperBox.json"), mustMarshal(t, map[string]any{"own_opers": ops}))

	list, err := List(home, pid, nil)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 results, got %d", len(list))
	}
	if !strings.Contains(list[0].Summary, fmt.Sprintf("等共 %d 项", maxDisplayItems+15)) {
		t.Fatalf("expected truncated depot summary, got:\n%s", list[0].Summary)
	}
	if !strings.Contains(list[1].Summary, fmt.Sprintf("等共 %d 名干员", maxDisplayOpers+10)) {
		t.Fatalf("expected truncated roster summary, got:\n%s", list[1].Summary)
	}
}
