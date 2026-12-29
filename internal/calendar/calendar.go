// Package calendar evaluates game server days, event/resource stage availability,
// daily task queue filtering, and stage catalog search from layered game data.
// Task days follow the game server's 04:00 reset.
package calendar

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
)

const maxDataFileBytes = 32 << 20

var (
	locUTCPlus8  = time.FixedZone("UTC+8", 8*3600)
	locUTCPlus9  = time.FixedZone("UTC+9", 9*3600)
	locUTCMinus7 = time.FixedZone("UTC-7", -7*3600)
)

func serverLocation(client string) *time.Location {
	switch client {
	case "YoStarEN":
		return locUTCMinus7
	case "YoStarJP", "YoStarKR":
		return locUTCPlus9
	default:
		return locUTCPlus8
	}
}

func feedClient(client string) string {
	if client == "" || client == "Bilibili" {
		return "Official"
	}
	return client
}

// ServerTime converts now into the client server's fixed timezone.
// YoStarEN uses UTC-7, YoStarJP/YoStarKR use UTC+9, and others use UTC+8.
func ServerTime(now time.Time, client string) time.Time {
	return now.In(serverLocation(client))
}

// GameDay returns the server's game date (00:00:00 UTC of that civil date).
// Game days start at 04:00 server time.
func GameDay(now time.Time, client string) time.Time {
	shifted := ServerTime(now, client).Add(-4 * time.Hour)
	y, m, d := shifted.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Weekday returns the game day's weekday with Monday=0 through Sunday=6.
func Weekday(now time.Time, client string) int {
	return (int(GameDay(now, client).Weekday()) + 6) % 7
}

// Due reports whether a periodic sync/action with interval ("daily" or "weekly")
// is due at now relative to last, using the server's 04:00 game day boundary.
func Due(now time.Time, last *time.Time, client, interval string) bool {
	if last == nil {
		return true
	}
	today := GameDay(now, client)
	saved := GameDay(*last, client)
	switch interval {
	case "daily":
		return today.After(saved)
	case "weekly":
		y1, w1 := today.ISOWeek()
		y2, w2 := saved.ISOWeek()
		return y1 != y2 || w1 != w2
	default:
		return true
	}
}

// EventStage represents a single timed stage entry from StageActivityV2.json.
type EventStage struct {
	Stage    map[string]any
	Activity map[string]any
	Minimum  string
	Start    time.Time
	End      time.Time
}

// Code returns the stage code (Value/value), or empty string if missing.
func (e EventStage) Code() string {
	return fieldString(e.Stage, "Value", "value")
}

// Property looks up a string field on the stage object (PascalCase or lowerCamelCase).
func (e EventStage) Property(key, alt string) string {
	return fieldString(e.Stage, key, alt)
}

// ActivityProperty looks up a string field on the activity object.
func (e EventStage) ActivityProperty(key, alt string) string {
	return fieldString(e.Activity, key, alt)
}

// OpenAt reports whether now falls within [Start, End] inclusive.
func (e EventStage) OpenAt(now time.Time) bool {
	u := now.UTC()
	return !u.Before(e.Start) && !u.After(e.End)
}

// Calendar evaluates event schedules, resource rotations, and task queue rules
// for a specific server client and instant.
type Calendar struct {
	data    map[string]any
	now     time.Time
	gameDay time.Time
	weekday int
}

// LoadEvents reads gui/StageActivityV2.json from the highest available layer.
// layers must be ordered from lowest to highest priority (core -> resources -> ota).
func LoadEvents(layers []string) map[string]any {
	v := readHighestLayerJSON(layers, filepath.Join("gui", "StageActivityV2.json"))
	m, _ := v.(map[string]any)
	return m
}

// Load creates a Calendar by reading gui/StageActivityV2.json from layers.
func Load(layers []string, client string, now time.Time) *Calendar {
	return New(LoadEvents(layers), client, now)
}

// New creates a Calendar from pre-loaded StageActivityV2 JSON data.
func New(events map[string]any, client string, now time.Time) *Calendar {
	var data map[string]any
	if events != nil {
		if m, ok := events[feedClient(client)].(map[string]any); ok {
			data = m
		}
	}
	day := GameDay(now, client)
	return &Calendar{
		data:    data,
		now:     now.UTC(),
		gameDay: day,
		weekday: (int(day.Weekday()) + 6) % 7,
	}
}

// Apply loads calendar data from layers and filters/adjusts p.Tasks in place for now.
// Whether the resulting task list is empty is left to the caller to handle.
func Apply(layers []string, p *model.Profile, now time.Time, log func(string)) {
	if p == nil {
		return
	}
	client := profileClient(p)
	Load(layers, client, now).Apply(p, log)
}

// Weekday returns the server game day's weekday (Monday=0 .. Sunday=6).
func (c *Calendar) Weekday() int {
	return c.weekday
}

// GameDay returns the server game date (00:00:00 UTC of that civil date).
func (c *Calendar) GameDay() time.Time {
	return c.gameDay
}

// AllOpen reports whether the all-resource-collection event is currently active.
func (c *Calendar) AllOpen() bool {
	if c.data == nil {
		return false
	}
	rc, ok := fieldAny(c.data, "resourceCollection", "ResourceCollection").(map[string]any)
	if !ok {
		return false
	}
	start, end, ok := parsePeriod(rc)
	if !ok {
		return false
	}
	return !c.now.Before(start) && !c.now.After(end)
}

// HasFeed reports whether the client section has a sideStoryStage object or array.
func (c *Calendar) HasFeed() bool {
	if c.data == nil {
		return false
	}
	g, ok := c.data["sideStoryStage"]
	if !ok || g == nil {
		return false
	}
	switch g.(type) {
	case map[string]any, []any:
		return true
	default:
		return false
	}
}

// Entries returns all timed event stages from sideStoryStage in deterministic order.
func (c *Calendar) Entries() []EventStage {
	if c.data == nil {
		return nil
	}
	raw, ok := c.data["sideStoryStage"]
	if !ok || raw == nil {
		return nil
	}

	var groups []any
	switch g := raw.(type) {
	case map[string]any:
		keys := make([]string, 0, len(g))
		for k := range g {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		groups = make([]any, 0, len(keys))
		for _, k := range keys {
			groups = append(groups, g[k])
		}
	case []any:
		groups = g
	default:
		return nil
	}

	var out []EventStage
	for _, grp := range groups {
		group, ok := grp.(map[string]any)
		if !ok {
			continue
		}
		stages, ok := fieldAny(group, "Stages", "stages").([]any)
		if !ok {
			continue
		}
		groupActivity, _ := fieldAny(group, "Activity", "activity").(map[string]any)
		groupMin := fieldString(group, "MinimumRequired", "minimumRequired")
		for _, st := range stages {
			stage, ok := st.(map[string]any)
			if !ok {
				continue
			}
			activity, ok := fieldAny(stage, "Activity", "activity").(map[string]any)
			if !ok {
				activity = groupActivity
			}
			start, end, ok := parsePeriod(activity)
			if !ok {
				continue
			}
			minimum := fieldString(stage, "MinimumRequired", "minimumRequired")
			if minimum == "" {
				minimum = groupMin
			}
			out = append(out, EventStage{
				Stage:    stage,
				Activity: activity,
				Minimum:  minimum,
				Start:    start,
				End:      end,
			})
		}
	}
	return out
}

// OpenStages returns all event stages currently open at the calendar's instant.
func (c *Calendar) OpenStages() []EventStage {
	entries := c.Entries()
	var out []EventStage
	for _, e := range entries {
		if e.OpenAt(c.now) {
			out = append(out, e)
		}
	}
	return out
}

// Open reports whether stage is currently open, checking event overrides first
// and falling back to regular weekday resource/chip rotations.
func (c *Calendar) Open(stage string) bool {
	found := false
	for _, entry := range c.Entries() {
		code := entry.Code()
		if code != "" && equalFoldASCII(code, stage) {
			found = true
			if entry.OpenAt(c.now) {
				return true
			}
		}
	}
	if found {
		return false
	}
	return c.RegularOpen(stage)
}

// RegularOpen reports whether a non-event stage is open on the current game day.
// Explicitly typed, unlisted stages remain available for new resources.
func (c *Calendar) RegularOpen(stage string) bool {
	stage = strings.TrimSpace(stage)
	// Resource codes without a level ask MaaCore for the highest stage.
	family := toUpperASCII(stage)
	if idx := strings.LastIndexByte(stage, '-'); idx >= 0 {
		if _, err := parseUint8(stage[idx+1:]); err != nil {
			return true
		}
		family = family[:idx]
	}
	var openDays string
	switch family {
	case "CE":
		openDays = "2467"
	case "AP":
		openDays = "1467"
	case "CA":
		openDays = "2357"
	case "SK":
		openDays = "1356"
	case "PR-A":
		openDays = "1457"
	case "PR-B":
		openDays = "1256"
	case "PR-C":
		openDays = "3467"
	case "PR-D":
		openDays = "2367"
	default:
		return true
	}
	if c.AllOpen() {
		return true
	}
	dayByte := byte('1' + c.weekday)
	return strings.IndexByte(openDays, dayByte) >= 0
}

// FightStage resolves the stage to run for a Fight task.
// If backup_stages is absent, known permanent resource/chip rotation
// stages are skipped when closed today; other stages are returned unchanged.
// Otherwise, the first open stage among [stage, backup_stages...] is returned.
func (c *Calendar) FightStage(task model.Task) (string, bool) {
	stage, _ := task.Params["stage"].(string)
	backups, hasBackups := backupStages(task.Params["backup_stages"])
	if !hasBackups {
		if stage != "" && !c.RegularOpen(stage) {
			return "", false
		}
		return stage, true
	}
	if c.Open(stage) {
		return stage, true
	}
	for _, candidate := range backups {
		if c.Open(candidate) {
			return candidate, true
		}
	}
	return "", false
}

// Apply filters and adjusts p.Tasks in place according to server weekday,
// event timing, candidate stage rotation, and stock plan availability.
func (c *Calendar) Apply(p *model.Profile, log func(string)) {
	if p == nil {
		return
	}
	emit := func(msg string) {
		if log != nil {
			log(msg)
		}
	}

	entries := c.Entries()
	hasOpenEvent := false
	endingSoon := false
	const twoDays = 48 * time.Hour
	for _, e := range entries {
		if e.OpenAt(c.now) {
			hasOpenEvent = true
			if e.End.Sub(c.now) < twoDays {
				endingSoon = true
			}
		}
	}

	kept := make([]model.Task, 0, len(p.Tasks))
	for _, task := range p.Tasks {
		if !task.Enabled {
			continue
		}
		if !task.Days[c.weekday] {
			emit(fmt.Sprintf("跳过 · %s · 今天不在任务周计划内", taskTitle(task)))
			continue
		}
		if (task.Kind == "Fight" || task.Kind == "Stock") &&
			task.Params["extend_medicine"] == true &&
			endingSoon {
			if task.Params == nil {
				task.Params = map[string]any{}
			}
			days := uint64(7 - c.weekday)
			normal := paramUint64(task.Params["medicine_expire_days"])
			best := max(normal, days)
			if best <= math.MaxInt {
				task.Params["medicine_expire_days"] = int(best)
			} else {
				task.Params["medicine_expire_days"] = best
			}
		}
		if task.Kind == "Fight" {
			curStage, _ := task.Params["stage"].(string)
			stage, ok := c.FightStage(task)
			if !ok {
				if _, hasBackups := backupStages(task.Params["backup_stages"]); hasBackups {
					emit(fmt.Sprintf("跳过 · %s · 今天没有开放的候选关卡", taskTitle(task)))
				} else {
					emit(fmt.Sprintf("跳过 · %s · %s 今天未开放", taskTitle(task), strings.TrimSpace(curStage)))
				}
				continue
			}
			if curStage != stage {
				label := stage
				if stage == "" {
					label = "当前 / 上次"
				}
				emit(fmt.Sprintf("%s · 使用备用关卡 %s", taskTitle(task), label))
				if task.Params == nil {
					task.Params = map[string]any{}
				}
				task.Params["stage"] = stage
			}
		}
		if task.Kind == "Stock" {
			if (task.Params["skip_events"] == true && hasOpenEvent) ||
				(task.Params["skip_resource"] == true && c.AllOpen()) {
				emit("按活动条件跳过库存保持")
				continue
			}
			if !c.filterStockPlans(&task) {
				emit("库存计划中的关卡今天均未开放")
				continue
			}
		}
		kept = append(kept, task)
	}
	p.Tasks = kept
}

func (c *Calendar) filterStockPlans(task *model.Task) bool {
	if task.Params == nil {
		return true
	}
	raw, exists := task.Params["plans"]
	if !exists || raw == nil {
		return true
	}
	switch plans := raw.(type) {
	case []any:
		kept := make([]any, 0, len(plans))
		for _, item := range plans {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			stage, ok := row["stage"].(string)
			if ok && c.Open(stage) {
				kept = append(kept, item)
			}
		}
		task.Params["plans"] = kept
		return len(kept) > 0
	case []map[string]any:
		kept := make([]map[string]any, 0, len(plans))
		for _, row := range plans {
			stage, ok := row["stage"].(string)
			if ok && c.Open(stage) {
				kept = append(kept, row)
			}
		}
		task.Params["plans"] = kept
		return len(kept) > 0
	default:
		return true
	}
}

func profileClient(p *model.Profile) string {
	if p == nil || p.Device == nil {
		return "Official"
	}
	if client, ok := p.Device["client"].(string); ok && client != "" {
		return client
	}
	return "Official"
}

func taskTitle(task model.Task) string {
	if task.Name != "" {
		return task.Name
	}
	if spec, ok := catalog.Lookup(task.Kind); ok && spec.Title != "" {
		return spec.Title
	}
	return task.Kind
}

func backupStages(v any) ([]string, bool) {
	switch s := v.(type) {
	case []string:
		return s, true
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return out, true
	default:
		return nil, false
	}
}

func paramUint64(v any) uint64 {
	switch x := v.(type) {
	case int:
		if x >= 0 {
			return uint64(x)
		}
	case int8:
		if x >= 0 {
			return uint64(x)
		}
	case int16:
		if x >= 0 {
			return uint64(x)
		}
	case int32:
		if x >= 0 {
			return uint64(x)
		}
	case int64:
		if x >= 0 {
			return uint64(x)
		}
	case uint:
		return uint64(x)
	case uint8:
		return uint64(x)
	case uint16:
		return uint64(x)
	case uint32:
		return uint64(x)
	case uint64:
		return x
	case json.Number:
		if n, err := strconv.ParseUint(string(x), 10, 64); err == nil {
			return n
		}
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) && x >= 0 && math.Trunc(x) == x && x < 0x1p64 {
			return uint64(x)
		}
	}
	return 0
}

func fieldAny(obj map[string]any, key, alt string) any {
	if obj == nil {
		return nil
	}
	if v, ok := obj[key]; ok && v != nil {
		return v
	}
	return obj[alt]
}

func fieldString(obj map[string]any, key, alt string) string {
	s, _ := fieldAny(obj, key, alt).(string)
	return s
}

func parsePeriod(activity map[string]any) (time.Time, time.Time, bool) {
	if activity == nil {
		return time.Time{}, time.Time{}, false
	}
	start, ok := parseTimestamp(fieldString(activity, "UtcStartTime", "utcStartTime"))
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	end, ok := parseTimestamp(fieldString(activity, "UtcExpireTime", "utcExpireTime"))
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
}

func parseTimestamp(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006/01/02 15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.UTC(), true
		}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func parseUint8(s string) (uint8, error) {
	if s == "" {
		return 0, strconv.ErrSyntax
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, strconv.ErrSyntax
		}
	}
	n, err := strconv.ParseUint(s, 10, 8)
	return uint8(n), err
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func toLowerASCII(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if b.Len() == 0 {
				b.Grow(len(s))
				b.WriteString(s[:i])
			}
			b.WriteByte(c + ('a' - 'A'))
		} else if b.Len() > 0 {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return s
	}
	return b.String()
}

func toUpperASCII(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			if b.Len() == 0 {
				b.Grow(len(s))
				b.WriteString(s[:i])
			}
			b.WriteByte(c - ('a' - 'A'))
		} else if b.Len() > 0 {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return s
	}
	return b.String()
}

func readJSONFile(path string) (any, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() > maxDataFileBytes {
		return nil, false
	}
	dec := json.NewDecoder(f)
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, false
	}
	return out, true
}

func readHighestLayerJSON(layers []string, rel string) any {
	for i := len(layers) - 1; i >= 0; i-- {
		if layers[i] == "" {
			continue
		}
		if v, ok := readJSONFile(filepath.Join(layers[i], rel)); ok {
			return v
		}
	}
	return nil
}
