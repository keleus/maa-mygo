package plan

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/model"
)

type recorder struct {
	kinds  []string
	reject string
}

func (r *recorder) Append(kind string, params map[string]any) (int32, error) {
	r.kinds = append(r.kinds, kind)
	if kind == r.reject {
		return 0, errors.New("rejected")
	}
	return int32(len(r.kinds)), nil
}

func TestCompositeVerificationPreservesSource(t *testing.T) {
	p := model.BlankProfile("合成配置")
	p.Device["client"] = "YoStarJP"
	update, stock := model.NewTask("UserDataUpdate"), model.NewTask("Stock")
	stock.Params = map[string]any{
		"medicine": 3, "medicine_expire_days": 2, "sort": true,
		"plans": []any{
			map[string]any{"stage": "1-7", "item": "30012", "target": json.Number("21"), "medicine": 2, "stone": 1},
			map[string]any{"stage": "S3-1", "item": "30013", "target": 9},
		},
	}
	p.Tasks = []model.Task{update, model.DraftTask("Stock"), stock}
	before := p.Clone()
	v, err := BuildVerification(t.Context(), t.TempDir(), nil, p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, p) {
		t.Fatal("mutated input")
	}
	r := recorder{}
	if err = v.Append(t.Context(), &r, nil); err != nil || !slices.Equal(r.kinds, []string{"OperBox", "Depot", "Depot", "Fight", "Fight"}) {
		t.Fatal(r.kinds, err)
	}
	for i, task := range v.Tasks {
		id := stock.ID
		if i < 2 {
			id = update.ID
		}
		if task.ID != id {
			t.Fatal("lost reference")
		}
	}
	q := v.Tasks[3].Params
	if q["server"] != "JP" || q["client_type"] != "YoStarJP" || q["medicine"] != 2 || q["stone"] != 1 || q["series"] != 1 || q["medicine_expire_days"] != 2 || q["drops"].(map[string]any)["30012"] != json.Number("21") {
		t.Fatal(q)
	}
	if q := v.Tasks[4].Params; q["medicine"] != 3 || q["stone"] != 0 {
		t.Fatal(q)
	}
	stock.Params["first_only"], stock.Params["update_depot"] = true, false
	p.Tasks = []model.Task{stock}
	v, err = BuildVerification(t.Context(), t.TempDir(), nil, p)
	if err != nil || len(v.Tasks) != 1 || v.Tasks[0].Kind != "Fight" {
		t.Fatal(v, err)
	}
}

func TestPlanRejectsBeforeNativeCallAndStopsAfterFailure(t *testing.T) {
	home := t.TempDir()
	p := model.BlankProfile("日常")
	if _, err := BuildVerification(t.Context(), home, nil, p); err == nil {
		t.Fatal("empty plan accepted")
	}
	p.Tasks = []model.Task{model.NewTask("Fight"), model.NewTask("Award")}
	p.Tasks[0].Params["times"] = 0
	if _, err := BuildVerification(t.Context(), home, nil, p); err == nil {
		t.Fatal("invalid times accepted")
	}
	p.Tasks[0].Params["times"] = 3
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := BuildVerification(ctx, home, nil, p); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	v, err := BuildVerification(t.Context(), home, nil, p)
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{reject: "Fight"}
	if err := v.Append(ctx, r, nil); !errors.Is(err, context.Canceled) || len(r.kinds) != 0 {
		t.Fatal("late native call")
	}
	if err := v.Append(t.Context(), r, nil); err == nil || len(r.kinds) != 1 {
		t.Fatal("did not stop at first error")
	}
	if file, err := v.Overlay(home); err != nil || file != "" {
		t.Fatal("unexpected resource patch")
	}
}

