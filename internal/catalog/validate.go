package catalog

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const copilotLimit = 200

type copilotCodeKind int

const (
	copilotCodeNone copilotCodeKind = iota
	copilotCodeOne
	copilotCodeSet
)

func checkField(field Field, v any) error {
	valid := false
	switch field.Type {
	case "int":
		minVal := int64(0)
		if field.Key == "difficulty" || field.Key == "series" {
			minVal = -1
		}
		if n, ok := asInt64(v); ok && n >= minVal && n <= math.MaxInt32 {
			valid = true
		}
	case "ratio":
		if f, ok := asFloat64(v); ok && f >= 0.0 && f <= 1.0 {
			valid = true
		}
	case "text", "path":
		_, valid = v.(string)
	case "strings":
		if arr, ok := asSlice(v); ok {
			valid = true
			for _, item := range arr {
				if _, ok := item.(string); !ok {
					valid = false
					break
				}
			}
		}
	case "numbers":
		if arr, ok := asSlice(v); ok {
			valid = true
			for _, item := range arr {
				n, ok := asInt64(item)
				if !ok || n < 1 || n > 6 {
					valid = false
					break
				}
			}
		}
	case "array":
		_, valid = asSlice(v)
	case "object":
		_, valid = asMap(v)
	case "bool":
		_, valid = v.(bool)
	}
	if !valid {
		return fmt.Errorf("%s格式不正确", field.Title)
	}

	if n, ok := asInt64(v); ok {
		minVal, maxVal := int64(math.MinInt64), int64(math.MaxInt64)
		switch field.Key {
		case "series":
			minVal, maxVal = -1, 10
		case "medicine_expire_days":
			minVal, maxVal = 0, 7
		case "formation_index", "recruit_limit":
			minVal, maxVal = 0, 4
		case "extra_tags_mode":
			minVal, maxVal = 0, 2
		case "blackflow_start_rewards":
			minVal, maxVal = 0, 4095
		case "support_unit_usage":
			minVal, maxVal = 0, 3
		case "loop_times":
			minVal, maxVal = 1, 9999
		case "runs", "starts_count":
			minVal, maxVal = 1, math.MaxInt64
		}
		if n < minVal || n > maxVal {
			return fmt.Errorf("%s超出范围", field.Title)
		}
	}
	return nil
}

// ValidateFields checks only fields that are present. An imported or disabled
// draft may still need a file or a target before it can be run.
func ValidateFields(kind string, params map[string]any) error {
	if params == nil {
		return errors.New("参数必须是 JSON 对象")
	}
	idx, ok := specIndex[kind]
	if !ok {
		return errors.New("未知任务")
	}
	spec := &specs[idx]
	for _, f := range spec.Fields {
		if v, exists := params[f.Key]; exists {
			if err := checkField(f, v); err != nil {
				return err
			}
		}
	}

	return nil
}

// Validate additionally requires a complete, runnable set of parameters.
func Validate(kind string, params map[string]any) error {
	if err := ValidateFields(kind, params); err != nil {
		return err
	}
	switch kind {
	case "Fight":
		return validateFight(params)
	case "Infrast":
		return validateInfrast(params)
	case "Recruit":
		return validateRecruit(params)
	case "Copilot", "ParadoxCopilot", "SSSCopilot":
		return validateCopilot(kind, params)
	case "VideoRecognition":
		if !hasNonEmptyString(params, "filename") {
			return errors.New("请选择文件")
		}
	case "OperProgress":
		return validateOperProgress(params)
	case "UserDataUpdate":
		return validateUserDataUpdate(params)
	case "Stock":
		return validateStock(params)
	case "SwitchTheme":
		if !hasNonEmptySlice(params, "themes") {
			return errors.New("请输入主题")
		}
	case "SingleStep":
		return validateSingleStep(params)
	case "Custom":
		if !hasNonEmptySlice(params, "task_names") {
			return errors.New("请输入任务入口")
		}
	case "Roguelike":
		return validateRoguelike(params)
	}
	return nil
}

