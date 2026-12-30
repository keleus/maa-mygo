package calendar

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Stage describes an entry in the stage chooser (event, permanent, or main story).
type Stage struct {
	Group    string
	Code     string
	Detail   string
	Open     bool
	Required string
	keywords string
}

// Matches reports whether key matches any searchable field (case-insensitive ASCII).
func (s Stage) Matches(key string) bool {
	if key == "" {
		return true
	}
	q := toLowerASCII(key)
	for _, field := range []string{s.Code, s.Group, s.Detail, s.keywords} {
		if strings.Contains(toLowerASCII(field), q) {
			return true
		}
	}
	return false
}

// Display returns the human-readable label for a stage code.
func (s Stage) Display() string {
	if s.Code == "" {
		return "上次作战"
	}
	if label, ok := AnnihilationName(s.Code); ok {
		return label
	}
	return s.Code
}

// Menu holds the event and permanent sections rendered by the stage picker.
type Menu struct {
	Events    []Stage
	Summary   string
	Empty     string
	Permanent []Stage
}

// SearchOptions controls stage chooser filtering.
type SearchOptions struct {
	ActivitiesOnly bool
	OnlyOpen       bool
	AllowLast      bool
}

// Choice represents a single search result row for a stage picker.
type Choice struct {
	Code     string
	Label    string
	Info     string
	Group    string
	Closed   bool
	Disabled bool
}

type annihilationEntry struct {
	code string
	name string
}

var annihilationStages = []annihilationEntry{
	{"Annihilation", "剿灭作战"},
	{"Chernobog@Annihilation", "切尔诺伯格"},
	{"LungmenOutskirts@Annihilation", "龙门外环"},
	{"LungmenDowntown@Annihilation", "龙门市区"},
}

// AnnihilationName returns the localized name for a known annihilation stage code.
func AnnihilationName(code string) (string, bool) {
	for _, entry := range annihilationStages {
		if code == entry.code {
			return entry.name, true
		}
	}
	return "", false
}

var dashReplacer = strings.NewReplacer(
	"－", "-",
	"—", "-",
	"–", "-",
	"‐", "-",
	"‑", "-",
	" ", "",
	"　", "",
)

// NormalizeStage canonicalizes user stage input while preserving MaaCore special names.
func NormalizeStage(value string) string {
	s := dashReplacer.Replace(strings.TrimSpace(value))
	if equalFoldASCII(s, "annihilation") || s == "剿灭" || s == "剿灭作战" {
		return "Annihilation"
	}
	for _, entry := range annihilationStages {
		if equalFoldASCII(s, entry.code) || s == entry.name {
			return entry.code
		}
	}
	if s == "上次" || s == "上次作战" {
		return ""
	}
	upper := toUpperASCII(s)
	if tail, ok := strings.CutPrefix(upper, "SSREOPEN-"); ok {
		return "SSReopen-" + tail
	}
	switch upper {
	case "CE", "AP", "CA", "LS", "SK":
		return upper
	}
	if strings.ContainsRune(s, '-') && allASCIIAlnumOr(s, "-") {
		return upper
	}
	return s
}

// ValidManualCode reports whether input can be used directly as a custom stage code.
func ValidManualCode(input string) bool {
	s := NormalizeStage(input)
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	if !isASCIIAlnum(s[0]) || !isASCIIAlnum(s[len(s)-1]) {
		return false
	}
	return allASCIIAlnumOr(s, "_-@.")
}

