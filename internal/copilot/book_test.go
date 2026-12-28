package copilot

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/model"
)

func setupBattleData(t *testing.T, layer string) {
	t.Helper()
	writeJSON(t, filepath.Join(layer, "resource", "battle_data.json"), map[string]any{
		"chars": map[string]any{
			"char_009_12fce": map[string]any{"name": "12F", "rarity": 2},
			"char_123_fang":  map[string]any{"name": "芬", "rarity": 3},
		},
	})
}

func TestBookTaskCompilationAndResolveIntegration(t *testing.T) {
	home := t.TempDir()
	coreLayer := filepath.Join(home, "runtime", "v6.23.5")
	setupOverview(t, coreLayer)
	layers := []string{coreLayer}

	writeJSON(t, filepath.Join(home, "copilot", "1.json"), ordinaryDoc(3))
	writeJSON(t, filepath.Join(home, "copilot", "10.json"), paradoxDoc("mem_12fce_1"))
	writeJSON(t, filepath.Join(home, "copilot", "20.json"), sssDoc())

	// 1. Normal single: forces use_sanity_potion=false, keeps loop_times, default formation=false.
	singleBook := model.Book{
		Multi: false,
		Single: &model.Entry{
			Filename: "maa://1", Stage: "1-7", Title: "主线", Kind: "Normal", Checked: false,
		},
		Options: map[string]any{
			"loop_times":        3,
			"use_sanity_potion": true,
			"user_additional":   []any{map[string]any{"name": "芬", "skill": 1}},
		},
		SkipAdditional: true,
	}
	task, err := Task(singleBook)
	if err != nil {
		t.Fatalf("Normal single Task failed: %v", err)
	}
	if task.Kind != "Copilot" {
		t.Fatalf("got kind %q, want Copilot", task.Kind)
	}
	if task.Params["filename"] != "maa://1" || task.Params["loop_times"] != 3 ||
		task.Params["formation"] != false || task.Params["use_sanity_potion"] != false {
		t.Fatalf("unexpected single params: %#v", task.Params)
	}
	if _, ok := task.Params["user_additional"]; ok {
		t.Fatalf("SkipAdditional should strip user_additional: %#v", task.Params)
	}
	// Verify caller's book.Options was not mutated.
	if singleBook.Options["use_sanity_potion"] != true || singleBook.Options["user_additional"] == nil {
		t.Fatalf("book.Options mutated: %#v", singleBook.Options)
	}
	resolved, err := Resolve(home, layers, "", task.Kind, task.Params)
	if err != nil || resolved["filename"] != filepath.Join(home, "copilot", "1.json") {
		t.Fatalf("single Resolve failed: got=%#v err=%v", resolved, err)
	}

	// 2. Normal multi: strips loop_times, keeps use_sanity_potion, default formation=true, preserves row index id.
	multiBook := model.Book{
		Multi: true,
		Items: []model.Entry{
			{Filename: "/missing.json", Stage: "1-7", Title: "跳过", Kind: "Normal", Checked: false},
			{Filename: "maa://1", Stage: "1-7", Title: "突袭", Kind: "Normal", Checked: true, IsRaid: true, NavNameOverride: "EX-1"},
		},
		Options: map[string]any{
			"loop_times":        5,
			"use_sanity_potion": true,
			"formation_index":   2,
		},
	}
	task, err = Task(multiBook)
	if err != nil {
		t.Fatalf("Normal multi Task failed: %v", err)
	}
	if _, hasLoop := task.Params["loop_times"]; hasLoop {
		t.Fatalf("multi task must not have loop_times: %#v", task.Params)
	}
	if task.Params["formation"] != true || task.Params["use_sanity_potion"] != true {
		t.Fatalf("unexpected multi options: %#v", task.Params)
	}
	wantList := []any{map[string]any{
		"filename": "maa://1", "id": 1, "is_raid": true, "nav_name_override": "EX-1",
	}}
	if !reflect.DeepEqual(task.Params["copilot_list"], wantList) {
		t.Fatalf("copilot_list = %#v, want %#v", task.Params["copilot_list"], wantList)
	}
	resolved, err = Resolve(home, layers, "", task.Kind, task.Params)
	if err != nil {
		t.Fatalf("multi Resolve failed: %v", err)
	}
	gotItem := resolved["copilot_list"].([]any)[0].(map[string]any)
	if gotItem["id"] != 1 || gotItem["is_raid"] != true || gotItem["nav_name_override"] != "EX-1" ||
		gotItem["filename"] != filepath.Join(home, "copilot", "1.json") {
		t.Fatalf("unexpected resolved multi item: %#v", gotItem)
	}

	// 3. Paradox multi: uses "list", no is_raid / nav / formation / loop_times, preserves original index.
	paradoxBook := model.Book{
		Multi: true,
		Items: []model.Entry{
			{Filename: "maa://1", Stage: "1-7", Title: "未勾选普通", Kind: "Normal", Checked: false},
			{Filename: "maa://10", Stage: "12F", Title: "悖论", Kind: "Paradox", Checked: true, IsRaid: true, NavNameOverride: "EX-1"},
		},
		Options: map[string]any{"formation": true, "loop_times": 4},
	}
	task, err = Task(paradoxBook)
	if err != nil {
		t.Fatalf("Paradox multi Task failed: %v", err)
	}
	if task.Kind != "ParadoxCopilot" {
		t.Fatalf("got kind %q, want ParadoxCopilot", task.Kind)
	}
	wantParadox := map[string]any{"list": []any{map[string]any{"filename": "maa://10", "id": 1}}}
	if !reflect.DeepEqual(task.Params, wantParadox) {
		t.Fatalf("paradox params = %#v, want %#v", task.Params, wantParadox)
	}
	if _, err := Resolve(home, layers, "", task.Kind, task.Params); err != nil {
		t.Fatalf("Paradox Resolve failed: %v", err)
	}

	// 4. SSS selected in multi list (exactly one checked): compiles to single SSSCopilot with loop_times only.
	sssBook := model.Book{
		Multi: true,
		Items: []model.Entry{
			{Filename: "maa://20", Stage: "在建地块", Title: "保全1", Kind: "Sss", Checked: false},
			{Filename: "maa://20", Stage: "在建地块", Title: "保全2", Kind: "Sss", Checked: true},
		},
		Options: map[string]any{"formation": true, "use_sanity_potion": true, "loop_times": 2},
	}
	task, err = Task(sssBook)
	if err != nil {
		t.Fatalf("SSS Task failed: %v", err)
	}
	if task.Kind != "SSSCopilot" {
		t.Fatalf("got kind %q, want SSSCopilot", task.Kind)
	}
	wantSSS := map[string]any{"filename": "maa://20", "loop_times": 2}
	if !reflect.DeepEqual(task.Params, wantSSS) {
		t.Fatalf("SSS params = %#v, want %#v", task.Params, wantSSS)
	}
	if _, err := Resolve(home, layers, "", task.Kind, task.Params); err != nil {
		t.Fatalf("SSS Resolve failed: %v", err)
	}

	// 5. Windows-imported private local:// copy with WindowsID does not require download.
	hex64 := strings.Repeat("ab", 32)
	writeJSON(t, filepath.Join(home, "copilot", "local", hex64+".json"), ordinaryDoc(1))
	winID := uint32(9573)
	winLocalBook := model.Book{
		Single: &model.Entry{
			Filename: "local://" + hex64, Stage: "1-7", Title: "本地副本", Kind: "Normal", WindowsID: &winID,
		},
	}
	task, err = Task(winLocalBook)
	if err != nil {
		t.Fatalf("Windows local:// Task failed: %v", err)
	}
	if _, err := Resolve(home, layers, "", task.Kind, task.Params); err != nil {
		t.Fatalf("Windows local:// Resolve failed: %v", err)
	}
}