func validateFight(p map[string]any) error {
	if intEquals(p["times"], 0) {
		return errors.New("作战次数应大于 0，留空则不限次数")
	}
	if stages, ok := asSlice(p["backup_stages"]); ok && len(stages) > 0 {
		// An explicit empty string denotes Current/Last in any row.
		// A missing first stage or a whitespace-only code is still invalid.
		if stage, ok := p["stage"].(string); !ok || stage != "" && strings.TrimSpace(stage) == "" {
			return errors.New("使用备用关卡时请填写首选关卡")
		}
		for _, v := range stages {
			s, ok := v.(string)
			if !ok || s != "" && strings.TrimSpace(s) == "" {
				return errors.New("备用关卡不能为空白字符")
			}
		}
	}
	if isTrue(p["inventory_target"]) {
		obj, ok := asMap(p["drops"])
		if !ok || len(obj) == 0 {
			return errors.New("目标库存模式需至少一项材料")
		}
	}
	if obj, ok := asMap(p["drops"]); ok {
		for _, v := range obj {
			n, ok := asInt64(v)
			if !ok || n <= 0 || n > math.MaxInt32 {
				return errors.New("掉落数量必须为正整数")
			}
		}
	}
	return nil
}

func validateInfrast(p map[string]any) error {
	if !hasNonEmptySlice(p, "facility") {
		return errors.New("请选择设施")
	}
	if intEquals(p["mode"], 10000) && !hasNonEmptyString(p, "filename") {
		return errors.New("请指定排班表")
	}
	return nil
}

func validateRecruit(p map[string]any) error {
	_, hasSelect := asSlice(p["select"])
	_, hasConfirm := asSlice(p["confirm"])
	if !hasSelect || !hasConfirm {
		return errors.New("需要选择与确认星级列表")
	}
	if times, ok := asMap(p["recruitment_time"]); ok {
		for k, v := range times {
			switch k {
			case "3", "4", "5", "6":
			default:
				return errors.New("公招时间需为 1 至 9 小时，以 10 分钟为单位")
			}
			n, ok := asUint64(v)
			if !ok || n < 60 || n > 540 || n%10 != 0 {
				return errors.New("公招时间需为 1 至 9 小时，以 10 分钟为单位")
			}
		}
	}
	return nil
}

func validateCopilot(kind string, p map[string]any) error {
	key := "copilot_list"
	if kind == "ParadoxCopilot" {
		key = "list"
	}
	filename, hasFile := nonEmptyString(p["filename"])
	rows, _ := asSlice(p[key])
	if !hasFile && len(rows) == 0 {
		return errors.New("请选择作业文件或填写列表")
	}
	if _, hasListKey := p[key]; hasFile && hasListKey {
		return errors.New("单个作业与作业列表只能设置一项")
	}
	if len(rows) > copilotLimit {
		return fmt.Errorf("作业列表不能超过 %d 项", copilotLimit)
	}
	if kind == "SSSCopilot" {
		isBatch := len(rows) > 0
		if !isBatch && hasFile {
			if codeKind, err := parseCopilotCode(filename); err == nil && codeKind == copilotCodeSet {
				isBatch = true
			}
		}
		if !hasFile || isBatch {
			return errors.New("保全派驻仅支持单个作业")
		}
	}
	if hasFile {
		if err := validateCopilotSource(filename); err != nil {
			return err
		}
	} else {
		anyChecked := false
		for _, v := range rows {
			if !isRowUnchecked(v) {
				anyChecked = true
				break
			}
		}
		if !anyChecked {
			return errors.New("请至少勾选一份作业")
		}
		for _, v := range rows {
			if m, ok := asMap(v); ok {
				for _, bk := range []string{"checked", "is_raid"} {
					if bv, exists := m[bk]; exists {
						if _, isBool := bv.(bool); !isBool {
							return errors.New("作业勾选或突袭设置无效")
						}
					}
				}
				if isFalse(m["checked"]) {
					continue
				}
			}
			item, ok := scriptItem(v)
			if !ok {
				return errors.New("列表中存在空作业")
			}
			if err := validateCopilotSource(item); err != nil {
				return err
			}
			if m, ok := asMap(v); ok {
				if navVal, exists := m["nav_name_override"]; exists {
					navStr, ok := navVal.(string)
					if !ok {
						return errors.New("导航关卡应为文本")
					}
					if err := ValidateNavigation(navStr); err != nil {
						return err
					}
				}
			}
		}
	}

	if kind == "Copilot" && isTrue(p["formation"]) {
		if intEquals(p["support_unit_usage"], 2) && !hasNonEmptyString(p, "support_unit_name") {
			return errors.New("请指定要借用的助战干员")
		}
		if err := validateCopilotExtra(p); err != nil {
			return err
		}
	}
	return nil
}