// MainStages builds the sorted list of main/sub/tough stages from stages.json,
// overview.json, and the item ID -> name map.
func MainStages(stages []any, overview map[string]any, items map[string]string) []Stage {
	names := make(map[string]string, len(overview))
	for _, raw := range overview {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, okID := item["stageId"].(string)
		name, okName := item["name"].(string)
		if okID && okName {
			names[id] = name
		}
	}

	type keyedStage struct {
		chapter uint8
		no      uint8
		hard    bool
		stage   Stage
	}
	var entries []keyedStage
	seen := make(map[string]struct{})

	for _, raw := range stages {
		info, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, ok := info["stageId"].(string)
		if !ok {
			continue
		}
		if !strings.HasPrefix(id, "main_") && !strings.HasPrefix(id, "sub_") && !strings.HasPrefix(id, "tough_") {
			continue
		}
		code, ok := info["code"].(string)
		if !ok || code == "" {
			continue
		}
		trimmed := strings.TrimLeftFunc(code, isASCIIAlphaRune)
		chapStr, stageStr, ok := strings.Cut(trimmed, "-")
		if !ok {
			continue
		}
		chapter, err1 := parseUint8(chapStr)
		no, err2 := parseUint8(stageStr)
		if err1 != nil || err2 != nil {
			continue
		}
		hard := strings.HasPrefix(id, "tough_")
		if hard {
			code = code + "-HARD"
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}

		var labels []string
		if name := names[id]; name != "" {
			labels = append(labels, name)
		}
		if dropInfos, ok := info["dropInfos"].([]any); ok {
			for _, d := range dropInfos {
				drop, ok := d.(map[string]any)
				if !ok || drop["dropType"] != "NORMAL_DROP" {
					continue
				}
				if itemID, ok := drop["itemId"].(string); ok {
					if itemName, ok := items[itemID]; ok {
						labels = append(labels, itemName)
						break
					}
				}
			}
		}
		if ap, ok := paramInt64(info["apCost"]); ok && ap > 0 {
			labels = append(labels, fmt.Sprintf("%d 理智", ap))
		}
		group := fmt.Sprintf("主线  ·  第 %d 章", chapter)
		entries = append(entries, keyedStage{
			chapter: chapter,
			no:      no,
			hard:    hard,
			stage: Stage{
				Group:  group,
				Code:   code,
				Detail: strings.Join(labels, " · "),
				Open:   true,
			},
		})
	}

	slices.SortFunc(entries, func(a, b keyedStage) int {
		if c := cmp.Compare(a.chapter, b.chapter); c != 0 {
			return c
		}
		if c := cmp.Compare(a.no, b.no); c != 0 {
			return c
		}
		if a.hard != b.hard {
			if a.hard {
				return 1
			}
			return -1
		}
		return 0
	})

	out := make([]Stage, len(entries))
	for i, e := range entries {
		out[i] = e.stage
	}
	return out
}

// Catalog holds layered stage, item, and activity data shared by the scheduler and stage picker.
type Catalog struct {
	events      map[string]any
	items       map[string]string
	main        []Stage
	coreVersion string
}

// LoadCatalog reads StageActivityV2.json, item_index.json, stages.json, and overview.json
// from layers (ordered core -> resources -> ota, highest layer wins).
func LoadCatalog(layers []string, coreVersion string) *Catalog {
	events := LoadEvents(layers)
	items := loadItems(layers)
	stages, _ := readHighestLayerJSON(layers, filepath.Join("resource", "stages.json")).([]any)
	overview, _ := readHighestLayerJSON(layers, filepath.Join("resource", "Arknights-Tile-Pos", "overview.json")).(map[string]any)
	return NewCatalog(events, items, MainStages(stages, overview, items), coreVersion)
}

// NewCatalog builds a Catalog from pre-loaded data.
func NewCatalog(events map[string]any, items map[string]string, main []Stage, coreVersion string) *Catalog {
	return &Catalog{
		events:      events,
		items:       maps.Clone(items),
		main:        slices.Clone(main),
		coreVersion: coreVersion,
	}
}

func loadItems(layers []string) map[string]string {
	items := map[string]string{}
	for _, layer := range layers {
		if layer == "" {
			continue
		}
		raw, ok := readJSONFile(filepath.Join(layer, "resource", "item_index.json"))
		if !ok {
			continue
		}
		obj, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for id, entry := range obj {
			info, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			if name, ok := info["name"].(string); ok {
				items[id] = name
			}
		}
	}
	return items
}

// Calendar creates a Calendar bound to this catalog's activity data.
func (cat *Catalog) Calendar(client string, now time.Time) *Calendar {
	if cat == nil {
		return New(nil, client, now)
	}
	return New(cat.events, client, now)
}

