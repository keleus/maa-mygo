package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *Settings) Validate() error {
	if s == nil || s.Version != 1 || s.Selected < 0 || s.Selected >= len(s.Profiles) {
		return errors.New("配置版本或索引不正确")
	}
	if !slices.Contains([]string{"welcome", "runtime", "device", "permissions", "test", "complete"}, s.Onboarding) {
		return errors.New("未知引导阶段")
	}
	if !slices.Contains([]string{"stable", "beta", "alpha"}, s.CoreChannel) {
		return errors.New("未知核心渠道")
	}
	if s.AutoPrebuilt && s.AutoCoreML {
		return errors.New("下载加速包和本机编译不能同时自动启用")
	}
	if s.UpdateHours < 1 || s.UpdateHours > 168 {
		return errors.New("更新间隔应为 1 至 168 小时")
	}
	if s.UpdateLeadMinutes > 60 {
		return errors.New("提前检查时间应为 0 至 60 分钟")
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for i, p := range s.Profiles {
		if err := p.Validate(); err != nil {
			return fmt.Errorf("配置 %d: %w", i+1, err)
		}
		name := strings.TrimSpace(p.Name)
		if ids[p.ID] || names[name] {
			return errors.New("配置名称或 ID 重复")
		}
		ids[p.ID], names[name] = true, true
	}
	return nil
}

func validID(id string) bool {
	canonical, err := canonicalID(id)
	return err == nil && canonical == id
}

// Validate checks the persisted shape. Run-time parameter checks are separate:
// an old disabled card must not prevent the user from opening the editor.
func (p Profile) Validate() error {
	if !validID(p.ID) {
		return errors.New("配置 ID 格式有误")
	}
	if !utf8.ValidString(p.Name) || strings.TrimSpace(p.Name) == "" {
		return errors.New("配置名称无效")
	}
	if p.ReminderMinutes > 120 {
		return errors.New("提前提醒应为 0 至 120 分钟")
	}
	if p.RunLimitMinutes > 10080 {
		return errors.New("最长执行时间不能超过 7 天")
	}
	if !slices.Contains([]string{"queue", "skip", "interrupt"}, p.ScheduledStart) {
		return errors.New("未知定时启动方式")
	}
	if _, err := p.AfterQueue.Normalized(); err != nil {
		return err
	}
	if err := validateDevice(p.Device); err != nil {
		return err
	}
	for k, v := range p.Push {
		if k != "bark" && k != "webhook" {
			return errors.New("未知推送渠道")
		}
		d, ok := v.(map[string]any)
		if !ok || d == nil {
			return errors.New("推送目标格式有误")
		}
		for field, value := range d {
			switch field {
			case "enabled":
				if _, ok := value.(bool); !ok {
					return errors.New("推送开关格式有误")
				}
			case "target":
				if s, ok := value.(string); !ok || !utf8.ValidString(s) {
					return errors.New("推送目标格式有误")
				}
			case "additional":
				extra, ok := value.([]PushTarget)
				if k != "bark" || !ok || extra == nil || slices.ContainsFunc(extra, func(d PushTarget) bool { return !utf8.ValidString(d.Target) }) {
					return errors.New("Bark 设备列表格式有误")
				}
			default:
				return errors.New("未知推送设置")
			}
		}
	}
	for _, t := range p.Timers {
		if err := t.Validate(); err != nil {
			return err
		}
	}
	if err := p.Copilot.validate(); err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, t := range p.Tasks {
		if !validID(t.ID) || ids[t.ID] {
			return errors.New("任务 ID 无效或重复")
		}
		ids[t.ID] = true
		if !slices.Contains(t.Days[:], true) {
			return errors.New("每项任务至少需要选择一天")
		}
		if taskDefaults[t.Kind] == nil || t.Params == nil {
			return errors.New("未知任务或参数类型错误")
		}
		if !utf8.ValidString(t.Name) || !validJSONValue(t.Params, 0) {
			return errors.New("任务包含无效 JSON 值")
		}
	}
	return nil
}

func (t Timer) Validate() error {
	if clock, err := time.Parse("15:04", t.Time); err != nil || clock.Format("15:04") != t.Time {
		return errors.New("时间请写作 HH:MM")
	}
	if !slices.Contains(t.Days[:], true) {
		return errors.New("定时至少选择一天")
	}
	if t.Last != nil {
		if _, err := time.Parse(time.DateOnly, *t.Last); err != nil {
			return errors.New("定时日期格式有误")
		}
	}
	if t.TaskIDs != nil {
		for _, id := range *t.TaskIDs {
			if !validID(id) {
				return errors.New("定时任务 ID 无效")
			}
		}
	}
	return nil
}

// AVDPort accepts canonical Android Emulator console serials only. The
// adjacent odd port belongs to adbd, not the emulator console.
func AVDPort(address string) (string, bool) {
	port, ok := strings.CutPrefix(address, "emulator-")
	n, err := strconv.Atoi(port)
	return port, ok && err == nil && strconv.Itoa(n) == port && n >= 5554 && n <= 5682 && n%2 == 0
}

var avdNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func ValidAVDName(name string) bool { return avdNamePattern.MatchString(name) }

func ValidateAVD(name, address, launch, touch string) error {
	if name == "" {
		return nil
	}
	if _, ok := AVDPort(address); !ok || touch == "MacPlayTools" {
		return errors.New("AVD 自动启动需要 emulator-5554 至 emulator-5682 的偶数端口序列号和安卓触控方式")
	}
	if launch != "" {
		return errors.New("自动启动 AVD 时请清空「启动应用」")
	}
	if !ValidAVDName(name) {
		return errors.New("请填写有效的 AVD 名称，仅支持英文字母、数字、点、下划线和连字符")
	}
	return nil
}

func validateDevice(d map[string]any) error {
	defaults := defaultDevice()
	if len(d) != len(defaults) {
		return errors.New("设备设置字段不完整")
	}
	for key, def := range defaults {
		switch def.(type) {
		case bool:
			if _, ok := d[key].(bool); !ok {
				return fmt.Errorf("设备字段 %s 应为开关", key)
			}
		case string:
			if v, ok := d[key].(string); !ok || !utf8.ValidString(v) {
				return fmt.Errorf("设备字段 %s 应为文本", key)
			}
		}
	}
	if !slices.Contains([]string{"Official", "Bilibili", "txwy", "YoStarEN", "YoStarJP", "YoStarKR"}, d["client"].(string)) {
		return errors.New("未知区服")
	}
	touch := d["touch"].(string)
	if !slices.Contains([]string{"MacPlayTools", "maatouch", "minitouch", "adb", "MaaFwAdb"}, touch) {
		return errors.New("未知触控方式")
	}
	if !slices.Contains([]string{"MacSCK", "MacBGR", "CompatMac"}, d["capture"].(string)) {
		return errors.New("未知截图方式")
	}
	addr := d["address"].(string)
	if addr == "" || addr[0] == '-' || strings.IndexFunc(addr, func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.ContainsRune("_:.-[]", c))
	}) >= 0 {
		return errors.New("请输入有效设备序列号或 IP:端口")
	}
	if err := ValidateAVD(d["avd_name"].(string), addr, d["launch"].(string), touch); err != nil {
		return err
	}
	if !integerIn(d["wait_seconds"], 0, 600) {
		return errors.New("等待时间应为 0 至 600 秒")
	}
	if launch := d["launch"].(string); launch != "" && (!strings.HasPrefix(launch, "/") || !strings.HasSuffix(launch, ".app")) {
		return errors.New("启动路径应指向 .app")
	}
	if adb := d["adb"].(string); touch != "MacPlayTools" && (!strings.HasPrefix(adb, "/") || strings.ContainsAny(adb, "\"'\x60$\n\r;&|<>")) {
		return errors.New("请填写有效的 ADB 绝对路径")
	}
	return nil
}