func TestPrivateProbeOverlayAndShiftPriority(t *testing.T) {
	home := t.TempDir()
	layers := []string{filepath.Join(home, "core"), filepath.Join(home, "resources"), filepath.Join(home, "ota")}
	for i, dir := range layers {
		path := filepath.Join(dir, "resource", "custom_infrast")
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		data := `{"plans":[{}]}`
		if i == 2 {
			data = `{"plans":[{},{}]}`
		}
		if err := os.WriteFile(filepath.Join(path, "a.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := model.BlankProfile("排班")
	a, b := model.NewTask("Infrast"), model.NewTask("Recruit")
	a.Params["filename"], a.Params["mode"], a.Params["plan_index"] = "builtin://a.json", 10000, 1
	a.Params["plan_by_time"], a.Params["smart_rest"] = true, true
	b.Params["recruit_limit"] = 2
	p.Tasks = []model.Task{a, b}
	v, err := BuildVerification(t.Context(), home, layers, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Tasks) != 7 || v.Tasks[0].Params["filename"] != filepath.Join(layers[2], "resource", "custom_infrast", "a.json") || v.Tasks[6].Kind != "Recruit" {
		t.Fatal(v)
	}
	if a.Params["filename"] != "builtin://a.json" || b.Params["recruit_limit"] != 2 {
		t.Fatal("draft changed")
	}
	overlay, err := v.Overlay(home)
	if err != nil || filepath.Dir(overlay) != home {
		t.Fatal(overlay, err)
	}
	data, err := os.ReadFile(filepath.Join(overlay, "resource/tasks/tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var probes map[string]map[string]any
	if err = json.Unmarshal(data, &probes); err != nil || len(probes) != 25 {
		t.Fatal(err, len(probes))
	}
	for name, row := range probes {
		if strings.HasPrefix(name, "MaaMacRecruitSlot") && (row["action"] != "DoNothing" || len(row["next"].([]any)) != 0) {
			t.Fatal("active probe", name)
		}
	}
	for _, name := range []string{"builtin://../a.json", "builtin://missing.json", "builtin://a.json"} {
		a.Params["filename"], a.Params["plan_index"] = name, 2
		if _, err = BuildVerification(t.Context(), home, layers, p); err == nil {
			t.Fatal("accepted", name)
		}
	}
}

func TestClientOnlyFlagsAreRemoved(t *testing.T) {
	for client, server := range map[string]string{"Official": "CN", "Bilibili": "CN", "txwy": "CN", "YoStarEN": "US", "YoStarJP": "JP", "YoStarKR": "KR"} {
		params := map[string]any{"backup_stages": []string{"CE-6"}, "inventory_target": true, "unknown": json.Number("9007199254740993")}
		got := Params("Fight", params, map[string]any{"client": client})
		if got["client_type"] != client || got["server"] != server || got["series"] != 0 || got["unknown"] != params["unknown"] || got["backup_stages"] != nil || got["inventory_target"] != nil || params["inventory_target"] != true {
			t.Fatal(got)
		}
	}
	recruit := Params("Recruit", map[string]any{"times": 0, "refresh": true, "confirm": []int{4}, "preserve_enabled": false, "preserve_tags": []string{"控场"}}, nil)
	if recruit["refresh"] != false || len(recruit["confirm"].([]any)) != 0 || len(recruit["preserve_tags"].([]any)) != 0 {
		t.Fatal(recruit)
	}
	for kind, p := range map[string]map[string]any{
		"Copilot": {"formation_index": 1, "support_unit_name": "测试", "operbox_data_path": "no"},
		"Infrast": {"filename": "stale", "plan_index": 5, "cycle_plan": true},
	} {
		if len(Params(kind, p, nil)) != 0 {
			t.Fatal("passed through inactive properties", kind)
		}
	}
	rogue := Params("Roguelike", map[string]any{"theme": "BlackFlow", "mode": 0, "blackflow_flight": true, "squad": "old", "monthly_squad_auto_iterate": true}, nil)
	if rogue["squad"] != "特勤分队" || rogue["blackflow_flight"] != nil || rogue["monthly_squad_auto_iterate"] != nil {
		t.Fatal(rogue)
	}
}
