package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/keleus/maa-mygo/internal/model"
)

func toolRuntime(t *testing.T, home, resource string) {
	t.Helper()
	toolFile(t, home, "runtime/v6.23.5/libMaaCore.dylib", "not loaded")
	toolFile(t, home, "runtime/v6.23.5/resource/stages.json", `[{"stageId":"main_01-07","code":"1-7","apCost":6}]`)
	toolFile(t, home, "installation.json", fmt.Sprintf(`{"active":{"core":"v6.23.5","ci_run":42,"resource":%q}}`, resource))
}

func TestStageAndBuiltinIndexesFollowLayers(t *testing.T) {
	s := toolService(t)
	home := s.editor.home
	if len(s.stages("", false)) == 0 || len(s.builtins("")) != 0 {
		t.Fatal("no-core editing should still offer permanent stages")
	}
	toolRuntime(t, home, "101")
	const prefix = "runtime/v6.23.5/resource/copilot/"
	const legacy = "Θ¢╖τÑ₧σ╖ÑΣ╕Ü/SSS_Θ¢╖τÑ₧σ╖ÑΣ╕Ü.json"
	const key = "雷神工业/SSS_雷神工业.json"
	toolFile(t, home, prefix+legacy, toolOperation)
	toolFile(t, home, prefix+"old/legacy.json", strings.Replace(toolOperation, "主线作业", "保留旧版", 1))
	toolFile(t, home, prefix+"broken.json", `{"stage_name":"ignored"}`)
	toolFile(t, home, "resources/101/resource/copilot/"+key, strings.Replace(toolOperation, "主线作业", "最新作业", 1))
	toolFile(t, home, "resources/101/resource/Arknights-Tile-Pos/overview.json", `{"1":{"stageId":"main_01-07","code":"1-7","name":"暴君"}}`)
	toolFile(t, home, "resources/101/gui/StageActivityV2.json", `{"Official":{"sideStoryStage":{"SS":{
		"Activity":{"StageName":"测试活动","UtcStartTime":"2000/01/01 00:00:00","UtcExpireTime":"2099/01/01 00:00:00"},
		"Stages":[{"Value":"XY-8"},{"Value":"XY-7","MinimumRequired":"v99.0.0"}]}}}}`)
	outside := toolFile(t, home, "outside/unrelated.json", toolOperation)
	if err := os.Symlink(outside, filepath.Join(home, prefix, "alias.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(home, prefix, "alias-dir")); err != nil {
		t.Fatal(err)
	}
	stages := s.stages("暴君", true)
	if len(stages) != 1 || stages[0].Code != "1-7" || !stages[0].Open || !strings.Contains(stages[0].Detail, "6 理智") {
		t.Fatalf("bad stage lookup: %+v", stages)
	}
	activities := s.stages("测试活动", false)
	if len(activities) != 1 || activities[0].Code != "XY-8" {
		t.Fatalf("incompatible event stage offered: %+v", activities)
	}
	got := s.builtins("")
	if len(got) != 2 || got[0].Path != "builtin://"+key || got[0].Name != "最新作业" || got[1].Name != "保留旧版" {
		t.Fatalf("incorrect overlay, order or symlink handling: %+v", got)
	}
	got[0].Name = "mutated"
	for _, query := range []string{"1-7", "棘刺", "  MAIN_01-07  "} {
		if rows := s.builtins(query); len(rows) != 2 || rows[0].Name != "最新作业" {
			t.Fatalf("search %q returned %+v", query, rows)
		}
	}
	if err := s.perform(t.Context(), "copilot-add", "builtin://"+key, nil); err != nil {
		t.Fatal(err)
	}
	if row := s.editor.settings().Profiles[0].Copilot.Single; row == nil || row.Title != "最新作业" || row.Stage != "1-7" {
		t.Fatal("index did not resolve to the selected builtin operation")
	}
	if _, err := s.editor.configure(func(cfg *model.Settings) error {
		cfg.Profiles[0].Device["client"] = "YoStarEN"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(s.stages("测试活动", false)) != 0 {
		t.Fatal("event stage leaked across clients")
	}
	toolRuntime(t, home, "")
	if rows := s.builtins("雷神工业"); len(rows) != 1 || rows[0].Name != "主线作业" || rows[0].Path != "builtin://"+key {
		t.Fatalf("library did not rebind after rollback: %+v", rows)
	}
	if len(s.stages("暴君", false)) != 0 {
		t.Fatal("old catalog retained after rollback")
	}
}

func TestIndexConcurrentReaders(t *testing.T) {
	s := toolService(t)
	toolRuntime(t, s.editor.home, "")
	toolFile(t, s.editor.home, "runtime/v6.23.5/resource/copilot/sample.json", toolOperation)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for range 8 {
				stages := s.stages("1-7", true)
				rows := s.builtins("sample")
				if len(rows) != 1 || rows[0].Name != "主线作业" || !slices.ContainsFunc(stages, func(stage Stage) bool { return stage.Code == "1-7" }) {
					t.Error("missing or modified cached entry")
					return
				}
				rows[0].Name = "detached"
				stages[0].Code = "detached"
			}
		})
	}
	group.Wait()
}

func TestToolRosterAndResultsStayWithSelectedProfile(t *testing.T) {
	s := toolService(t)
	home := s.editor.home
	first := s.editor.settings().Profiles[0]
	path := toolFile(t, home, "OperBoxData.json", `{"source":"yituliu","token":"secret-field","own_opers":[
		{"id":"char_002_amiya","name":"阿米娅","elite":2,"level":80,"own":true,"potential":6,"rarity":5,"mainSkillLevel":7,
		"skills":[{"id":"skchr_amiya_1","level":3}]}]}`)
	if err := s.perform(t.Context(), "import-roster", path, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := s.results()
	if err != nil || len(rows) != 1 || rows[0].Name != "导入名册" || !strings.Contains(rows[0].Summary, "阿米娅") ||
		rows[0].Path != filepath.Join(home, "results", first.ID, "OperBoxData.json") {
		t.Fatalf("missing current profile's roster: %+v, %v", rows, err)
	}
	if data, err := os.ReadFile(rows[0].Path); err != nil || strings.Contains(string(data), "secret-field") {
		t.Fatal("imported roster contains unrelated fields")
	}
	if _, err := s.editor.configure(func(cfg *model.Settings) error {
		cfg.Profiles = append(cfg.Profiles, model.BlankProfile("另一个配置"))
		cfg.Selected = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.results(); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected results for a new profile: %+v, %v", rows, err)
	}
}