func validateCopilotExtra(p map[string]any) error {
	opers, _ := asSlice(p["user_additional"])
	for _, item := range opers {
		oper, ok := asMap(item)
		if !ok || !hasNonEmptyString(oper, "name") {
			return errors.New("额外干员需要姓名，技能应为 0 至 3")
		}
		if skillVal, exists := oper["skill"]; exists {
			n, ok := asUint64(skillVal)
			if !ok || n > 3 {
				return errors.New("额外干员需要姓名，技能应为 0 至 3")
			}
		}
		if modVal, exists := oper["module"]; exists {
			n, ok := asInt64(modVal)
			if !ok || n < -1 || n > 5 {
				return errors.New("额外干员的模组编号应为 -1 至 5")
			}
		}
	}
	return nil
}

// ValidateNavigation checks the stage name accepted by the Copilot navigator.
func ValidateNavigation(name string) error {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 96 {
		return errors.New("导航关卡名请填地图上的关卡编号，如 EX-1，或留空自动识别")
	}
	for _, r := range name {
		if unicode.IsControl(r) || strings.ContainsRune(":',.()|[]?，。【】｛｝；：", r) {
			return errors.New("导航关卡名请填地图上的关卡编号，如 EX-1，或留空自动识别")
		}
	}
	return nil
}

func validateCopilotSource(input string) error {
	s := strings.TrimSpace(input)
	if s == "" {
		return errors.New("请粘贴作业码或选择作业文件")
	}
	_, err := parseCopilotCode(s)
	return err
}

func parseCopilotCode(input string) (copilotCodeKind, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return copilotCodeNone, nil
	}
	if s[0] == '{' || s[0] == '/' ||
		strings.HasPrefix(s, "builtin://") ||
		strings.HasPrefix(s, "local://") {
		return copilotCodeNone, nil
	}
	lower := toASCIILower(s)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		u, err := url.Parse(lower)
		if err != nil || u.Host == "" {
			return copilotCodeNone, errors.New("作业站链接格式有误")
		}
		switch u.Hostname() {
		case "zoot.plus", "prts.plus", "www.zoot.plus", "www.prts.plus":
		default:
			return copilotCodeNone, errors.New("只支持作业站分享链接、作业码或本地 JSON")
		}
		route := u.Path
		if strings.HasPrefix(u.Fragment, "/") {
			route = u.Fragment
		}
		if before, _, found := strings.Cut(route, "?"); found {
			route = before
		}
		route = strings.Trim(route, "/")
		if kind, id, ok := strings.Cut(route, "/"); ok {
			switch kind {
			case "operation", "copilot":
				if _, err := parsePositiveUint32(id); err != nil {
					return copilotCodeNone, err
				}
				return copilotCodeOne, nil
			case "operation-set", "set":
				if _, err := parsePositiveUint32(id); err != nil {
					return copilotCodeNone, err
				}
				return copilotCodeSet, nil
			}
		}
		for _, pair := range parseQueryPairs(u.RawQuery) {
			switch pair[0] {
			case "operationid", "copilotid", "operation":
				if _, err := parsePositiveUint32(pair[1]); err != nil {
					return copilotCodeNone, err
				}
				return copilotCodeOne, nil
			case "operationsetid", "setid", "operation-set":
				if _, err := parsePositiveUint32(pair[1]); err != nil {
					return copilotCodeNone, err
				}
				return copilotCodeSet, nil
			}
		}
		return copilotCodeNone, errors.New("请在作业站复制单份作业码或作业集码")
	}

	prefixed := false
	digits := lower
	if rest, ok := strings.CutPrefix(lower, "maa://"); ok {
		prefixed = true
		digits = rest
	} else if rest, ok := strings.CutPrefix(lower, "prts://"); ok {
		prefixed = true
		digits = rest
	}
	isSet := false
	id := digits
	if rest, ok := strings.CutPrefix(digits, "s"); ok {
		isSet = true
		id = strings.TrimPrefix(rest, "/")
	}
	if !prefixed && (id == "" || !allASCIIDigits(id)) {
		return copilotCodeNone, nil
	}
	if _, err := parsePositiveUint32(id); err != nil {
		return copilotCodeNone, err
	}
	if isSet {
		return copilotCodeSet, nil
	}
	return copilotCodeOne, nil
}

