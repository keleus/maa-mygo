// Package control implements MaaMac's line-oriented --control protocol.
package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
)

type command struct {
	op, path, kind string
	x, y, id       int32
	params         map[string]any
}

var errCommand = errors.New("控制指令格式有误")

// Use exact field names and reject duplicate command keys. A pointer-free
// struct decoder would conflate missing, null and zero coordinates.
func parseCommand(line string) (command, error) {
	var cmd command
	if !utf8.ValidString(line) || !json.Valid([]byte(line)) {
		return cmd, errCommand
	}
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return cmd, errCommand
	}
	seen := make(map[string]bool, 3)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return cmd, errCommand
		}
		seen[key] = true
		var value any
		if err := dec.Decode(&value); err != nil || value == nil {
			return cmd, errCommand
		}
		switch key {
		case "op":
			cmd.op, ok = value.(string)
		case "path":
			cmd.path, ok = value.(string)
		case "kind":
			cmd.kind, ok = value.(string)
		case "params":
			cmd.params, ok = value.(map[string]any)
		case "x", "y", "id":
			number, _ := value.(json.Number)
			n, err := strconv.ParseInt(number.String(), 10, 32)
			if err != nil {
				return cmd, errCommand
			}
			switch key {
			case "x":
				cmd.x = int32(n)
			case "y":
				cmd.y = int32(n)
			case "id":
				cmd.id = int32(n)
			}
		default:
			return cmd, errCommand
		}
		if !ok {
			return cmd, errCommand
		}
	}
	valid := false
	switch cmd.op {
	case "screenshot":
		valid = len(seen) == 2 && seen["path"]
	case "click":
		valid = len(seen) == 3 && seen["x"] && seen["y"]
	case "append":
		valid = seen["kind"] && (len(seen) == 2 || len(seen) == 3 && seen["params"])
	case "set_params":
		valid = len(seen) == 3 && seen["id"] && seen["params"]
	case "start", "wait", "stop", "quit":
		valid = len(seen) == 1
	}
	if !valid {
		return cmd, errCommand
	}
	return cmd, nil
}

func patched(original model.Task, patch map[string]any, running bool) (model.Task, error) {
	kind := original.Kind
	spec, ok := catalog.Lookup(kind)
	if !ok {
		return model.Task{}, errors.New("未知任务")
	}
	if kind == "Stock" || kind == "UserDataUpdate" {
		return model.Task{}, errors.New("组合任务请通过普通队列运行")
	}
	task := original.Clone()
	for key, value := range patch {
		if !slices.ContainsFunc(spec.Fields, func(field catalog.Field) bool { return field.Key == key }) {
			return model.Task{}, fmt.Errorf("%s 没有参数 %s", kind, key)
		}
		switch key {
		case "backup_stages", "inventory_target", "extend_medicine", "visit_friends_once", "credit_fight_once",
			"plan_by_time", "cycle_plan", "assist_operbox", "use_imported_roster", "recruit_limit":
			return model.Task{}, fmt.Errorf("%s 需要使用普通队列", key)
		}
		if running && (kind != "Fight" || !slices.Contains([]string{
			"times", "series", "medicine", "medicine_expire_days", "stone", "drops",
		}, key)) {
			return model.Task{}, fmt.Errorf("运行中不支持修改 %s.%s", kind, key)
		}
		task.Params[key] = value
	}
	if err := catalog.Validate(kind, task.Params); err != nil {
		return model.Task{}, err
	}
	return task, nil
}
