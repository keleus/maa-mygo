package coreevents

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Callback details can also contain identifiers, file paths and OCR output.
// Format known fields only, never the entire callback.
func number(v any) string {
	n, ok := v.(json.Number)
	if !ok {
		return ""
	}
	if _, err := strconv.ParseUint(n.String(), 10, 64); err != nil {
		return ""
	}
	return n.String()
}

func drops(v any) string {
	items, _ := v.([]any)
	var rows []string
	for _, item := range items {
		row, _ := item.(map[string]any)
		name, _ := row["itemName"].(string)
		if name == "" {
			name, _ = row["itemId"].(string)
		}
		if qty := number(row["quantity"]); name != "" && qty != "" {
			rows = append(rows, name+" × "+qty)
		}
	}
	return strings.Join(rows, "，")
}

// CopilotRow converts MaaCore's zero-based book ID to a display row.
// A missing ID or the single-operation sentinel (-1) has no list row.
func CopilotRow(details map[string]any) int {
	id, err := strconv.Atoi(number(details["id"]))
	if err != nil || id >= 200 {
		return 0
	}
	return id + 1
}

var copilotActions = map[string]string{
	"Deploy": "部署", "UseSkill": "释放技能", "Retreat": "撤退", "SkillDaemon": "自动释放技能",
	"SwitchSpeed": "切换倍速", "SkillUsage": "设置技能用法", "BulletTime": "进入子弹时间",
	"Output": "作业提示", "MoveCamera": "移动镜头", "DrawCard": "抽卡", "CheckIfStartOver": "检查是否重开",
	"ResetStopwatch": "重置计时", "Click": "点击", "Swipe": "滑动", "SetUnitLocation": "设置干员位置",
}

func detail(what string, data map[string]any) string {
	var parts []string
	switch what {
	case "CopilotPrecheckFile":
		parts = append(parts, "预检作业")
		if nav, _ := data["nav_name"].(string); nav != "" {
			parts = append(parts, nav)
		}
	case "CopilotListLoadTaskFileSuccess":
		parts = append(parts, "已载入作业")
		if row := CopilotRow(data); row > 0 {
			parts = append(parts, fmt.Sprintf("列表第 %d 份", row))
		}
		if stage, _ := data["stage_name"].(string); stage != "" {
			parts = append(parts, stage)
		}
	case "BattleFormation":
		parts = append(parts, "自动编队")
		formation, _ := data["formation"].([]any)
		var names []string
		for _, item := range formation {
			if name, _ := item.(string); name != "" {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			parts = append(parts, strings.Join(names, "、"))
		}
	case "BattleFormationSelected":
		if name, _ := data["selected"].(string); name != "" {
			return "编队选中 · " + name
		}
	case "BattleFormationOperUnavailable":
		name, _ := data["oper_name"].(string)
		return "干员不满足编队要求 · " + name
	case "BattleFormationParseFailed":
		return "编队识别失败"
	case "CopilotAction":
		action, _ := data["action"].(string)
		if label := copilotActions[action]; label != "" {
			parts = append(parts, "作业步骤", label)
			if target, _ := data["target"].(string); target != "" {
				parts = append(parts, target)
			}
		}
	case "SSSStage":
		if stage, _ := data["stage"].(string); stage != "" {
			return "保全派驻 · " + stage
		}
	case "SSSGamePass":
		return "保全派驻 · 通关"
	case "StageDrops":
		stage, _ := data["stage"].(string)
		if fields, ok := data["stage"].(map[string]any); ok {
			stage, _ = fields["stageCode"].(string)
		}
		if stage != "" {
			parts = append(parts, "结算 "+stage)
		}
		if n := number(data["cur_times"]); n != "" {
			parts = append(parts, "本轮 "+n+" 次")
		}
		if s := drops(data["drops"]); s != "" {
			parts = append(parts, "本次掉落 · "+s)
		}
		if s := drops(data["stats"]); s != "" {
			parts = append(parts, "累计掉落 · "+s)
		}
	case "FightTimes":
		label := "开始作战"
		if data["finished"] == true {
			label = "作战结束"
		}
		parts = append(parts, label)
		if n := number(data["times"]); n != "" {
			parts = append(parts, "作战次数 "+n)
		}
		if n := number(data["series"]); n != "" && n != "0" {
			parts = append(parts, n+" 连战")
		}
		if n := number(data["sanity_cost"]); n != "" {
			parts = append(parts, "理智消耗 "+n)
		}
	case "UseMedicine":
		label := "使用理智药"
		if data["is_expiring"] == true {
			label = "使用临期理智药"
		}
		if n := number(data["count"]); n != "" {
			label += " × " + n
		}
		return label
	case "RecruitResult", "RecruitTagsDetected":
		tags, _ := data["tags"].([]any)
		var names []string
		for _, tag := range tags {
			if s, _ := tag.(string); s != "" {
				names = append(names, s)
			}
		}
		if len(names) > 0 {
			parts = append(parts, "公招标签 · "+strings.Join(names, "、"))
		}
		if what == "RecruitResult" {
			if level := number(data["level"]); level != "" {
				parts = append(parts, "公招星级 "+level+"★")
			}
			if result, ok := data["result"].([]any); ok {
				parts = append(parts, fmt.Sprintf("公招组合 %d 组", len(result)))
			}
		}
	case "RoguelikeInvestment":
		parts = append(parts, "集成战略投资")
		if n := number(data["count"]); n != "" {
			parts = append(parts, "本次 "+n)
		}
		if n := number(data["total"]); n != "" {
			parts = append(parts, "累计 "+n)
		}
	case "VideoRecognition":
		parts = append(parts, "录像识别")
		if stage, _ := data["stage_name"].(string); stage != "" {
			parts = append(parts, stage)
		}
		if opers, ok := data["opers"].([]any); ok {
			parts = append(parts, fmt.Sprintf("识别到 %d 名干员", len(opers)))
		}
	}
	return strings.Join(parts, " · ")
}