func parsePositiveUint32(s string) (uint32, error) {
	if s == "" || !allASCIIDigits(s) {
		return 0, errors.New("作业编号应为正整数")
	}
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil || n == 0 {
		return 0, errors.New("作业编号应为正整数")
	}
	return uint32(n), nil
}

func allASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func toASCIILower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

func parseQueryPairs(rawQuery string) [][2]string {
	if rawQuery == "" {
		return nil
	}
	parts := strings.Split(rawQuery, "&")
	pairs := make([][2]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		if dk, err := url.QueryUnescape(k); err == nil {
			k = dk
		}
		if dv, err := url.QueryUnescape(v); err == nil {
			v = dv
		}
		pairs = append(pairs, [2]string{k, v})
	}
	return pairs
}

func validateOperProgress(p map[string]any) error {
	plans, ok := asSlice(p["plans"])
	if !ok || len(plans) == 0 {
		return errors.New("请先添加养成计划")
	}
	for _, item := range plans {
		plan, ok := asMap(item)
		if !ok || !hasNonEmptyString(plan, "name") {
			return errors.New("请选择养成干员")
		}
		if v, exists := plan["elite"]; exists {
			n, ok := asInt64(v)
			if !ok || n < 1 || n > 2 {
				return errors.New("精英化或技能目标超出范围")
			}
		}
		if v, exists := plan["skill_level"]; exists {
			n, ok := asInt64(v)
			if !ok || n < 2 || n > 7 {
				return errors.New("精英化或技能目标超出范围")
			}
		}
		if v, exists := plan["skill_mastery"]; exists {
			arr, ok := asSlice(v)
			if !ok || len(arr) != 3 {
				return errors.New("专精目标应为三个 0 至 3 的等级")
			}
			for _, elem := range arr {
				n, ok := asUint64(elem)
				if !ok || n > 3 {
					return errors.New("专精目标应为三个 0 至 3 的等级")
				}
			}
		}
	}
	return nil
}

func validateUserDataUpdate(p map[string]any) error {
	if !isTrue(p["operators"]) && !isTrue(p["depot"]) {
		return errors.New("请至少选择一项数据")
	}
	interval, _ := p["interval"].(string)
	switch interval {
	case "always", "daily", "weekly":
		return nil
	default:
		return errors.New("请选择有效的同步频率")
	}
}

func validateStock(p map[string]any) error {
	plans, ok := asSlice(p["plans"])
	if !ok || len(plans) == 0 {
		return errors.New("请指定至少一种材料")
	}
	for _, elem := range plans {
		plan, ok := asMap(elem)
		if !ok {
			return errors.New("缺少材料 ID")
		}
		item, ok := plan["item"].(string)
		if !ok || item == "" {
			return errors.New("缺少材料 ID")
		}
		stage, ok := plan["stage"].(string)
		if !ok || stage == "" {
			return errors.New("缺少关卡")
		}
		target, ok := asInt64(plan["target"])
		if !ok || target < 1 || target > math.MaxInt32 {
			return errors.New("目标库存须为正整数")
		}
		for _, k := range []string{"medicine", "stone"} {
			if v, exists := plan[k]; exists {
				n, ok := asUint64(v)
				if !ok || n > math.MaxInt32 {
					return errors.New("库存计划的药剂与源石上限必须为非负整数")
				}
			}
		}
	}
	return nil
}

func validateSingleStep(p map[string]any) error {
	subtype, _ := p["subtype"].(string)
	switch subtype {
	case "stage":
		details, ok := asMap(p["details"])
		if !ok || !hasNonEmptyString(details, "stage_name") {
			return errors.New("请填写地图关卡")
		}
	case "action":
		details, ok := asMap(p["details"])
		if !ok || !hasNonEmptySlice(details, "actions") {
			return errors.New("请至少添加一个作业动作")
		}
	}
	return nil
}