func integerIn(v any, min, max int64) bool {
	var n int64
	switch value := v.(type) {
	case json.Number:
		i, err := value.Int64()
		if err != nil || value == "-0" || strconv.FormatInt(i, 10) != string(value) {
			return false
		}
		n = i
	case int:
		n = int64(value)
	case int32:
		n = int64(value)
	case int64:
		n = value
	case uint32:
		n = int64(value)
	case uint64:
		if value > math.MaxInt64 {
			return false
		}
		n = int64(value)
	default:
		return false
	}
	return n >= min && n <= max
}

// Values are never rewritten through floating point. The range check only
// prevents saving numbers that serde_json would reject when reading the file.
func validJSONValue(value any, depth int) bool {
	if depth > 120 {
		return false
	}
	switch v := value.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case string:
		return utf8.ValidString(v)
	case json.Number:
		_, err := v.Float64()
		return err == nil && json.Valid([]byte(v))
	case float32:
		return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
	case float64:
		return !math.IsNaN(v) && !math.IsInf(v, 0)
	case map[string]any:
		for key, child := range v {
			if !utf8.ValidString(key) || !validJSONValue(child, depth+1) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !validJSONValue(child, depth+1) {
				return false
			}
		}
	case []map[string]any:
		for _, child := range v {
			if !validJSONValue(child, depth+1) {
				return false
			}
		}
	case []string:
		for _, s := range v {
			if !utf8.ValidString(s) {
				return false
			}
		}
	case []int:
		return true
	default:
		return false
	}
	return true
}
