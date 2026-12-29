package transfer

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
)

type windowsSummary struct {
	profiles       []model.Profile
	selected       int
	skipped        int
	needsReview    int
	scripts        int
	pendingScripts int
	skippedScripts int
}

func importWindows(root map[string]any, local localEntry) (windowsSummary, error) {
	configs, ok := root["Configurations"].(map[string]any)
	if !ok || configs == nil {
		return windowsSummary{}, errors.New("Windows 配置缺少 Configurations")
	}
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	slices.Sort(names)

	active, hasActive := asString(root["Current"])
	timersObj := root["Timers"]
	timersList := asSlice(getField(timersObj, "List"))
	customConfig := isTrue(getField(timersObj, "CustomConfig"))

	var out windowsSummary
	for _, name := range names {
		if hasActive && active == name {
			out.selected = len(out.profiles)
		}
		config := configs[name]
		p, err := fromWindows(name, config, &out.skipped, &out.needsReview)
		if err != nil {
			return windowsSummary{}, fmt.Errorf("导入配置 %s: %w", name, err)
		}
		book, err := importWindowsCopilot(getField(config, "Copilot"), &out.skippedScripts, local)
		if err != nil {
			return windowsSummary{}, fmt.Errorf("导入「%s」的自动战斗设置: %w", name, err)
		}
		p.Copilot = book
		out.scripts += len(p.Copilot.Items)
		if p.Copilot.Single != nil {
			out.scripts++
		}
		for _, item := range p.Copilot.Items {
			if item.WindowsID != nil && !strings.HasPrefix(item.Filename, "local://") {
				out.pendingScripts++
			}
		}
		for _, t := range timersList {
			target, ok := active, hasActive
			if customConfig {
				if cfg, exists := asString(getField(t, "Config")); exists && cfg != "" {
					target, ok = cfg, true
				}
			}
			if !ok || target != name {
				continue
			}
			hour, ok := asUint64(getField(t, "Hour"))
			if !ok || hour >= 24 {
				return windowsSummary{}, errors.New("定时小时无效")
			}
			minute, ok := asUint64(getField(t, "Minute"))
			if !ok || minute >= 60 {
				return windowsSummary{}, errors.New("定时分钟无效")
			}
			p.Timers = append(p.Timers, model.NewTimer(fmt.Sprintf("%02d:%02d", hour, minute)))
		}
		out.profiles = append(out.profiles, p)
	}
	return out, nil
}

var weekdays = [7]string{
	"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday",
}

func fromWindows(name string, source any, skipped, review *int) (model.Profile, error) {
	p := model.BlankProfile(name)
	gui := getField(source, "Gui")
	game := getField(gui, "RuntimeSettings")
	conn := getField(gui, "ConnectSettings")

	client := asStringOr(getField(game, "ClientType"), "Official")
	switch client {
	case "EN", "YoStarEN":
		p.Device["client"] = "YoStarEN"
	case "JP", "YoStarJP":
		p.Device["client"] = "YoStarJP"
	case "KR", "YoStarKR":
		p.Device["client"] = "YoStarKR"
	case "Txwy", "txwy":
		p.Device["client"] = "txwy"
	case "Bilibili":
		p.Device["client"] = "Bilibili"
	case "Official":
		p.Device["client"] = "Official"
	default:
		return model.Profile{}, fmt.Errorf("未识别的区服 %s", client)
	}
	p.Device["pause"] = isTrue(getField(game, "DeployWithPause"))
	p.Device["lite"] = isTrue(getField(conn, "EnableAdbLite"))
	if isTrue(getField(game, "EnableRunDurationLimit")) {
		limit, ok := asUint64(getField(game, "RunDurationLimitMinutes"))
		if !ok || limit < 1 || limit > 10080 {
			return model.Profile{}, errors.New("执行时限无效")
		}
		p.RunLimitMinutes = uint32(limit)
	}
	if addr, ok := asString(getField(conn, "Address")); ok && addr != "" {
		p.Device["address"] = addr
	}
	switch strings.ToLower(asStringOr(getField(conn, "TouchMode"), "")) {
	case "minitouch":
		p.Device["touch"] = "minitouch"
	case "adb":
		p.Device["touch"] = "adb"
	case "maafwadb":
		p.Device["touch"] = "MaaFwAdb"
	default:
		p.Device["touch"] = "maatouch"
	}

	queue, ok := getField(source, "TaskQueue").([]any)
	if !ok {
		return model.Profile{}, errors.New("缺少 TaskQueue")
	}
	for _, v := range queue {
		task, ok := convertTask(v, game)
		if !ok {
			*skipped++
			continue
		}
		task.Name = strings.TrimSpace(asStringOr(getField(v, "Name"), ""))
		task.Enabled = task.Enabled && !isFalse(getField(v, "IsEnable"))
		if isTrue(getField(v, "UseWeeklySchedule")) {
			ws := getField(v, "WeeklySchedule")
			for i, day := range weekdays {
				b, ok := getField(ws, day).(bool)
				if !ok {
					return model.Profile{}, errors.New("周计划中的星期无效")
				}
				task.Days[i] = b
			}
			if !slices.Contains(task.Days[:], true) {
				task.Enabled = false
				task.Days = [7]bool{true, true, true, true, true, true, true}
			}
		}
		if catalog.Validate(task.Kind, task.Params) != nil || task.Kind == "SingleStep" {
			task.Enabled = false
		}
		if !isFalse(getField(v, "IsEnable")) && !task.Enabled {
			*review++
		}
		p.Tasks = append(p.Tasks, task)
	}
	return p, nil
}

