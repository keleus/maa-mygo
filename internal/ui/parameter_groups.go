package ui

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/plan"
)

// Keep the catalog as the source of labels, types and validation. A newly
// added field is visible in the first tab until it gets a more specific home.
type parameterGroup struct{ name, keys string }

var parameterGroups = map[string][]parameterGroup{
	"Recruit": {
		{"招募", "times recruit_limit select confirm refresh force_refresh level3_recruitment_permit_reserve expedite expedite_times"},
		{"标签", "extra_tags_mode preserve_enabled preserve_tags prefer_enabled first_tags"},
		{"时长", "set_time recruitment_time"},
		{"汇报", "report_to_penguin penguin_id report_to_yituliu yituliu_id"},
	},
	"Mall": {
		{"信用收支", "visit_friends visit_friends_once credit_fight credit_fight_once formation_index shopping only_buy_discount reserve_max_credit force_shopping_if_credit_full"},
		{"购物清单", "buy_first blacklist"},
	},
	"Roguelike": {
		{"探索", "theme mode starts_count recover_frozen_game difficulty stop_at_final_boss stop_at_max_level start_with_seed"},
		{"开局", "blackflow_flight squad roles core_char core_char_list use_support use_nonfriend_support"},
		{"策略", "investment_enabled investments_count stop_when_investment_full investment_with_more_score start_with_elite_two only_start_with_elite_two refresh_trader_with_dice first_floor_foldartal start_foldartal_list collectible_mode_start_list use_foldartal check_collapsal_paradigms double_check_collapsal_paradigms expected_collapsal_paradigms monthly_squad_auto_iterate monthly_squad_check_comms deep_exploration_auto_iterate collectible_mode_shopping blackflow_strategy blackflow_cultivation_target blackflow_start_animals blackflow_start_rewards blackflow_start_utopia blackflow_start_reward_priority find_playTime_target"},
		{"准备局", "blackflow_prep_flight collectible_mode_squad collectible_mode_roles collectible_mode_core_char_list"},
	},
	"Copilot": {
		{"作业", "filename copilot_list loop_times use_sanity_potion"},
		{"编队", "formation assist_operbox use_imported_roster formation_index user_additional add_trust ignore_requirements support_unit_usage support_unit_name"},
	},
	"Stock": {
		{"库存目标", "plans"},
		{"补货策略", "update_depot first_only sort count_dual skip_events skip_resource"},
		{"理智", "medicine medicine_expire_days extend_medicine series"},
	},
}

func parameterTab(kind, key string) int {
	if kind == "Fight" && !slices.Contains(fightKeys, key) {
		return 1
	}
	for i, group := range parameterGroups[kind] {
		if slices.Contains(strings.Fields(group.keys), key) {
			return i
		}
	}
	return 0
}

