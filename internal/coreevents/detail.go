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

func detail(what string, data map[string]any) string {
	var parts []string
	switch what {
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
