package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/copilot"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
)

// Verification is an offline expansion. It never consults today's calendar,
// refreshes inventory or starts a task. A generated chain retains the source ID.
type Verification struct {
	Tasks  []model.Task
	probes map[string]any
}

func BuildVerification(ctx context.Context, home string, layers []string, p model.Profile) (Verification, error) {
	var v Verification
	if err := p.Validate(); err != nil {
		return v, err
	}
	for _, t := range p.Tasks {
		if !t.Enabled {
			continue
		}
		if err := ctx.Err(); err != nil {
			return Verification{}, err
		}
		if err := catalog.Validate(t.Kind, t.Params); err != nil {
			return Verification{}, fmt.Errorf("%s · %w", t.Kind, err)
		}
		if err := v.expand(home, layers, p.ID, t.Clone()); err != nil {
			return Verification{}, fmt.Errorf("%s · %w", t.Kind, err)
		}
	}
	if len(v.Tasks) == 0 {
		return Verification{}, errors.New("请至少启用一项任务")
	}
	for i := range v.Tasks {
		t := &v.Tasks[i]
		t.Params = Params(t.Kind, t.Params, p.Device)
	}
	return v, nil
}

func (v *Verification) expand(home string, layers []string, profileID string, t model.Task) error {
	add := func(kind string, params map[string]any) {
		task := t
		task.Kind = kind
		task.Params = params
		v.Tasks = append(v.Tasks, task)
	}
	p := t.Params
	switch t.Kind {
	case "UserDataUpdate":
		if p["operators"] == true {
			add("OperBox", model.NewTask("OperBox").Params)
		}
		if p["depot"] == true {
			add("Depot", model.NewTask("Depot").Params)
		}
		return nil
	case "Stock":
		if p["update_depot"] != false {
			add("Depot", model.NewTask("Depot").Params)
		}
		// The reference validator uses an empty inventory. All completion
		// ratios are zero, so sorting by progress preserves the input order.
		rows, ok := p["plans"].([]any)
		if typed, isTyped := p["plans"].([]map[string]any); isTyped {
			for _, row := range typed {
				rows = append(rows, row)
			}
		} else if !ok {
			return errors.New("请填写库存目标")
		}
		for _, row := range rows {
			data, ok := row.(map[string]any)
			if !ok {
				return errors.New("库存计划格式有误")
			}
			item, ok := data["item"].(string)
			if !ok {
				return errors.New("缺少材料 ID")
			}
			add("Fight", map[string]any{
				"drops": map[string]any{item: data["target"]}, "stage": data["stage"],
				"medicine":             integer(data["medicine"], integer(p["medicine"], 0)),
				"stone":                integer(data["stone"], 0),
				"medicine_expire_days": integer(p["medicine_expire_days"], 0),
				"series":               integer(p["series"], 1),
			})
			if p["first_only"] == true {
				break
			}
		}
		return nil
	case "Copilot", "SSSCopilot", "ParadoxCopilot":
		resolved, err := copilot.Resolve(home, layers, profileID, t.Kind, p)
		if err != nil {
			return err
		}
		p = resolved
	case "Infrast":
		if integer(p["mode"], 0) == 10000 {
			if err := resolveShift(layers, p); err != nil {
				return err
			}
		}
		if p["smart_rest"] == true && hasDorm(p["facility"]) {
			v.dormProbes()
		}
	case "Recruit":
		if integer(p["times"], 0) > 0 && integer(p["recruit_limit"], 0) > 0 {
			add("Custom", map[string]any{"task_names": []string{"RecruitBegin"}})
			for i := 0; i < 4; i++ {
				add("Custom", map[string]any{"task_names": v.recruitProbes(i)})
			}
		}
	}
	add(t.Kind, p)
	return nil
}

func resolveShift(layers []string, p map[string]any) error {
	path, _ := p["filename"].(string)
	if name, builtin := strings.CutPrefix(path, "builtin://"); builtin {
		if filepath.Base(name) != name || !strings.HasSuffix(name, ".json") {
			return errors.New("排班表名称无效")
		}
		path = ""
		for _, root := range slices.Backward(layers) {
			candidate := filepath.Join(root, "resource", "custom_infrast", name)
			if f, err := os.Lstat(candidate); err == nil && f.Mode().IsRegular() {
				path = candidate
				break
			}
		}
		if path == "" {
			return errors.New("当前资源版本未提供此排班表，请重新选择")
		}
	}
	data, err := store.ReadDocument(path, 16<<20)
	var file struct {
		Plans []json.RawMessage `json:"plans"`
	}
	if err != nil || json.Unmarshal(data, &file) != nil || len(file.Plans) == 0 {
		return errors.New("无法读取排班表或缺少方案")
	}
	if index := integer(p["plan_index"], 0); index < 0 || index >= len(file.Plans) {
		return errors.New("排班方案不存在，请重新选择")
	}
	p["filename"] = path
	return nil
}

// The only MaaCore call available during verification is Append.
type Appender interface {
	Append(string, map[string]any) (int32, error)
}

func (v Verification) Append(ctx context.Context, c Appender, log func(string)) error {
	for _, t := range v.Tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := c.Append(t.Kind, t.Params); err != nil {
			return fmt.Errorf("%s · %w", t.Kind, err)
		}
		if log != nil {
			log("已验证 · " + t.Kind)
		}
	}
	return ctx.Err()
}