// ItemNames returns a detached ID-to-name index, respecting resource overlays.
func (cat *Catalog) ItemNames() map[string]string {
	if cat == nil {
		return nil
	}
	return maps.Clone(cat.items)
}

// MainStages returns a copy of the catalog's main story stage list.
func (cat *Catalog) MainStages() []Stage {
	if cat == nil {
		return nil
	}
	return slices.Clone(cat.main)
}

// Menu builds the active event list, summary strings, and permanent stage list
// for client at now. Display timestamps are formatted in now.Location().
func (cat *Catalog) Menu(client string, now time.Time) Menu {
	cal := cat.Calendar(client, now)
	var coreVersion string
	if cat != nil {
		coreVersion = cat.coreVersion
	}
	current, hasCurrent := parseSemver(coreVersion)
	nowUTC := now.UTC()
	loc := now.Location()

	var (
		events   []Stage
		names    []string
		seen     = map[string]struct{}{}
		upcoming *struct {
			when time.Time
			name string
		}
		recent *struct {
			when time.Time
			name string
		}
	)

	for _, e := range cal.Entries() {
		code := e.Code()
		if code == "" {
			continue
		}
		title := e.ActivityProperty("StageName", "stageName")
		tip := e.ActivityProperty("Tip", "tip")
		if title == "" {
			title = tip
		}
		if title == "" {
			title = "限时活动"
		}
		if tip != "" && allASCIIAlnumOr(title, "") {
			title = tip
		}
		if !e.OpenAt(nowUTC) {
			if e.Start.After(nowUTC) && (upcoming == nil || e.Start.Before(upcoming.when)) {
				upcoming = &struct {
					when time.Time
					name string
				}{when: e.Start, name: title}
			}
			if e.End.Before(nowUTC) && (recent == nil || e.End.After(recent.when)) {
				recent = &struct {
					when time.Time
					name string
				}{when: e.End, name: title}
			}
			continue
		}
		lowerCode := toLowerASCII(code)
		if _, dup := seen[lowerCode]; dup {
			continue
		}
		seen[lowerCode] = struct{}{}
		if !slices.Contains(names, title) {
			names = append(names, title)
		}

		drop := e.Property("Drop", "drop")
		info := drop
		if cat != nil {
			if name, ok := cat.items[drop]; ok {
				info = name
			}
		}
		display := e.Property("Display", "display")
		if display == "" {
			display = code
		}
		detail := info
		if display != "" && display != code && display != info {
			parts := make([]string, 0, 2)
			if display != "" {
				parts = append(parts, display)
			}
			if info != "" {
				parts = append(parts, info)
			}
			detail = strings.Join(parts, " · ")
		}

		entry := Stage{
			Group:    fmt.Sprintf("%s  ·  至 %s（本机）", title, e.End.In(loc).Format("01/02 15:04")),
			Code:     code,
			Detail:   detail,
			Open:     true,
			keywords: fmt.Sprintf("活动 %s %s %s", tip, drop, display),
		}
		if e.Minimum != "" {
			minVer, ok := parseSemver(e.Minimum)
			if !ok || !hasCurrent || compareSemver(current, minVer) < 0 {
				entry.Required = e.Minimum
			}
		}
		events = append(events, entry)
	}

	var summary, empty string
	switch {
	case len(events) > 0:
		summary = fmt.Sprintf("%s  ·  %d 关", strings.Join(names, "、"), len(events))
	case !cal.HasFeed():
		summary = "活动数据未同步"
		empty = "安装核心后同步资源，即可查看本区服的限时关卡。"
	case upcoming != nil:
		summary = fmt.Sprintf("%s 即将开放", upcoming.name)
		empty = fmt.Sprintf("%s 开放（本机时间）", upcoming.when.In(loc).Format("01/02 15:04"))
	default:
		summary = "暂无开放的活动关卡"
		if recent != nil {
			empty = fmt.Sprintf("最近的活动「%s」已于 %s 结束", recent.name, recent.when.In(loc).Format("01/02"))
		} else {
			empty = "活动清单中没有当前开放的关卡"
		}
	}

	permanent := make([]Stage, 0, 25)
	add := func(group, code, detail string) {
		permanent = append(permanent, Stage{
			Group:  group,
			Code:   code,
			Detail: detail,
			Open:   cal.RegularOpen(code),
		})
	}
	for _, row := range [][2]string{
		{"", "从当前或上次作战开始"},
		{"1-7", "固源岩"},
		{"R8-11", "主线 · 第 8 章"},
		{"12-17-HARD", "磨难险地环境"},
		{"Annihilation", "剿灭作战 · 当期委托"},
		{"OF-1", "火蓝之心"},
		{"OF-F3", "火蓝之心"},
	} {
		add("常用关卡", row[0], row[1])
	}
	for _, entry := range annihilationStages[1:] {
		add("剿灭作战", entry.code, entry.name)
	}
	for _, row := range [][2]string{
		{"CE", "龙门币 · 最高可代理关卡"},
		{"AP", "采购凭证 · 最高可代理关卡"},
		{"CA", "技巧概要 · 最高可代理关卡"},
		{"LS", "作战记录 · 最高可代理关卡"},
		{"SK", "碳素 · 最高可代理关卡"},
		{"CE-6", "货物运送 · 龙门币"},
		{"LS-6", "战术演习 · 作战记录"},
		{"CA-5", "空中威胁 · 技巧概要"},
		{"AP-5", "粉碎防御 · 采购凭证"},
		{"SK-5", "资源保障 · 碳素"},
		{"CE-5", "货物运送 · 龙门币"},
		{"LS-5", "战术演习 · 作战记录"},
	} {
		add("资源收集", row[0], row[1])
	}
	for _, chip := range [][2]string{
		{"PR-A", "重装 / 医疗"},
		{"PR-B", "狙击 / 术师"},
		{"PR-C", "先锋 / 辅助"},
		{"PR-D", "近卫 / 特种"},
	} {
		add("芯片搜索", chip[0]+"-1", chip[1]+" · 芯片")
		add("芯片搜索", chip[0]+"-2", chip[1]+" · 芯片组")
	}

	return Menu{
		Events:    events,
		Summary:   summary,
		Empty:     empty,
		Permanent: permanent,
	}
}

