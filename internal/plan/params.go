// Package plan converts the client's saved task descriptions into MaaCore
// requests. All conversions operate on a copy and leave editor values intact.
package plan

import (
	"encoding/json"
	"maps"
	"strconv"
)

func integer(value any, fallback int) int {
	switch n := value.(type) {
	case json.Number:
		if v, err := strconv.Atoi(string(n)); err == nil {
			return v
		}
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		if n == float64(int(n)) {
			return int(n)
		}
	}
	return fallback
}

// Params only changes top-level keys so both the queue and the low-level
// control protocol can share these conversions without mutating the draft.
func Params(kind string, params, device map[string]any) map[string]any {
	p := maps.Clone(params)
	if p == nil {
		p = make(map[string]any)
	}
	client, _ := device["client"].(string)
	if client == "" {
		client = "Official"
	}
	if kind == "StartUp" || kind == "CloseDown" || kind == "Fight" {
		p["client_type"] = client
	}
	if kind == "Fight" || kind == "Recruit" {
		server := map[string]string{"YoStarEN": "US", "YoStarJP": "JP", "YoStarKR": "KR"}[client]
		if server == "" {
			server = "CN"
		}
		p["server"] = server
	}
	for _, k := range []string{"enable", "backup_stages", "visit_friends_once", "credit_fight_once", "plan_by_time", "cycle_plan", "smart_rest", "extend_medicine", "inventory_target", "assist_operbox", "use_imported_roster"} {
		delete(p, k)
	}
	switch kind {
	case "Fight":
		if _, ok := p["series"]; !ok {
			p["series"] = 0
		}
	case "Infrast":
		if integer(p["mode"], 0) != 10000 {
			delete(p, "filename")
			delete(p, "plan_index")
		}
	case "Recruit":
		delete(p, "recruit_limit")
		for flag, key := range map[string]string{"preserve_enabled": "preserve_tags", "prefer_enabled": "first_tags"} {
			if p[flag] == false {
				p[key] = []any{}
			}
			delete(p, flag)
		}
		if integer(p["times"], -1) == 0 {
			p["confirm"] = []any{}
			for _, k := range []string{"refresh", "expedite", "set_time"} {
				p[k] = false
			}
		}
	case "Copilot":
		if p["formation"] != true {
			for _, k := range []string{"formation_index", "user_additional", "support_unit_usage", "support_unit_name", "add_trust", "ignore_requirements", "operbox_data_path"} {
				delete(p, k)
			}
		}
		if integer(p["support_unit_usage"], 0) != 2 {
			delete(p, "support_unit_name")
		}
	case "Roguelike":
		delete(p, "recover_frozen_game")
		for k := range p {
			if !RogueFieldActive(params, k) {
				delete(p, k)
			}
		}
		for _, key := range []string{"monthly_squad_auto_iterate", "monthly_squad_check_comms", "deep_exploration_auto_iterate"} {
			if _, ok := p[key]; !ok && RogueFieldActive(params, key) {
				p[key] = true
			}
		}
		for flag, prefix := range map[string]string{"blackflow_flight": "", "blackflow_prep_flight": "collectible_mode_"} {
			if p[flag] == true {
				p[prefix+"squad"] = "特勤分队"
				p[prefix+"roles"] = "稳扎稳打"
				p[prefix+"core_char_list"] = []any{map[string]any{"name": "机械师", "use_support": false}}
			}
			delete(p, flag)
		}
	}
	return p
}

// RogueFieldActive reports whether an option applies to this theme and mode.
func RogueFieldActive(p map[string]any, key string) bool {
	theme, _ := p["theme"].(string)
	mode := integer(p["mode"], 0)
	flight := theme == "BlackFlow" && mode == 0 && p["blackflow_flight"] == true
	prepare := mode == 30003 && p["blackflow_prep_flight"] == true
	switch key {
	case "blackflow_flight":
		return theme == "BlackFlow" && mode == 0
	case "blackflow_prep_flight":
		return mode == 30003
	case "squad", "roles", "core_char", "core_char_list", "use_support", "use_nonfriend_support":
		return mode != 6 && !flight
	case "stop_at_final_boss", "stop_at_max_level", "recover_frozen_game":
		return mode == 0
	case "monthly_squad_auto_iterate", "monthly_squad_check_comms":
		return mode == 6
	case "deep_exploration_auto_iterate":
		return mode == 7
	case "find_playTime_target":
		return mode == 20001
	case "blackflow_strategy":
		return theme == "BlackFlow" && mode != 30003 && !flight
	case "blackflow_cultivation_target":
		return theme == "BlackFlow" && (mode == 30001 || p["blackflow_strategy"] == "baby_animal")
	case "blackflow_start_animals", "blackflow_start_rewards", "blackflow_start_utopia":
		return mode == 30003
	case "collectible_mode_roles", "collectible_mode_core_char_list":
		return mode == 30003 && !prepare
	case "blackflow_start_reward_priority":
		return mode == 30003 && p["blackflow_start_utopia"] == true
	case "collectible_mode_start_list", "start_with_elite_two", "collectible_mode_shopping":
		return mode == 4
	case "only_start_with_elite_two":
		return mode == 4 && p["start_with_elite_two"] == true
	case "collectible_mode_squad":
		return (mode == 4 || mode == 30003) && !prepare
	case "investment_with_more_score":
		return mode == 1
	case "investments_count", "stop_when_investment_full":
		return p["investment_enabled"] != false
	case "refresh_trader_with_dice":
		return theme == "Mizuki"
	case "start_foldartal_list":
		return theme == "Sami" && mode == 4
	case "check_collapsal_paradigms", "use_foldartal", "first_floor_foldartal":
		return theme == "Sami"
	case "expected_collapsal_paradigms", "double_check_collapsal_paradigms":
		enabled, ok := p["check_collapsal_paradigms"].(bool)
		return theme == "Sami" && (enabled || !ok && mode == 5)
	}
	return true
}
