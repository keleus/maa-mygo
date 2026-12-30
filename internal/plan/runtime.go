package plan

// Runtime-only planning is kept separate from Verification: it may inspect
// the current profile's result snapshots, but it still never calls MaaCore.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/shift"
	"github.com/keleus/maa-mygo/internal/store"
)

func decodeObject(path string) (map[string]any, error) {
	data, err := store.ReadDocument(path, 16<<20)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value map[string]any
	if err := dec.Decode(&value); err != nil || value == nil {
		return nil, errors.New("结果文件格式无效")
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("结果文件包含多余内容")
	}
	return value, nil
}

func numeric(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil && strconv.FormatInt(i, 10) == string(n)
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		if uint64(n) <= math.MaxInt64 {
			return int64(n), true
		}
	case uint32:
		return int64(n), true
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
	}
	return 0, false
}

func resultDir(home, id string) string { return filepath.Join(home, "results", id) }

// GameDay follows each server's fixed 04:00 reset. The returned time is UTC
// midnight carrying only the calendar date; it must not be treated as an
// instant in the server's timezone.
func GameDay(now time.Time, client string) time.Time {
	offset := 8
	switch client {
	case "YoStarEN":
		offset = -7
	case "YoStarJP", "YoStarKR":
		offset = 9
	}
	date := now.UTC().Add(time.Duration(offset-4) * time.Hour)
	return time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
}

func resultTime(path string) (time.Time, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}, false
	}
	return info.ModTime().UTC(), true
}

func depotTime(dir string) (time.Time, bool) {
	data, err := store.ReadDocument(filepath.Join(dir, "DepotSync.json"), 1<<20)
	if err == nil {
		var text string
		if json.Unmarshal(data, &text) == nil {
			if at, parseErr := time.Parse(time.RFC3339, text); parseErr == nil {
				return at.UTC(), true
			}
		}
	}
	return resultTime(filepath.Join(dir, "Depot.json"))
}

func due(now, last time.Time, client, interval string) bool {
	if interval == "always" || last.IsZero() {
		return true
	}
	today, saved := GameDay(now, client), GameDay(last, client)
	if interval == "weekly" {
		y, w := today.ISOWeek()
		ly, lw := saved.ISOWeek()
		return y != ly || w != lw
	}
	return today.After(saved)
}

// UserDataTasks expands only snapshots that are due. Generated tasks retain
// the source UUID so one queue card still owns both native chains.
func UserDataTasks(home string, p model.Profile, source model.Task, now time.Time) []model.Task {
	dir := resultDir(home, p.ID)
	interval, _ := source.Params["interval"].(string)
	if interval == "" {
		interval = "daily"
	}
	var out []model.Task
	for _, row := range []struct {
		flag, kind string
		last       func() (time.Time, bool)
	}{
		{"operators", "OperBox", func() (time.Time, bool) { return resultTime(filepath.Join(dir, "OperBox.json")) }},
		{"depot", "Depot", func() (time.Time, bool) { return depotTime(dir) }},
	} {
		if source.Params[row.flag] != true {
			continue
		}
		last, ok := row.last()
		client, _ := p.Device["client"].(string)
		if !ok || due(now, last, client, interval) {
			task := model.NewTask(row.kind)
			task.ID = source.ID
			out = append(out, task)
		}
	}
	return out
}

// LoadInventory reads the current nonempty per-profile Depot snapshot.
func LoadInventory(home, profileID string) (map[string]any, error) {
	stock, err := decodeObject(filepath.Join(resultDir(home, profileID), "Depot.json"))
	if err != nil || len(stock) == 0 {
		return nil, errors.New("本配置没有库存快照，请先运行仓库识别或在库存保持中开启重新识别")
	}
	return stock, nil
}

func inventoryCount(stock map[string]any, id string) (int64, error) {
	v, ok := stock[id]
	if !ok {
		return 0, nil
	}
	n, ok := numeric(v)
	if !ok || n < 0 {
		return 0, errors.New("库存识别异常")
	}
	return n, nil
}

func rows(value any) ([]map[string]any, bool) {
	var out []map[string]any
	switch list := value.(type) {
	case []any:
		for _, item := range list {
			row, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			out = append(out, row)
		}
	case []map[string]any:
		out = slices.Clone(list)
	default:
		return nil, false
	}
	return out, true
}

