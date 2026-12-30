package ui

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/catalog"
)

// Keep protocol values in the draft. Labels are only used for display, so
// opening a menu never materializes defaults or rewrites imported values.
func (d *taskDraft) fieldOptions(key string) []choice {
	return taskOptions(d.task.Kind, key, d.value)
}

func taskOptions(kind, key string, value func(string) string) []choice {
	numbered := func(start, end int, format string, opts ...choice) []choice {
		for i := start; i <= end; i++ {
			opts = append(opts, choice{strconv.Itoa(i), fmt.Sprintf(format, i)})
		}
		return opts
	}
	switch key {
	case "series":
		return numbered(1, 10, "%d 连战", choice{"-1", "不切换"}, choice{"0", "自动"})
	case "medicine_expire_days":
		return numbered(1, 7, "%d 天内到期", choice{"0", "不使用"})
	case "formation_index":
		return numbered(1, 4, "编队 %d", choice{"0", "当前编队"})
	case "recruit_limit":
		return numbered(1, 4, "%d 个", choice{"0", "不限制"})
	case "extra_tags_mode":
		return []choice{{"0", "不加选"}, {"1", "选满三个"}, {"2", "尽量多选"}}
	case "drones":
		return []choice{{"_NotUse", "不使用"}, {"Money", "龙门币"}, {"SyntheticJade", "合成玉"}, {"CombatRecord", "作战记录"}, {"PureGold", "赤金"}, {"OriginStone", "源石碎片"}, {"Chip", "芯片"}}
	case "support_unit_usage":
		return []choice{{"0", "不使用"}, {"1", "缺人时借用"}, {"2", "指定助战"}, {"3", "随机助战"}}
	case "interval":
		return []choice{{"always", "每次"}, {"daily", "每天"}, {"weekly", "每周"}}
	case "subtype":
		return []choice{{"stage", "指定关卡"}, {"start", "开始作战"}, {"action", "执行动作"}}
	case "increment_mode":
		return []choice{{"0", "连续点击"}, {"1", "长按"}}
	case "target":
		return []choice{{"3", "金色 · 3 胜"}, {"6", "彩色 · 6 胜"}}
	case "theme":
		switch kind {
		case "Reclamation":
			return []choice{{"Tales", "沙洲遗闻"}, {"RelaunchAnchor", "重启锚点"}}
		case "Roguelike":
			return []choice{{"Phantom", "傀影与猩红血钻"}, {"Mizuki", "水月与深蓝之树"}, {"Sami", "探索者的银凇止境"}, {"Sarkaz", "萨卡兹的无终奇语"}, {"JieGarden", "岁的界园志异"}, {"BlackFlow", "黑流树海"}}
		}
	case "mode":
		switch kind {
		case "Infrast":
			return []choice{{"0", "智能排班"}, {"10000", "排班表"}, {"20000", "轮换"}}
		case "StrongholdProtocol":
			return []choice{{"score", "刷分"}, {"badge", "策略角标"}}
		case "Reclamation":
			if value("theme") == "RelaunchAnchor" {
				return []choice{{"16", "RA-1"}, {"32", "RA-15"}, {"48", "RA-4"}}
			}
			return []choice{{"0", "无存档 · 进出关卡"}, {"1", "有存档 · 制造道具"}}
		case "Roguelike":
			names := map[int64]string{0: "刷分与奖励", 1: "投资源石锭", 4: "凹开局", 5: "刷坍缩范式", 6: "月度小队", 7: "深入调查", 10001: "速通第一层", 20001: "寻找常乐节点", 30001: "培育襁褓动物", 30003: "凹开局"}
			var opts []choice
			for _, mode := range catalog.RogueModes(value("theme")) {
				opts = append(opts, choice{strconv.FormatInt(mode, 10), names[mode]})
			}
			return opts
		}
	case "difficulty":
		limit := 18
		switch value("theme") {
		case "", "Phantom", "Sami":
			limit = 15
		case "BlackFlow":
			limit = 16
		}
		return numbered(0, limit, "难度 %d", choice{"-1", "不切换"}, choice{strconv.Itoa(math.MaxInt32), "已解锁最高难度"})
	case "roles", "collectible_mode_roles", "squad", "collectible_mode_squad":
		theme := value("theme")
		names := "先手必胜 稳扎稳打 取长补短 随心所欲"
		if strings.HasSuffix(key, "squad") {
			names = rogueSquads(theme, value("mode"))
		} else if theme == "BlackFlow" || theme == "JieGarden" {
			names += " 灵活部署 坚不可摧"
		}
		var opts []choice
		for _, name := range strings.Fields(names) {
			opts = append(opts, choice{name, name})
		}
		return opts
	case "find_playTime_target":
		return []choice{{"1", "令 · 掷地有声"}, {"2", "黍 · 种因得果"}, {"3", "年 · 三缺一"}}
	case "blackflow_strategy":
		switch value("mode") {
		case "30001":
			return []choice{{"baby_animal", "培育襁褓动物"}}
		case "1":
			return []choice{{"investment", "首层投资"}}
		}
		return []choice{{"ending1", "第一结局"}, {"ending2", "第二结局"}, {"ending3", "第三结局"}, {"burn", "直达第三层"}, {"burn_with_investment", "投资并抵达第三层"}}
	case "blackflow_cultivation_target":
		return []choice{{"swaddled_cat", "猫"}, {"swaddled_dog", "狗"}, {"swaddled_cerberus", "三头犬"}, {"swaddled_feathered_serpent", "羽蛇"}}
	}
	return nil
}