// Use the execution planner's own conditions. Changing a theme or a mode can
// hide a field, but never deletes an imported value or resets a different tab.
func (d *taskDraft) activeParameters() func(string) bool {
	f := d.fields
	flag := func(k string) bool { return f[k].flag.Get() }
	if d.task.Kind == "Roguelike" {
		active := map[string]any{"theme": f["theme"].text(), "blackflow_strategy": f["blackflow_strategy"].text()}
		active["mode"], _ = strconv.Atoi(f["mode"].text())
		for _, k := range []string{"blackflow_flight", "blackflow_prep_flight", "blackflow_start_utopia", "start_with_elite_two", "investment_enabled", "check_collapsal_paradigms"} {
			if f[k].text() != "" {
				active[k] = flag(k)
			}
		}
		return func(key string) bool { return plan.RogueFieldActive(active, key) }
	}
	return func(key string) bool {
		switch d.task.Kind {
		case "Recruit":
			recognize := strings.TrimSpace(f["times"].text()) == "0"
			switch key {
			case "recruit_limit", "confirm", "refresh", "expedite", "set_time", "level3_recruitment_permit_reserve":
				return !recognize
			case "force_refresh":
				return !recognize && flag("refresh")
			case "expedite_times":
				return !recognize && flag("expedite")
			case "preserve_tags":
				return flag("preserve_enabled")
			case "first_tags":
				return flag("prefer_enabled")
			case "recruitment_time":
				return !recognize && flag("set_time")
			case "penguin_id":
				return flag("report_to_penguin")
			case "yituliu_id":
				return flag("report_to_yituliu")
			}
		case "Mall":
			switch key {
			case "visit_friends_once":
				return flag("visit_friends")
			case "credit_fight_once", "formation_index":
				return flag("credit_fight")
			case "only_buy_discount", "reserve_max_credit", "force_shopping_if_credit_full":
				return flag("shopping")
			}
		case "Copilot":
			switch key {
			case "support_unit_name":
				return flag("formation") && f["support_unit_usage"].text() == "2"
			case "use_imported_roster":
				return flag("formation") && flag("assist_operbox")
			case "assist_operbox", "formation_index", "user_additional", "add_trust", "ignore_requirements", "support_unit_usage":
				return flag("formation")
			}
		}
		return true
	}
}

func (a *desktop) groupedParameters(d *taskDraft, groups []parameterGroup) {
	labels := make([]string, len(groups))
	for i, g := range groups {
		labels[i] = g.name
	}
	searching, query := ui.NewSignal(false), ui.NewSignal("")
	ui.Watch(d.reveal.Get, func(p, _ *parameter) {
		if p != nil {
			query.Set("")
			searching.Set(false)
		}
	})
	ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.Show(searching, func() {
			ui.SearchField(query).Placeholder("在所有分组中搜索参数").Label("搜索参数").AutoFocus().Style(searchInput, flex)
			ui.Button("返回分组").Style(smallButton).OnClick(func() { query.Set(""); searching.Set(false) })
		}, func() {
			ui.Column().Style(flex).Children(func() { taskTabs(d.tab, d.kind.Name+"设置", labels...) })
			iconButton("搜索全部参数", magnify, func() { searching.Set(true) })
		})
	})
	filtered := ui.NewMemoFunc(func() []*parameter {
		all, tab, needle := searching.Get(), d.tab.Get(), strings.ToLower(strings.TrimSpace(query.Get()))
		active := d.activeParameters()
		var result []*parameter
		for _, field := range d.other {
			spec := field.spec
			if all {
				if !strings.Contains(strings.ToLower(spec.Title+" "+spec.Key), needle) {
					continue
				}
			} else if parameterTab(d.task.Kind, spec.Key) != tab || !active(spec.Key) && !field.needsCorrection() {
				continue
			}
			result = append(result, field)
		}
		return result
	}, slices.Equal)
	ui.Show(func() bool { return !searching.Get() }, func() {
		switch d.task.Kind {
		case "Recruit":
			ui.Show(func() bool { return d.fields["times"].text() == "0" && d.tab.Get() == 0 }, func() {
				ui.Text("招募次数为 0 时只识别标签。增加次数后可设置自动确认和刷新。").Style(muted, s.TextColor(ink))
			})
		case "Mall":
			ui.Show(func() bool { return d.tab.Get() == 1 && !d.fields["shopping"].flag.Get() }, func() {
				ui.Text("购物已关闭，清单会保留。可在「信用收支」开启购物。").Style(muted)
			})
		}
	})
	ui.Show(func() bool { return len(filtered.Get()) == 0 }, func() {
		ui.Text(func() string {
			if searching.Get() {
				return "没有匹配的参数"
			}
			if d.task.Kind == "Recruit" {
				return "当前仅识别标签。增加招募次数后可设置时长。"
			}
			return "当前主题或模式没有这组设置。"
		}).Style(muted)
	})
	ui.For(filtered, func(p *parameter) string { return p.spec.Key }, func(p *parameter) {
		a.parameterControl(d, p)
	})
}