// StockTasks computes deficits from the latest snapshot using the same sort,
// dual-chip and first-only rules as the Rust queue.
func StockTasks(source model.Task, stock map[string]any) ([]model.Task, error) {
	list, ok := rows(source.Params["plans"])
	if !ok {
		return nil, errors.New("请填写库存目标")
	}
	type candidate struct {
		ratio float64
		task  model.Task
	}
	var plans []candidate
	for _, item := range list {
		id, idOK := item["item"].(string)
		stage, stageOK := item["stage"].(string)
		target, targetOK := numeric(item["target"])
		if !idOK || id == "" {
			return nil, errors.New("缺少材料 ID")
		}
		if !stageOK || stage == "" {
			return nil, errors.New("缺少关卡")
		}
		if !targetOK || target < 1 || target > math.MaxInt32 {
			return nil, errors.New("目标库存须为正整数")
		}
		count, err := inventoryCount(stock, id)
		if err != nil {
			return nil, err
		}
		if source.Params["count_dual"] == true && len(id) == 4 && id[0] == '3' && id[1] == '2' && id[2] >= '1' && id[2] <= '8' && id[3] == '2' {
			dual, err := inventoryCount(stock, id[:3]+"3")
			if err != nil {
				return nil, err
			}
			if dual > (math.MaxInt64-count)/2 {
				count = math.MaxInt64
			} else {
				count += dual * 2
			}
		}
		if count >= target {
			continue
		}
		value := func(key string, fallback int) int {
			if n, ok := numeric(item[key]); ok {
				return int(n)
			}
			return integer(source.Params[key], fallback)
		}
		task := source.Clone()
		task.Kind = "Fight"
		task.Params = map[string]any{
			"stage": stage, "drops": map[string]any{id: target - count},
			"stone": value("stone", 0), "medicine": value("medicine", 0),
			"medicine_expire_days": integer(source.Params["medicine_expire_days"], 0),
			"series":               integer(source.Params["series"], 1),
		}
		plans = append(plans, candidate{float64(count) / float64(target), task})
	}
	if source.Params["sort"] == true {
		slices.SortStableFunc(plans, func(a, b candidate) int {
			if a.ratio < b.ratio {
				return -1
			}
			if a.ratio > b.ratio {
				return 1
			}
			return 0
		})
	}
	if source.Params["first_only"] == true && len(plans) > 1 {
		plans = plans[:1]
	}
	out := make([]model.Task, len(plans))
	for i := range plans {
		out[i] = plans[i].task
	}
	return out, nil
}

// InventoryFight turns absolute drop targets into deficits. A nil task means
// the current snapshot already satisfies every target.
func InventoryFight(source model.Task, stock map[string]any) (*model.Task, error) {
	task := source.Clone()
	drops, ok := task.Params["drops"].(map[string]any)
	if !ok || len(drops) == 0 {
		return nil, errors.New("请设置目标库存")
	}
	for id, value := range drops {
		target, ok := numeric(value)
		if !ok || target <= 0 {
			return nil, errors.New("目标库存须为正整数")
		}
		current, err := inventoryCount(stock, id)
		if err != nil {
			return nil, err
		}
		if remaining := target - current; remaining > 0 {
			drops[id] = remaining
		} else {
			delete(drops, id)
		}
	}
	if len(drops) == 0 {
		return nil, nil
	}
	return &task, nil
}

const recruitPrefix = "MaaMacRecruitSlot"

func custom(source model.Task, names ...string) model.Task {
	t := source.Clone()
	t.Kind = "Custom"
	t.Params = map[string]any{"task_names": names}
	return t
}

func RecruitBegin(source model.Task) model.Task { return custom(source, "RecruitBegin") }

func RecruitProbes(source model.Task) []model.Task {
	states := []string{"Running", "Empty", "Done", "Locked", "Unknown"}
	out := make([]model.Task, 4)
	for i := range out {
		names := make([]string, len(states))
		for j, state := range states {
			names[j] = fmt.Sprintf("%s%d%s", recruitPrefix, i, state)
		}
		out[i] = custom(source, names...)
	}
	return out
}

type RecruitSummary struct {
	Running, Done, Unknown, Times int
}

// RecruitTask applies the configured cap. Unknown slots are conservatively
// treated as occupied so a recognition miss cannot spend extra permits.
func RecruitTask(source model.Task, states [4]string) (*model.Task, RecruitSummary, error) {
	var summary RecruitSummary
	for _, state := range states {
		switch state {
		case "Running":
			summary.Running++
		case "Done":
			summary.Done++
		case "Empty", "Locked":
		case "Unknown":
			summary.Unknown++
		default:
			return nil, summary, errors.New("未收到完整的招募位识别结果，已停止招募")
		}
	}
	want := integer(source.Params["times"], 0)
	limit := integer(source.Params["recruit_limit"], 0)
	summary.Times = min(want, max(0, limit-summary.Running-summary.Unknown))
	if summary.Times > 0 {
		task := source.Clone()
		task.Params["times"] = summary.Times
		return &task, summary, nil
	}
	if summary.Done > 0 {
		task := custom(source, "RecruitFinish", "RecruitFlag")
		return &task, summary, nil
	}
	return nil, summary, nil
}