func rogueSquads(theme, mode string) string {
	base := "指挥分队 后勤分队 突击战术分队 堡垒战术分队 远程战术分队 破坏战术分队 "
	if theme != "BlackFlow" {
		base += "高规格分队 "
	}
	switch theme {
	case "Mizuki":
		return base + "集群分队 矛头分队 心胜于物分队 物尽其用分队 以人为本分队 研究分队"
	case "Sami":
		return base + "集群分队 矛头分队 永恒狩猎分队 生活至上分队 科学主义分队 特训分队"
	case "Sarkaz":
		if mode == "1" {
			return base + "集群分队 矛头分队 博闻广记分队 蓝图测绘分队 点刺成锭分队 拟态学者分队"
		}
		return base + "集群分队 矛头分队 魂灵护送分队 博闻广记分队 蓝图测绘分队 因地制宜分队 异想天开分队 点刺成锭分队 拟态学者分队 专业人士分队"
	case "JieGarden":
		return base + "特勤分队 高台突破分队 地面突破分队 游客分队 司岁台分队 天师府分队 花团锦簇分队 棋行险着分队 岁影回音分队 代理人分队 知学分队 商贾分队"
	case "BlackFlow":
		return base + "特勤分队 矛头分队 高台突破分队 地面突破分队 本源研修分队 文明开化分队 开拓者分队 多边贸易分队 地质调查分队 团结阵线分队 踏足遍历分队"
	default:
		return base + "集群分队 矛头分队 研究分队"
	}
}

func (a *desktop) taskSelect(opts *ui.Memo[[]choice], p *parameter) ui.Element {
	values := func() []string {
		var list []string
		switch p.spec.Key {
		case "interval", "theme", "mode", "subtype", "find_playTime_target":
			// These selectors need a concrete value for the chosen task.
		default:
			list = append(list, "")
		}
		for _, opt := range opts.Get() {
			list = append(list, opt.value)
		}
		return list
	}
	name := func(code string) string {
		if code == "" {
			switch p.spec.Key {
			case "interval", "find_playTime_target", "subtype":
				return "请选择"
			case "collectible_mode_squad", "collectible_mode_roles":
				return "沿用开局设置"
			}
			return "默认"
		}
		for _, opt := range opts.Get() {
			if opt.value == code {
				return opt.name
			}
		}
		return code
	}
	return ui.SelectNamed(p.value, values, name).Style(input, s.MinWidth(0)).Disabled(a.editorLocked)
}

func (a *desktop) numberField(p *parameter, fight bool) ui.Element {
	minimum, maximum := 0, math.MaxInt32
	placeholder := ""
	switch p.spec.Key {
	case "times":
		if fight {
			minimum, placeholder = 1, "不限"
		}
	case "loop_times":
		minimum, maximum = 1, 9999
	case "runs", "starts_count":
		minimum = 1
	case "blackflow_start_rewards":
		maximum = 4095
	case "medicine", "stone":
		placeholder = "0"
	}
	next := func(delta int) (int, bool) {
		raw := strings.TrimSpace(p.text())
		n, err := strconv.ParseInt(raw, 10, 32)
		if raw == "" {
			return max(1, minimum), delta > 0
		}
		value := int(n) + delta
		return value, err == nil && value >= minimum && value <= maximum
	}
	step := func(delta int, name, symbol string) {
		ui.Button(symbol).Label(name+p.spec.Title).Style(control, s.Width(32), s.Padding(0), s.FontSize(16)).
			Disabled(func() bool { _, ok := next(delta); return a.editorLocked() || !ok }).
			OnClick(func() {
				if n, ok := next(delta); ok {
					p.value.Set(strconv.Itoa(n))
				}
			})
	}
	var field ui.Element
	ui.Row().Style(s.Gap(5)).Children(func() {
		step(-1, "减少", "−")
		field = a.textField(p.value).Placeholder(placeholder).Style(input, flex, s.Basis(0))
		step(1, "增加", "＋")
	})
	return field
}

func (a *desktop) stars(p *parameter) ui.Element {
	row := ui.Row().Style(s.Gap(6), s.Wrap(true))
	row.Children(func() {
		for n := 1; n <= 6; n++ {
			value := strconv.Itoa(n)
			on := func() bool { return slices.Contains(strings.Split(p.text(), ", "), value) }
			ui.Button(value+" ★").Label(p.spec.Title+" "+value+" 星").Checked(on).
				Style(smallButton, s.Checked(s.Background(soft), s.TextColor(ink), s.BorderColor(ink))).
				Disabled(a.editorLocked).OnClick(func() {
				var stars []string
				if p.value.Peek() != "" {
					stars = strings.Split(p.value.Peek(), ", ")
				}
				if on() {
					stars = slices.DeleteFunc(stars, func(s string) bool { return s == value })
				} else {
					stars = append(stars, value)
					slices.Sort(stars)
				}
				p.value.Set(strings.Join(stars, ", "))
			})
		}
	})
	return row
}