func importWindowsCopilot(data any, missing *int, local localEntry) (model.Book, error) {
	book := model.Book{Items: []model.Entry{}, Options: map[string]any{}}
	if data == nil {
		return book, nil
	}
	obj, ok := data.(map[string]any)
	if !ok {
		return model.Book{}, errors.New("Windows 自动战斗配置格式错误")
	}
	get := func(m any, current, legacy string) any {
		if v, ok := getFieldOK(m, current); ok {
			return v
		}
		return getField(m, legacy)
	}

	index := uint64(1)
	if v, ok := asUint64(get(obj, "SelectFormation", "select_formation")); ok && v >= 1 && v <= 4 {
		index = v
	}
	useIndex := isTrue(get(obj, "UseFormation", "use_formation"))
	mode := get(obj, "SupportMode", "support_mode")
	supportUsage := int64(0)
	if n, ok := asInt64(mode); ok && n == 3 || mode == "Random" {
		supportUsage = 3
	} else if n, ok := asInt64(mode); ok && n == 1 || mode == "WhenNeeded" {
		supportUsage = 1
	}
	book.Options["support_unit_usage"] = supportUsage
	if useIndex {
		book.Options["formation_index"] = int64(index)
	} else {
		book.Options["formation_index"] = int64(0)
	}
	loopTimes := uint64(1)
	if n, ok := asUint64(get(obj, "LoopTimes", "loop_times")); ok && n >= 1 && n <= 9999 {
		loopTimes = n
	}
	book.Options["loop_times"] = int64(loopTimes)

	extra := []any{}
	for _, op := range asSlice(get(obj, "UserAdditional", "user_additional")) {
		name, ok := asString(get(op, "Name", "name"))
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		skill, _ := asInt64(get(op, "Skill", "skill"))
		skill = min(max(skill, 0), 3)
		row := map[string]any{"name": name, "skill": skill}
		if mod, ok := asInt64(get(op, "Module", "module")); ok && mod >= -1 && mod <= 5 {
			row["module"] = mod
		}
		extra = append(extra, row)
	}
	if len(extra) > 0 {
		book.Options["user_additional"] = extra
		book.SkipAdditional = !isTrue(get(obj, "EnableUserAdditional", "enable_user_additional"))
	}
	book.Options["formation"] = false

	rawItems := get(obj, "TaskList", "task_list")
	if rawItems != nil {
		if _, ok := rawItems.([]any); !ok {
			return model.Book{}, errors.New("Windows 作业列表格式错误")
		}
	}
	items := asSlice(rawItems)
	if len(items) > 200 {
		return model.Book{}, errors.New("Windows 作业列表超过 200 项")
	}
	for _, item := range items {
		path := asStringOr(get(item, "FilePath", "file_path"), "")
		id, hasID := asUint64(get(item, "CopilotId", "copilot_id"))
		var row model.Entry
		var copied bool
		if local != nil {
			var err error
			row, copied, err = local(path)
			if err != nil {
				return model.Book{}, err
			}
		}
		if hasID && id > 0 && id <= math.MaxUint32 {
			wid := uint32(id)
			row.WindowsID = &wid
		} else if !copied {
			*missing++
			continue
		}
		name := strings.TrimSpace(asStringOr(get(item, "Name", "name"), ""))
		if !copied {
			row.Kind = "Normal"
			base := path
			if idx := strings.LastIndexAny(path, `/\`); idx >= 0 {
				base = path[idx+1:]
			}
			if strings.HasPrefix(base, "mem_") || strings.HasPrefix(name, "mem_") {
				row.Kind = "Paradox"
			}
			row.Filename = fmt.Sprintf("maa://%d", id)
			row.Title = fmt.Sprintf("作业 #%d · 等待下载", id)
		}
		if name != "" {
			row.Stage = name
		}
		row.Checked = !isFalse(get(item, "IsChecked", "is_checked"))
		if row.Kind == "Normal" {
			row.IsRaid = isTrue(get(item, "IsRaid", "is_raid"))
			if isTrue(get(item, "IsNavNameOverride", "is_nav_name_override")) {
				if err := catalog.ValidateNavigation(name); err != nil {
					return model.Book{}, err
				}
				row.NavNameOverride = name
			}
		}
		book.Items = append(book.Items, row)
	}
	book.Multi = len(book.Items) > 0
	return book, nil
}

func convertTask(v, game any) (model.Task, bool) {
	raw, ok := asString(getField(v, "$type"))
	if !ok {
		raw, ok = asString(getField(v, "TaskType"))
	}
	if !ok {
		return model.Task{}, false
	}
	kind := strings.TrimSuffix(raw, "Task")
	if kind == "DepotMaintain" {
		kind = "Stock"
	} else if _, known := catalog.Lookup(kind); !known {
		return model.Task{}, false
	}

	task := model.NewTask(kind)
	p := task.Params
	var stages []string
	for _, s := range asSlice(getField(v, "StagePlan")) {
		if str, ok := asString(s); ok {
			stages = append(stages, str)
		}
	}
	stage := ""
	if len(stages) > 0 {
		stage = stages[0]
	}

	switch kind {
	case "StartUp":
		p["start_game_enabled"] = isTrue(getField(game, "StartGame"))
		if isTrue(getField(v, "AccountSwitchEnabled")) {
			copyFields(p, v, [][2]string{{"AccountName", "account_name"}})
		}
	case "Fight":
		if isTrue(getField(v, "UseCustomAnnihilation")) && stage == "Annihilation" {
			if s, ok := asString(getField(v, "AnnihilationStage")); ok && s != "" {
				p["stage"] = s
			} else {
				p["stage"] = stage
			}
		} else {
			p["stage"] = stage
		}
		p["inventory_target"] = isTrue(getField(v, "IsInventoryTarget")) && isTrue(getField(v, "EnableTargetDrop"))
		p["extend_medicine"] = isTrue(getField(v, "UseExpireMedicineForActivity"))
		if isTrue(getField(v, "UseOptionalStage")) {
			backups := []any{}
			for _, s := range stages[min(1, len(stages)):] {
				// Empty is an explicit Current/Last choice in the stage plan.
				backups = append(backups, s)
			}
			p["backup_stages"] = backups
		}
		if isTrue(getField(v, "EnableTimesLimit")) {
			p["times"] = cloneJSON(getField(v, "TimesLimit"))
		} else {
			delete(p, "times")
		}
		if isTrue(getField(v, "UseMedicine")) {
			p["medicine"] = cloneJSON(getField(v, "MedicineCount"))
		}
		if isTrue(getField(v, "UseExpiringMedicine")) {
			days, ok := asInt64(getField(v, "MedicineExpireDays"))
			if !ok {
				days = 2
			}
			p["medicine_expire_days"] = days
		}
		if isTrue(getField(v, "EnableTargetDrop")) {
			dropID, ok := asString(getField(v, "DropId"))
			if !ok {
				return model.Task{}, false
			}
			p["drops"] = map[string]any{dropID: cloneJSON(getField(v, "DropCount"))}
		}
		copyFields(p, v, [][2]string{{"Series", "series"}, {"IsDrGrandet", "DrGrandet"}})
		if isTrue(getField(v, "UseStone")) {
			task.Enabled = false
		}
	case "Stock":
		planList, ok := getField(v, "PlanList").([]any)
		if !ok {
			return model.Task{}, false
		}
		plans := make([]any, 0, len(planList))
		disable := false
		for _, a := range planList {
			row := map[string]any{
				"item":   cloneJSON(getField(a, "DropId")),
				"target": cloneJSON(getField(a, "DropCount")),
				"stage":  cloneJSON(getField(a, "Stage")),
			}
			if isTrue(getField(a, "UseMedicine")) && !isFalse(getField(v, "UseMedicine")) {
				mc, _ := asUint64(getField(a, "MedicineCount"))
				row["medicine"] = mc
			}
			plans = append(plans, row)
			if isTrue(getField(a, "UseStone")) || isTrue(getField(a, "UseMedicine")) {
				disable = true
			}
		}
		p["plans"] = plans
		if isTrue(getField(v, "UseAutoSeries")) {
			p["series"] = int64(0)
		} else {
			p["series"] = int64(1)
		}
		if isTrue(getField(v, "UseExpiringMedicine")) {
			p["medicine_expire_days"] = int64(2)
		}
		copyFields(p, v, [][2]string{
			{"SortByProgress", "sort"},
			{"OnlyFirstInsufficientPlan", "first_only"},
			{"CountDualChipAsChipPack", "count_dual"},
			{"SkipDuringActivity", "skip_events"},
			{"SkipDuringResourceCollection", "skip_resource"},
			{"UpdateDepot", "update_depot"},
			{"UseExpireMedicineForActivity", "extend_medicine"},
		})
		if disable {
			task.Enabled = false
		}
	case "Award":
		copyFields(p, v, [][2]string{
			{"Award", "award"},
			{"Mail", "mail"},
			{"FreeGacha", "recruit"},
			{"Orundum", "orundum"},
			{"Mining", "mining"},
			{"SpecialAccess", "specialaccess"},
			{"SignInEvent", "signinevent"},
		})
	case "Recruit":
		copyFields(p, v, [][2]string{
			{"MaxTimes", "times"},
			{"RefreshLevel3", "refresh"},
			{"ForceRefresh", "force_refresh"},
			{"UseExpedited", "expedite"},
			{"MaxTimes", "expedite_times"},
			{"ExtraTagMode", "extra_tags_mode"},
		})
		confirm := []any{}
		selected := []any{}
		for level := 3; level <= 6; level++ {
			chosen := level <= 4
			if b, ok := getField(v, fmt.Sprintf("Level%dChoose", level)).(bool); ok {
				chosen = b
			}
			if chosen {
				confirm = append(confirm, int64(level))
				if level > 3 {
					selected = append(selected, int64(level))
				}
			}
		}
		p["select"] = selected
		p["confirm"] = confirm
		t3, ok := asInt64(getField(v, "Level3Time"))
		if !ok {
			t3 = 540
		}
		t4, ok := asInt64(getField(v, "Level4Time"))
		if !ok {
			t4 = 540
		}
		p["recruitment_time"] = map[string]any{"3": t3, "4": t4}
		if isTrue(getField(v, "Level3RecruitmentPermitReserveEnabled")) {
			copyFields(p, v, [][2]string{{"Level3RecruitmentPermitReserve", "level3_recruitment_permit_reserve"}})
		}
		copyFields(p, v, [][2]string{
			{"PreferTagEnabled", "prefer_enabled"},
			{"PreserveTagEnabled", "preserve_enabled"},
		})
		if isTrue(getField(v, "PreferTagEnabled")) {
			copyFields(p, v, [][2]string{{"Level3PreferTags", "first_tags"}})
		}
		if isTrue(getField(v, "PreserveTagEnabled")) {
			copyFields(p, v, [][2]string{{"PreserveTagList", "preserve_tags"}})
		} else {
			p["preserve_tags"] = []any{}
		}
	case "Infrast":
		copyFields(p, v, [][2]string{
			{"UsesOfDrones", "drones"},
			{"DormTrustEnabled", "dorm_trust_enabled"},
			{"OriginiumShardAutoReplenishment", "replenish"},
			{"DormFilterNotStationed", "dorm_notstationed_enabled"},
			{"ReceptionMessageBoard", "reception_message_board"},
			{"ReceptionClueExchange", "reception_clue_exchange"},
			{"SendClue", "reception_send_clue"},
			{"ContinueTraining", "continue_training"},
			{"FiammettaRecoveryEnabled", "fiammetta_recovery_enabled"},
			{"UsePinusSylvestris", "use_pinus_sylvestris"},
			{"UsePerceptionInformation", "use_perception_information"},
			{"UseWorldlyPlight", "use_worldly_plight"},
			{"UseAbyssalHunter", "use_abyssal_hunter"},
		})
		th, ok := asFloat64(getField(v, "DormThreshold"))
		if !ok {
			th = 30
		}
		p["threshold"] = th / 100
		if rooms, ok := getField(v, "RoomList").([]any); ok {
			fac := []any{}
			for _, r := range rooms {
				if !isFalse(getField(r, "IsEnabled")) {
					if room, ok := asString(getField(r, "Room")); ok {
						fac = append(fac, room)
					}
				}
			}
			p["facility"] = fac
		}
		targets := []any{}
		for i := 1; i <= 3; i++ {
			if s, ok := asString(getField(v, fmt.Sprintf("FiammettaTarget%d", i))); ok && s != "" {
				targets = append(targets, s)
			}
		}
		p["fiammetta_targets"] = targets
		switch asStringOr(getField(v, "Mode"), "") {
		case "Rotation":
			p["mode"] = int64(20000)
		case "Custom":
			p["mode"] = int64(10000)
			planIdx, _ := asUint64(getField(v, "PlanSelect"))
			p["plan_index"] = planIdx
			if file, ok := asString(getField(v, "CustomFileType")); ok && strings.HasSuffix(file, ".json") && !strings.ContainsAny(file, `/\`) {
				p["filename"] = "builtin://" + file
			}
			task.Enabled = false
		}
	case "Mall":
		copyFields(p, v, [][2]string{
			{"Shopping", "shopping"},
			{"VisitFriends", "visit_friends"},
			{"VisitFriendsOnceADay", "visit_friends_once"},
			{"CreditFightOnceADay", "credit_fight_once"},
			{"CreditFight", "credit_fight"},
			{"CreditFightFormation", "formation_index"},
			{"ShoppingIgnoreBlackListWhenFull", "force_shopping_if_credit_full"},
			{"OnlyBuyDiscount", "only_buy_discount"},
			{"ReserveMaxCredit", "reserve_max_credit"},
		})
		for _, pair := range [][2]string{{"FirstList", "buy_first"}, {"BlackList", "blacklist"}} {
			if list, ok := asString(getField(v, pair[0])); ok {
				p[pair[1]] = splitStrings(list, ";；")
			}
		}
	case "UserDataUpdate":
		copyFields(p, v, [][2]string{
			{"UpdateOperBox", "operators"},
			{"UpdateDepot", "depot"},
		})
		switch asStringOr(getField(v, "TriggerInterval"), "") {
		case "Daily":
			p["interval"] = "daily"
		case "Weekly":
			p["interval"] = "weekly"
		default:
			p["interval"] = "always"
		}
	case "Roguelike":
		copyFields(p, v, [][2]string{
			{"Theme", "theme"},
			{"Squad", "squad"},
			{"Roles", "roles"},
			{"StartCount", "starts_count"},
			{"Investment", "investment_enabled"},
			{"InvestCount", "investments_count"},
			{"InvestWithMoreScore", "investment_with_more_score"},
			{"CollectibleShopping", "collectible_mode_shopping"},
			{"SquadCollectible", "collectible_mode_squad"},
			{"StartWithEliteTwo", "start_with_elite_two"},
			{"StartWithEliteTwoOnly", "only_start_with_elite_two"},
			{"MonthlySquadAutoIterate", "monthly_squad_auto_iterate"},
			{"MonthlySquadCheckComms", "monthly_squad_check_comms"},
			{"DeepExplorationAutoIterate", "deep_exploration_auto_iterate"},
			{"UseSupportNonFriend", "use_nonfriend_support"},
			{"RefreshTraderWithDice", "refresh_trader_with_dice"},
			{"StopWhenDepositFull", "stop_when_investment_full"},
			{"StopAtFinalBoss", "stop_at_final_boss"},
			{"StopWhenLevelMax", "stop_at_max_level"},
		})
		if d, ok := asInt64(getField(v, "Difficulty")); ok && d >= -1 && d <= math.MaxInt32 {
			p["difficulty"] = d
		}
		modeStr, hasMode := asString(getField(v, "Mode"))
		mode := int64(0)
		if hasMode {
			switch modeStr {
			case "Exp":
				mode = 0
			case "Investment":
				mode = 1
			case "Collectible":
				mode = 4
			case "CLP_PDS":
				mode = 5
			case "Squad":
				mode = 6
			case "Exploration":
				mode = 7
			case "FindPlaytime":
				mode = 20001
			case "BlackFlowBabyAnimal":
				mode = 30001
			case "BlackFlowStartRun":
				mode = 30003
			default:
				task.Enabled = false
			}
		}
		p["mode"] = mode
		importRogue(v, p)
		if isTrue(getField(v, "StartWithSeed")) {
			copyFields(p, v, [][2]string{{"Seed", "start_with_seed"}})
		}
	case "SwitchTheme":
		copyFields(p, v, [][2]string{{"Themes", "themes"}})
	case "Custom":
		s, ok := asString(getField(v, "CustomTaskName"))
		if !ok {
			return model.Task{}, false
		}
		p["task_names"] = splitStrings(s, ",，")
		task.Enabled = false
	case "OperProgress":
		rawPlans, ok := getField(v, "Plans").([]any)
		if !ok {
			return model.Task{}, false
		}
		plans := make([]any, 0, len(rawPlans))
		for _, a := range rawPlans {
			plan := map[string]any{"name": cloneJSON(getField(a, "Name"))}
			copyFields(plan, a, [][2]string{
				{"Role", "role"},
				{"Elite", "elite"},
				{"SkillLevel", "skill_level"},
				{"SkillMastery", "skill_mastery"},
			})
			for k, val := range plan {
				switch k {
				case "elite", "skill_level":
					if n, ok := asInt64(val); !ok || n <= 0 {
						delete(plan, k)
					}
				case "role":
					if val == nil || val == "Unknown" || val == "" {
						delete(plan, k)
					}
				}
			}
			plans = append(plans, plan)
		}
		p["plans"] = plans
		task.Enabled = false
	}
	return task, true
}

var blackflowItems = []string{
	"UnnumberedItem", "SurveyAdvance", "SpaceLease", "RegressionCompensation",
	"ForestRide", "NestParasitism", "Pegasus", "Hippogriff",
	"Dragon", "Hydra", "BaiZe", "GoldenCrow",
}

var blackflowRewards = []string{
	"unnumbered_item", "survey_advance", "space_lease", "regression_compensation",
	"forest_ride", "nest_parasitism", "pegasus", "hippogriff",
	"dragon", "hydra", "bai_ze", "golden_crow",
}

func importRogue(v any, p map[string]any) {
	limit := 1
	if isTrue(getField(v, "UseAdditionalStartingOpers")) {
		limit = 3
	}
	opers := []any{}
	for _, a := range asSlice(getField(v, "StartingOpers")) {
		name, ok := asString(getField(a, "Name"))
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		opers = append(opers, map[string]any{
			"name":        name,
			"use_support": isTrue(getField(a, "UseSupport")),
		})
		if len(opers) == limit {
			break
		}
	}
	if len(opers) > 0 {
		p["core_char_list"] = opers
	}
	for _, rule := range []struct {
		from, to string
		enabled  bool
	}{
		{"ExpectedCollapsalParadigms", "expected_collapsal_paradigms", true},
		{"SamiNewSquad2StartingFoldartals", "start_foldartal_list", isTrue(getField(v, "SamiNewSquad2StartingFoldartal"))},
	} {
		if rule.enabled {
			if s, ok := asString(getField(v, rule.from)); ok && s != "" {
				p[rule.to] = splitStrings(s, ",，;；|")
			}
		}
	}
	if isTrue(getField(v, "SamiFirstFloorFoldartal")) {
		copyFields(p, v, [][2]string{{"SamiFirstFloorFoldartals", "first_floor_foldartal"}})
	}
	if raw := getField(v, "CollectibleStartAwards"); raw != nil {
		mask := parseFlags(raw, []string{
			"HotWater", "Shield", "Ingot", "Hope", "Random", "Key", "Dice", "Idea", "Ticket",
		})
		keys := []string{"hot_water", "shield", "ingot", "hope", "random", "key", "dice", "ideas", "ticket"}
		theme := asStringOr(p["theme"], "")
		for i, key := range keys {
			if mask&(1<<i) != 0 && rewardApplies(key, theme) {
				m, ok := p["collectible_mode_start_list"].(map[string]any)
				if !ok || m == nil {
					m = map[string]any{}
					p["collectible_mode_start_list"] = m
				}
				m[key] = true
			}
		}
	}
	mode, _ := asInt64(p["mode"])
	if mode == 20001 {
		target := int64(1)
		switch asStringOr(getField(v, "FindPlaytimeTarget"), "") {
		case "Shu":
			target = 2
		case "Nian":
			target = 3
		}
		p["find_playTime_target"] = target
	}
	copyFields(p, v, [][2]string{
		{"BlackFlowFastFlight", "blackflow_flight"},
		{"BlackFlowStartRunFastFlight", "blackflow_prep_flight"},
	})
	if p["theme"] != "BlackFlow" {
		return
	}
	animal := func(val any) (string, bool) {
		switch asStringOr(val, "") {
		case "Cat":
			return "swaddled_cat", true
		case "Dog":
			return "swaddled_dog", true
		case "Cerberus":
			return "swaddled_cerberus", true
		case "FeatheredSerpent":
			return "swaddled_feathered_serpent", true
		default:
			return "", false
		}
	}
	switch mode {
	case 30003:
		animals := []any{}
		for _, k := range []string{"BlackFlowStartAnimal1", "BlackFlowStartAnimal2"} {
			if a, ok := animal(getField(v, k)); ok {
				animals = append(animals, a)
			}
		}
		p["blackflow_start_animals"] = animals
		p["blackflow_start_rewards"] = parseFlags(getField(v, "BlackFlowStartRewards"), blackflowItems) & 4095
		p["blackflow_start_utopia"] = isTrue(getField(v, "BlackFlowStartUtopia"))
		priority := []any{}
		for _, a := range asSlice(getField(v, "BlackFlowStartRewardPriority")) {
			if s, ok := asString(a); ok {
				if idx := slices.Index(blackflowItems, s); idx >= 0 && !slices.Contains(priority, any(blackflowRewards[idx])) {
					priority = append(priority, blackflowRewards[idx])
				}
			}
		}
		if len(priority) == 0 {
			for _, r := range blackflowRewards {
				priority = append(priority, r)
			}
		}
		p["blackflow_start_reward_priority"] = priority
	case 30001:
		p["blackflow_strategy"] = "baby_animal"
		target, ok := animal(getField(v, "BlackFlowCultivationTarget"))
		if !ok {
			target = "swaddled_cat"
		}
		p["blackflow_cultivation_target"] = target
	case 1:
		p["blackflow_strategy"] = "investment"
	default:
		switch asStringOr(getField(v, "BlackFlowEnding"), "") {
		case "Ending2":
			p["blackflow_strategy"] = "ending2"
		case "Ending3":
			p["blackflow_strategy"] = "ending3"
		default:
			p["blackflow_strategy"] = "ending1"
		}
	}
}

func copyFields(dest map[string]any, src any, keys [][2]string) {
	m, ok := src.(map[string]any)
	if !ok {
		return
	}
	for _, pair := range keys {
		if v, exists := m[pair[0]]; exists && v != nil {
			dest[pair[1]] = cloneJSON(v)
		}
	}
}

func parseFlags(value any, labels []string) uint64 {
	if n, ok := asUint64(value); ok {
		return n
	}
	s, ok := asString(value)
	if !ok {
		return 0
	}
	var mask uint64
	for part := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == ',' || r == '|' }) {
		if idx := slices.Index(labels, strings.TrimSpace(part)); idx >= 0 {
			mask |= 1 << idx
		}
	}
	return mask
}

func splitStrings(s, seps string) []any {
	out := []any{}
	for part := range strings.FieldsFuncSeq(s, func(r rune) bool { return strings.ContainsRune(seps, r) }) {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
func rewardApplies(k, theme string) bool {
	switch k {
	case "hope":
		return theme != "JieGarden"
	case "key", "dice":
		return theme == "Mizuki"
	case "ticket":
		return theme == "JieGarden"
	case "ideas":
		return theme == "Sarkaz"
	default:
		return true
	}
}