func RecordRecruitState(states *[4]string, eventTask string) {
	if len(eventTask) <= len(recruitPrefix)+1 || eventTask[:len(recruitPrefix)] != recruitPrefix {
		return
	}
	i := int(eventTask[len(recruitPrefix)]) - int('0')
	if i < 0 || i >= len(states) {
		return
	}
	state := eventTask[len(recruitPrefix)+1:]
	switch state {
	case "Running", "Empty", "Done", "Locked", "Unknown":
		states[i] = state
	}
}

type MallState struct {
	Task model.Task
	Day  string
	Done map[string]any
}

func PrepareMall(home string, p model.Profile, source model.Task, now time.Time) MallState {
	client, _ := p.Device["client"].(string)
	day := GameDay(now, client).Format(time.DateOnly)
	done, err := decodeObject(filepath.Join(resultDir(home, p.ID), "Mall-"+client+".json"))
	if err != nil {
		done = map[string]any{}
	}
	task := source.Clone()
	for _, key := range []string{"visit_friends", "credit_fight"} {
		if task.Params[key+"_once"] == true && done[key] == day {
			task.Params[key] = false
		}
	}
	return MallState{Task: task, Day: day, Done: done}
}

func (m MallState) Empty() bool {
	return m.Task.Params["visit_friends"] == false && m.Task.Params["credit_fight"] != true && m.Task.Params["shopping"] == false
}

func (m MallState) Complete() map[string]any {
	for _, key := range []string{"visit_friends", "credit_fight"} {
		enabled, ok := m.Task.Params[key].(bool)
		if enabled || !ok && key == "visit_friends" {
			m.Done[key] = m.Day
		}
	}
	return m.Done
}

type ShiftCycle struct {
	Task   model.Task
	State  map[string]any
	Key    string
	Next   int
	Active bool
}

// NextShift reads the same per-profile cursor for the editor preview and
// execution. Only a successful execution commits the next cursor.
func NextShift(home, profileID, name string, initial, count int) int {
	if initial < 0 || initial >= count || !filepath.IsLocal(profileID) || filepath.Base(profileID) != profileID {
		return -1
	}
	index, _, _ := shiftCursor(home, profileID, name, initial, count)
	return index
}

func shiftCursor(home, profileID, name string, initial, count int) (int, string, map[string]any) {
	key := fmt.Sprintf("%s#%d", name, initial)
	path := filepath.Join(resultDir(home, profileID), "Shifts.json")
	saved, err := decodeObject(path)
	if err != nil {
		saved = map[string]any{}
	}
	selected := initial
	if n, ok := numeric(saved[key]); ok && n >= 0 {
		selected = int(n)
	}
	return selected % count, key, saved
}

// PrepareShiftCycle chooses the persisted next plan but does not commit it.
// Complete must be written only after the Infrast chain succeeds.
func PrepareShiftCycle(home, profileID string, source, resolved model.Task) (ShiftCycle, error) {
	state := ShiftCycle{Task: resolved}
	if source.Kind != "Infrast" || integer(source.Params["mode"], 0) != 10000 ||
		source.Params["cycle_plan"] != true || source.Params["plan_by_time"] == true {
		return state, nil
	}
	file, _ := resolved.Params["filename"].(string)
	data, err := store.ReadDocument(file, shift.RuntimeFileSize)
	if err != nil {
		return state, errors.New("无法读取排班表或缺少方案")
	}
	var table struct {
		Plans []json.RawMessage `json:"plans"`
	}
	if json.Unmarshal(data, &table) != nil || len(table.Plans) == 0 {
		return state, errors.New("无法读取排班表或缺少方案")
	}
	name, _ := source.Params["filename"].(string)
	initial := integer(source.Params["plan_index"], 0)
	selected, key, saved := shiftCursor(home, profileID, name, initial, len(table.Plans))
	state.Key, state.State = key, saved
	state.Task.Params["plan_index"] = selected
	state.Next = (selected + 1) % len(table.Plans)
	state.Active = true
	return state, nil
}

func (s ShiftCycle) Complete() map[string]any {
	if s.Active {
		s.State[s.Key] = s.Next
	}
	return s.State
}
