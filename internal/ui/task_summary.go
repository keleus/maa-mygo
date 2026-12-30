package ui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/keleus/maa-mygo/internal/catalog"
)

// Summaries read only the few visible values. The queue must not allocate
// every task's form just to show its row, or apply defaults while browsing.
func paramValue(params map[string]any, key string) string {
	switch v := params[key].(type) {
	case nil:
		return ""
	case []any, []string, []int:
		return catalog.Display(catalog.Field{Type: "strings"}, v)
	default:
		return fmt.Sprint(v)
	}
}

func (d *taskDraft) value(key string) string {
	if p := d.fields[key]; p != nil {
		return p.text()
	}
	return paramValue(d.task.Params, key)
}

func optionName(kind, key string, value func(string) string) string {
	raw := value(key)
	for _, opt := range taskOptions(kind, key, value) {
		if opt.value == raw {
			return opt.name
		}
	}
	return raw
}

func (d *taskDraft) summary() string {
	if d.rawMode.Get() {
		return d.kind.Name + " · JSON"
	}
	var label string
	if d.stages != nil {
		rows := d.stages.rows.Get()
		stage := stageLabel(strings.TrimSpace(rows[0].Get()))
		if d.stages.alternate.Get() && len(rows) > 1 {
			stage += fmt.Sprintf(" 等 %d 关", len(rows))
		}
		label = fightSummary(stage, d.value("times"))
	} else {
		label = taskSummary(d.task.Kind, d.value)
	}
	if days := daySummary(d.days.Get()); days != "每天" && days != "" {
		label = days + " · " + cmp.Or(label, d.kind.Name)
	}
	if label == "" && strings.TrimSpace(d.name.Get()) != "" {
		return d.kind.Name
	}
	return cmp.Or(label, d.kind.Description, d.task.Kind)
}

func fightSummary(stage, times string) string {
	times = strings.TrimSpace(times)
	if times == "" {
		return stage + " · 不限次数"
	}
	if n, err := strconv.ParseInt(times, 10, 32); err != nil || n <= 0 {
		return stage + " · 次数待修正"
	}
	return stage + " · " + times + " 次"
}

// The editor passes live fields, while the execution view passes a read-only
// snapshot. Never read a running task's options back from the current queue.
func taskSummary(kind string, value func(string) string) string {
	toggles := func(options ...choice) string {
		var labels []string
		for _, opt := range options {
			if value(opt.value) == "true" {
				labels = append(labels, opt.name)
			}
		}
		return strings.Join(labels, " · ")
	}
	switch kind {
	case "StartUp":
		if value("start_game_enabled") == "true" {
			return "自动启动并登录"
		}
		return "从登录界面进入游戏"
	case "Fight":
		return fightSummary(stageLabel(value("stage")), value("times"))
	case "Recruit":
		n := value("times")
		if n == "0" {
			return "仅识别标签"
		}
		if n != "" {
			stars := strings.ReplaceAll(value("confirm"), ", ", "、")
			if stars == "" {
				return n + " 次 · 不自动确认"
			}
			return n + " 次 · 自动确认 " + stars + " 星"
		}
	case "Infrast":
		mode := cmp.Or(optionName(kind, "mode", value), "智能排班")
		if value("mode") == "10000" {
			switch {
			case value("filename") == "":
				return "排班表 · 待选文件"
			case value("plan_by_time") == "true":
				return "排班表 · 按时段"
			case value("cycle_plan") == "true":
				return "排班表 · 成功后轮换"
			default:
				n, err := strconv.ParseInt(cmp.Or(value("plan_index"), "0"), 10, 32)
				if err != nil || n < 0 {
					return "排班表 · 待选方案"
				}
				return fmt.Sprintf("排班表 · 固定第 %d 班", n+1)
			}
		}
		return fmt.Sprintf("%s · %d 个设施", mode, len(listValues(value("facility"))))
	case "Mall":
		return cmp.Or(toggles(choice{"visit_friends", "访问好友"}, choice{"shopping", "信用购物"}, choice{"credit_fight", "借助战"}), "未选择收支项目")
	case "Award":
		return cmp.Or(toggles(choice{"award", "每日与每周任务"}, choice{"mail", "邮件"}, choice{"recruit", "免费单抽"}, choice{"orundum", "合成玉"}, choice{"mining", "挖矿"}, choice{"specialaccess", "通行证"}, choice{"signinevent", "签到"}), "未选择奖励")
	case "Roguelike", "Reclamation":
		theme, mode := optionName(kind, "theme", value), optionName(kind, "mode", value)
		if theme != "" && mode != "" {
			return theme + " · " + mode
		}
	case "StrongholdProtocol":
		return optionName(kind, "mode", value)
	case "UserDataUpdate":
		return optionName(kind, "interval", value)
	case "Copilot", "SSSCopilot", "ParadoxCopilot", "VideoRecognition":
		if file := value("filename"); file != "" {
			return filepath.Base(file)
		}
	case "Custom":
		return value("task_names")
	case "SwitchTheme":
		return value("themes")
	}
	return ""
}