// Search filters and ranks stages for a stage picker combobox.
func (cat *Catalog) Search(client string, now time.Time, query string, opts SearchOptions) []Choice {
	menu := cat.Menu(client, now)
	var mainStages []Stage
	if cat != nil {
		mainStages = cat.main
	}

	q := toLowerASCII(strings.TrimSpace(query))
	exact := NormalizeStage(query)

	var candidates []Stage
	candidates = append(candidates, menu.Events...)
	if !opts.ActivitiesOnly {
		candidates = append(candidates, menu.Permanent...)
		candidates = append(candidates, mainStages...)
	}

	seen := make(map[string]struct{}, len(candidates))
	result := make([]Choice, 0, len(candidates))
	for _, item := range candidates {
		if item.Code == "" && !opts.AllowLast {
			continue
		}
		if opts.OnlyOpen && !item.Open {
			continue
		}
		if !item.Matches(q) && item.Code != exact {
			continue
		}
		if _, dup := seen[item.Code]; dup {
			continue
		}
		seen[item.Code] = struct{}{}
		info := item.Detail
		if item.Required != "" {
			info = fmt.Sprintf("需 MaaCore %s", item.Required)
		}
		result = append(result, Choice{
			Code:     item.Code,
			Label:    item.Display(),
			Info:     info,
			Group:    item.Group,
			Closed:   !item.Open,
			Disabled: item.Required != "",
		})
	}

	if q != "" {
		rank := func(code string) int {
			if equalFoldASCII(code, exact) {
				return 0
			}
			if strings.HasPrefix(toLowerASCII(code), q) {
				return 1
			}
			return 2
		}
		slices.SortStableFunc(result, func(a, b Choice) int {
			return cmp.Compare(rank(a.Code), rank(b.Code))
		})

		if !opts.ActivitiesOnly && ValidManualCode(exact) && !hasStageCode(menu, mainStages, exact) {
			looksLikeStage := strings.ContainsRune(exact, '-') && isASCIIDigit(exact[len(exact)-1])
			closed := !cat.Calendar(client, now).RegularOpen(exact)
			if (!closed || !opts.OnlyOpen) && (len(result) == 0 || looksLikeStage) {
				result = slices.Insert(result, 0, Choice{
					Code:   exact,
					Label:  exact,
					Info:   "直接使用此编号",
					Group:  "手动输入",
					Closed: closed,
				})
			}
		}
	}

	return result
}