func validateRoguelike(p map[string]any) error {
	mode := int64(0)
	if n, ok := asInt64(p["mode"]); ok {
		mode = n
	}
	theme := "Phantom"
	if s, ok := p["theme"].(string); ok {
		theme = s
	}
	if !slices.Contains(RogueModes(theme), mode) {
		return errors.New("该主题不支持当前模式")
	}
	for _, k := range []string{"core_char_list", "collectible_mode_core_char_list"} {
		if rogueActive(p, k) {
			if arr, ok := asSlice(p[k]); ok {
				if len(arr) > 3 {
					return errors.New("开局最多指定三名干员")
				}
				for _, item := range arr {
					m, ok := asMap(item)
					if !ok || !hasNonEmptyString(m, "name") {
						return errors.New("开局最多指定三名干员")
					}
				}
			}
		}
	}
	if mode == 20001 {
		n, ok := asUint64(p["find_playTime_target"])
		if !ok || n < 1 || n > 3 {
			return errors.New("请选择常乐节点")
		}
	}
	if mode == 30003 {
		animals, ok := asSlice(p["blackflow_start_animals"])
		if !ok {
			return errors.New("请设置开局动物")
		}
		serpents := 0
		for _, v := range animals {
			if s, ok := v.(string); ok && s == "swaddled_feathered_serpent" {
				serpents++
			}
		}
		if len(animals) > 2 || serpents > 1 {
			return errors.New("开局最多两只动物，羽蛇最多一只")
		}
		if _, ok := asUint64(p["blackflow_start_rewards"]); !ok {
			return errors.New("请设置开局奖励，0 表示不限")
		}
		if isTrue(p["blackflow_start_utopia"]) {
			if !hasNonEmptySlice(p, "blackflow_start_reward_priority") {
				return errors.New("凹实托邦需至少选择一项奖励优先级")
			}
			if d, ok := asInt64(p["difficulty"]); ok && d != -1 && d < 6 {
				return errors.New("凹实托邦请使用不切换或难度 6 及以上")
			}
		}
	}
	return nil
}

// RogueModes lists the modes supported by the selected theme.
func RogueModes(theme string) []int64 {
	if theme == "BlackFlow" {
		return []int64{0, 1, 30001, 30003}
	}
	modes := []int64{0, 1, 4, 6, 7}
	switch theme {
	case "Sami":
		modes = append(modes, 5)
	case "JieGarden":
		modes = append(modes, 20001)
	case "Sarkaz":
		modes = append(modes, 10001)
	}
	return modes
}

func rogueActive(p map[string]any, key string) bool {
	theme := "Phantom"
	if s, ok := p["theme"].(string); ok {
		theme = s
	}
	mode := int64(0)
	if n, ok := asInt64(p["mode"]); ok {
		mode = n
	}
	flight := theme == "BlackFlow" && mode == 0 && isTrue(p["blackflow_flight"])
	prepare := mode == 30003 && isTrue(p["blackflow_prep_flight"])
	switch key {
	case "core_char_list":
		return mode != 6 && !flight
	case "collectible_mode_core_char_list":
		return mode == 30003 && !prepare
	default:
		return true
	}
}

func scriptItem(v any) (string, bool) {
	if s, ok := v.(string); ok {
		return s, true
	}
	if m, ok := asMap(v); ok {
		s, ok := m["filename"].(string)
		return s, ok
	}
	return "", false
}

func isRowUnchecked(v any) bool {
	m, ok := asMap(v)
	return ok && isFalse(m["checked"])
}

func isTrue(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func isFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func intEquals(v any, target int64) bool {
	n, ok := asInt64(v)
	return ok && n == target
}

func nonEmptyString(v any) (string, bool) {
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", false
	}
	return s, true
}

func hasNonEmptyString(m map[string]any, key string) bool {
	_, ok := nonEmptyString(m[key])
	return ok
}

func hasNonEmptySlice(m map[string]any, key string) bool {
	arr, ok := asSlice(m[key])
	return ok && len(arr) > 0
}