func TestBookTaskValidationErrors(t *testing.T) {
	winID := uint32(9573)
	cases := []struct {
		name string
		book model.Book
		want string
	}{
		{
			name: "empty single",
			book: model.Book{},
			want: "请先导入作业",
		},
		{
			name: "empty multi",
			book: model.Book{Multi: true},
			want: "请先导入作业",
		},
		{
			name: "none checked",
			book: model.Book{
				Multi: true,
				Items: []model.Entry{{Filename: "maa://1", Stage: "1-7", Title: "t", Kind: "Normal", Checked: false}},
			},
			want: "请至少勾选一份作业",
		},
		{
			name: "mixed normal and paradox",
			book: model.Book{
				Multi: true,
				Items: []model.Entry{
					{Filename: "maa://1", Stage: "1-7", Title: "t", Kind: "Normal", Checked: true},
					{Filename: "maa://10", Stage: "12F", Title: "p", Kind: "Paradox", Checked: true},
				},
			},
			want: "不能混跑",
		},
		{
			name: "multiple sss checked",
			book: model.Book{
				Multi: true,
				Items: []model.Entry{
					{Filename: "maa://20", Stage: "s1", Title: "s1", Kind: "Sss", Checked: true},
					{Filename: "maa://21", Stage: "s2", Title: "s2", Kind: "Sss", Checked: true},
				},
			},
			want: "保全派驻一次只能运行一份",
		},
		{
			name: "windows entry needs download",
			book: model.Book{
				Multi: true,
				Items: []model.Entry{
					{Filename: "maa://9573", Stage: "1-7", Title: "等待", Kind: "Normal", Checked: true, WindowsID: &winID},
				},
			},
			want: "补齐作业",
		},
		{
			name: "unknown option key",
			book: model.Book{
				Single:  &model.Entry{Filename: "maa://1", Stage: "1-7", Title: "t", Kind: "Normal"},
				Options: map[string]any{"filename": "maa://2"},
			},
			want: "未知选项",
		},
		{
			name: "specified support unit missing name",
			book: model.Book{
				Single:  &model.Entry{Filename: "maa://1", Stage: "1-7", Title: "t", Kind: "Normal"},
				Options: map[string]any{"formation": true, "support_unit_usage": 2},
			},
			want: "助战干员",
		},
		{
			name: "invalid extra operator",
			book: model.Book{
				Single:  &model.Entry{Filename: "maa://1", Stage: "1-7", Title: "t", Kind: "Normal"},
				Options: map[string]any{"user_additional": []any{map[string]any{"name": "芬", "skill": 5}}},
			},
			want: "额外干员",
		},
		{
			name: "set stored directly in book",
			book: model.Book{
				Single: &model.Entry{Filename: "maa://s14", Stage: "1-7", Title: "t", Kind: "Normal"},
			},
			want: "无效作业",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Task(tc.book); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestInspectLocalBuiltinInlineAndOfflineRemoteDedup(t *testing.T) {
	home := t.TempDir()
	coreLayer := filepath.Join(home, "runtime", "v6.23.5")
	setupOverview(t, coreLayer)
	setupBattleData(t, coreLayer)
	layers := []string{coreLayer}

	// 1. Local file copied atomically to local://<sha256>, survives original deletion, Checked=false.
	localPath := filepath.Join(home, "我的 作业,1.json")
	writeJSON(t, localPath, ordinaryDoc(3))
	entries, err := Inspect(context.Background(), home, layers, localPath)
	if err != nil {
		t.Fatalf("Inspect local file failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry for single local file, got %d", len(entries))
	}
	e := entries[0]
	if !strings.HasPrefix(e.Filename, "local://") || e.Stage != "1-7" || e.Title != "主线 · 1-7" ||
		e.Kind != "Normal" || e.Checked || e.IsRaid {
		t.Fatalf("unexpected local entry: %#v", e)
	}
	if err := os.Remove(localPath); err != nil {
		t.Fatal(err)
	}
	// Task + Resolve still works after removing original file.
	book := model.Book{Single: &entries[0]}
	task, err := Task(book)
	if err != nil {
		t.Fatalf("Task from inspected local entry failed: %v", err)
	}
	if _, err := Resolve(home, layers, "", task.Kind, task.Params); err != nil {
		t.Fatalf("Resolve after original file deletion failed: %v", err)
	}

	// 2. Inline pasted JSON produces identical local://<sha256> and Checked=false.
	pasted, err := Inspect(context.Background(), home, layers, "\ufeff"+mustMarshalString(t, ordinaryDoc(3)))
	if err != nil || len(pasted) != 1 || pasted[0].Filename != e.Filename || pasted[0].Checked {
		t.Fatalf("unexpected pasted inspect: entries=%#v err=%v", pasted, err)
	}

	// 3. Builtin with legacy CP437 name normalizes to UTF-8 builtin://<key>, Checked=false.
	legacy := "Θ¢╖τÑ₧σ╖ÑΣ╕Ü/SSS_Θ¢╖τÑ₧σ╖ÑΣ╕Ü.json"
	utf8Key := "雷神工业/SSS_雷神工业.json"
	writeJSON(t, filepath.Join(coreLayer, "resource", "copilot", legacy), sssDoc())
	builtins, err := Inspect(context.Background(), home, layers, "builtin://"+legacy)
	if err != nil || len(builtins) != 1 {
		t.Fatalf("Inspect builtin failed: entries=%#v err=%v", builtins, err)
	}
	if builtins[0].Filename != "builtin://"+utf8Key || builtins[0].Kind != "Sss" || builtins[0].Checked {
		t.Fatalf("unexpected builtin entry: %#v", builtins[0])
	}

	// 4. Online set with duplicates, mixed difficulty, Paradox (operator name via battle_data), and SSS.
	withOnlineEnv(t)
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.RequestURI() {
			case "/set/get?id=88":
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data": map[string]any{
						"id":          88,
						"name":        "混合合集",
						"copilot_ids": []any{1, 2, 1, 10, 20, 20},
					},
				}), nil
			case "/copilot/get/1":
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data":        map[string]any{"id": 1, "content": mustMarshalString(t, ordinaryDoc(3))},
				}), nil
			case "/copilot/get/2":
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data":        map[string]any{"id": 2, "content": mustMarshalString(t, ordinaryDoc(2))},
				}), nil
			case "/copilot/get/10":
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data":        map[string]any{"id": 10, "content": mustMarshalString(t, paradoxDoc("mem_12fce_1"))},
				}), nil
			case "/copilot/get/20":
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data":        map[string]any{"id": 20, "content": mustMarshalString(t, sssDoc())},
				}), nil
			default:
				t.Fatalf("unexpected URI: %s", r.URL.RequestURI())
				return nil, nil
			}
		}),
	}
	setEntries, err := client.Inspect(context.Background(), home, layers, "https://zoot.plus/set/88")
	if err != nil {
		t.Fatalf("Inspect set failed: %v", err)
	}
	// Expected deduplicated order:
	// 1(normal), 1(raid), 2(raid), 10(paradox: stage=12F), 20(sss)
	type summary struct {
		file, stage, kind string
		raid, checked     bool
	}
	got := make([]summary, len(setEntries))
	for i, row := range setEntries {
		got[i] = summary{row.Filename, row.Stage, row.Kind, row.IsRaid, row.Checked}
	}
	want := []summary{
		{"maa://1", "1-7", "Normal", false, false},
		{"maa://1", "1-7", "Normal", true, false},
		{"maa://2", "1-7", "Normal", true, false},
		{"maa://10", "12F", "Paradox", false, false},
		{"maa://20", "在建地块", "Sss", false, false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("set Inspect = %#v, want %#v", got, want)
	}

	// Verify no silent check: putting setEntries directly into multi Book requires explicit check.
	setBook := model.Book{Multi: true, Items: setEntries}
	if _, err := Task(setBook); err == nil || !strings.Contains(err.Error(), "勾选") {
		t.Fatalf("expected unchecked error until user explicitly checks, got %v", err)
	}
	// Explicitly checking only the SSS entry makes Task + Resolve succeed.
	setBook.Items[4].Checked = true
	sssTask, err := Task(setBook)
	if err != nil || sssTask.Kind != "SSSCopilot" {
		t.Fatalf("expected SSSCopilot after explicit check, got task=%#v err=%v", sssTask, err)
	}
	if _, err := Resolve(home, layers, "", sssTask.Kind, sssTask.Params); err != nil {
		t.Fatalf("Resolve SSS after Inspect failed: %v", err)
	}

	// 5. Rejects unsupported domains, relative paths, and symlinked local files.
	symLocal := filepath.Join(home, "sym.json")
	if err := os.Symlink(filepath.Join(home, "copilot", "1.json"), symLocal); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"",
		"relative.json",
		"https://evil.example/operation/1",
		"file:///tmp/a.json",
		symLocal,
	} {
		if _, err := client.Inspect(context.Background(), home, layers, bad); err == nil {
			t.Fatalf("expected Inspect to reject %q", bad)
		}
	}

	// 6. Test mode Inspect reads cached code without network and rejects uncached code.
	t.Setenv("MAA_MAC_TEST", "1")
	cachedEntries, err := client.Inspect(context.Background(), home, layers, "maa://1")
	if err != nil || len(cachedEntries) != 1 || cachedEntries[0].Filename != "maa://1" || cachedEntries[0].Checked {
		t.Fatalf("expected cached Inspect in test mode to succeed, got entries=%#v err=%v", cachedEntries, err)
	}
	if _, err := client.Inspect(context.Background(), home, layers, "maa://777"); err == nil || !strings.Contains(err.Error(), "测试模式") {
		t.Fatalf("expected test-mode offline error for uncached code, got %v", err)
	}
}