// Search is a convenience wrapper that loads a Catalog from layers and searches it.
func Search(layers []string, client string, now time.Time, coreVersion, query string, opts SearchOptions) []Choice {
	return LoadCatalog(layers, coreVersion).Search(client, now, query, opts)
}

func hasStageCode(menu Menu, mainStages []Stage, code string) bool {
	for _, list := range [][]Stage{menu.Events, menu.Permanent, mainStages} {
		for _, s := range list {
			if equalFoldASCII(s.Code, code) {
				return true
			}
		}
	}
	return false
}

func isASCIIAlphaRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isASCIIAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func allASCIIAlnumOr(s, extra string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !isASCIIAlnum(b) && strings.IndexByte(extra, b) < 0 {
			return false
		}
	}
	return true
}

func paramInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case float64:
		if float64(int64(x)) == x {
			return int64(x), true
		}
	}
	return 0, false
}

type semver struct {
	major, minor, patch uint64
	pre                 []string
}

func parseSemver(s string) (semver, bool) {
	s = strings.TrimLeft(s, "v")
	if s == "" {
		return semver{}, false
	}
	// Strip build metadata.
	if i := strings.IndexByte(s, '+'); i >= 0 {
		build := s[i+1:]
		if build == "" {
			return semver{}, false
		}
		for part := range strings.SplitSeq(build, ".") {
			if !allASCIIAlnumOr(part, "-") {
				return semver{}, false
			}
		}
		s = s[:i]
	}
	var pre []string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		rawPre := s[i+1:]
		if rawPre == "" {
			return semver{}, false
		}
		for part := range strings.SplitSeq(rawPre, ".") {
			if !allASCIIAlnumOr(part, "-") {
				return semver{}, false
			}
			if isAllDigits(part) && len(part) > 1 && part[0] == '0' {
				return semver{}, false
			}
			pre = append(pre, part)
		}
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var nums [3]uint64
	for i, part := range parts {
		if !isAllDigits(part) || (len(part) > 1 && part[0] == '0') {
			return semver{}, false
		}
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return semver{}, false
		}
		nums[i] = n
	}
	return semver{major: nums[0], minor: nums[1], patch: nums[2], pre: pre}, true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return true
}

func compareSemver(a, b semver) int {
	if c := cmp.Compare(a.major, b.major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.minor, b.minor); c != 0 {
		return c
	}
	if c := cmp.Compare(a.patch, b.patch); c != 0 {
		return c
	}
	if len(a.pre) == 0 && len(b.pre) == 0 {
		return 0
	}
	if len(a.pre) == 0 {
		return 1
	}
	if len(b.pre) == 0 {
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		pa, pb := a.pre[i], b.pre[i]
		na, nb := isAllDigits(pa), isAllDigits(pb)
		switch {
		case na && nb:
			ua, errA := strconv.ParseUint(pa, 10, 64)
			ub, errB := strconv.ParseUint(pb, 10, 64)
			if errA == nil && errB == nil {
				if c := cmp.Compare(ua, ub); c != 0 {
					return c
				}
			} else if c := cmp.Compare(pa, pb); c != 0 {
				return c
			}
		case na != nb:
			if na {
				return -1
			}
			return 1
		default:
			if c := cmp.Compare(pa, pb); c != 0 {
				return c
			}
		}
	}
	return cmp.Compare(len(a.pre), len(b.pre))
}
