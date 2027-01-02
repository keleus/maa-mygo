// Package transfer imports MaaMac or Windows MaaWpfGui v6 ("gui.new.json")
// configurations and exports sanitized single profiles purely in memory.
// Never copy launch scripts, push credentials, reporting IDs, update sources,
// or enabled timers.
package transfer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/jsondoc"
	"github.com/keleus/maa-mygo/internal/model"
)

const maxImportBytes = 16 << 20

// Unique returns a trimmed profile name that does not collide with any
// existing profile name in settings.
func Unique(settings *model.Settings, name string) string {
	base := strings.TrimSpace(name)
	s := base
	for i := 2; ; i++ {
		if !slices.ContainsFunc(settings.Profiles, func(p model.Profile) bool {
			return strings.TrimSpace(p.Name) == s
		}) {
			return s
		}
		s = fmt.Sprintf("%s %d", base, i)
	}
}

// Import parses a MaaMac settings file, a single MaaMac profile, or a Windows
// MaaWpfGui gui.new.json payload and merges the sanitized profiles into a copy
// of current. On failure, current is never modified.
func Import(current *model.Settings, data []byte) (next *model.Settings, note string, err error) {
	return importWithCopies(current, data, nil)
}

type localEntry func(string) (model.Entry, bool, error)

func importWithCopies(current *model.Settings, data []byte, local localEntry) (next *model.Settings, note string, err error) {
	if current == nil {
		return nil, "", errors.New("配置版本或索引不正确")
	}
	if len(data) >= maxImportBytes {
		return nil, "", errors.New("请选择小于 16 MB 的 JSON 配置文件")
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	var top any
	if err := jsondoc.Decode(data, &top); err != nil {
		return nil, "", err
	}
	root, _ := top.(map[string]any)
	_, windows := root["Configurations"]
	_, hasProfiles := root["profiles"]

	var (
		profiles       []model.Profile
		selected       int
		skipped        int
		needsReview    int
		scripts        int
		pendingScripts int
		skippedScripts int
	)
	switch {
	case windows:
		summary, err := importWindows(root, local)
		if err != nil {
			return nil, "", err
		}
		profiles = summary.profiles
		selected = summary.selected
		skipped = summary.skipped
		needsReview = summary.needsReview
		scripts = summary.scripts
		pendingScripts = summary.pendingScripts
		skippedScripts = summary.skippedScripts
	case hasProfiles:
		all, err := model.Decode(data)
		if err != nil {
			return nil, "", err
		}
		profiles = all.Profiles
		selected = all.Selected
	default:
		var profile model.Profile
		if err := jsondoc.Decode(data, &profile); err != nil {
			return nil, "", fmt.Errorf("请选择 MaaMac 配置或 Windows gui.new.json: %w", err)
		}
		profiles = []model.Profile{profile}
	}

	if len(profiles) == 0 {
		return nil, "", errors.New("未找到可以导入的配置")
	}

	next = current.Clone()
	count := len(profiles)
	next.Selected = len(next.Profiles) + selected
	for _, p := range profiles {
		copied := p.Duplicate(Unique(next, p.Name))
		copied.ADBDebug = model.ADBDebug{}
		copied.Device["adb"] = model.DefaultADB
		copied.Device["launch"], copied.Device["avd_name"] = "", ""
		copied.AfterQueue = nil
		for i := range copied.Tasks {
			task := &copied.Tasks[i]
			if task.Params == nil {
				return nil, "", errors.New("任务参数格式错误")
			}
			for _, k := range []string{"report_to_penguin", "report_to_yituliu", "penguin_id", "yituliu_id"} {
				delete(task.Params, k)
			}
			if !windows {
				if err := catalog.ValidateFields(task.Kind, task.Params); err != nil {
					return nil, "", err
				}
			}
		}
		next.Profiles = append(next.Profiles, copied)
	}
	if err := next.Validate(); err != nil {
		return nil, "", err
	}

	var msg strings.Builder
	fmt.Fprintf(&msg, "已导入 %d 套配置，定时、汇报、外部推送和队列完成后动作已关闭，请核对设备与任务", count)
	if windows {
		fmt.Fprintf(&msg, "。Windows 迁移已清除源石预算，跳过 %d 项，停用待复核 %d 项", skipped, needsReview)
		if scripts > 0 || skippedScripts > 0 {
			fmt.Fprintf(&msg, "。已迁移 %d 份作业，自动编队和理智药默认关闭", scripts)
			if pendingScripts > 0 {
				fmt.Fprintf(&msg, "。%d 项只有编号，请在「自动战斗」中点「补齐作业」", pendingScripts)
			}
			if skippedScripts != 0 {
				fmt.Fprintf(&msg, "，另有 %d 份需在「自动战斗」中单独选择本地文件", skippedScripts)
			}
		}
	}
	return next, msg.String(), nil
}

// Export omits push credentials and the inactive local ADB connection.
func Export(p model.Profile) ([]byte, error) {
	clean := p.WithoutPush()
	clean.ADBDebug = model.ADBDebug{}
	if err := clean.Validate(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(clean); err != nil {
		return nil, errors.New("配置包含无效 JSON 值")
	}
	return buf.Bytes(), nil
}

func getField(v any, key string) any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m[key]
}

func getFieldOK(v any, key string) (any, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	val, exists := m[key]
	return val, exists
}

func asString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func asStringOr(v any, fallback string) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fallback
}

func isTrue(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func isFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func asSlice(v any) []any {
	a, _ := v.([]any)
	return a
}

func isArray(v any) bool {
	switch v.(type) {
	case []any, []string, []int, []map[string]any:
		return true
	default:
		return false
	}
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		if n == "-0" {
			return 0, false
		}
		i, err := strconv.ParseInt(string(n), 10, 64)
		return i, err == nil
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		if uint64(n) > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	default:
		return 0, false
	}
}

func asUint64(v any) (uint64, bool) {
	switch n := v.(type) {
	case json.Number:
		u, err := strconv.ParseUint(string(n), 10, 64)
		return u, err == nil
	case int:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int8:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int16:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int32:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int64:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case uint:
		return uint64(n), true
	case uint8:
		return uint64(n), true
	case uint16:
		return uint64(n), true
	case uint32:
		return uint64(n), true
	case uint64:
		return n, true
	default:
		return 0, false
	}
}

func asFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

func cloneJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneJSON(val)
		}
		return out
	default:
		return v
	}
}
