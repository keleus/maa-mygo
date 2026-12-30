package daily

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
)

// Collector observes MaaCore Fight chain callbacks and persists combat history
// to the profile's DailyReport directory.
type Collector struct {
	// OnSession receives each nonempty session once, after the last settlement
	// or a stage/day change. Set it before Observe and do not reenter the collector.
	OnSession func(Session)

	mu        sync.Mutex
	home      string
	profileID string
	client    string
	clock     func() time.Time
	initErr   error
	active    map[uint64]*activeChain
}

type activeChain struct {
	onSession   func(Session)
	home        string
	profileID   string
	client      string
	session     Session
	index       int
	round       *fightRound
	medicine    uint32
	expiring    uint32
	stones      uint32
	previousDay map[string]uint32
}

type fightRound struct {
	start   time.Time
	series  uint32
	cost    uint32
	hasCost bool
}

// NewCollector creates a combat history collector using the system UTC clock.
func NewCollector(home string, profile model.Profile) *Collector {
	return NewCollectorWithClock(home, profile, nil)
}

// NewCollectorWithClock creates a combat history collector with an injectable
// clock for deterministic offline testing.
func NewCollectorWithClock(home string, profile model.Profile, clock func() time.Time) *Collector {
	if clock == nil {
		clock = time.Now
	}
	_, err := Directory(home, profile.ID)
	client := ""
	if profile.Device != nil {
		client = asString(profile.Device["client"])
	}
	return &Collector{
		home:      home,
		profileID: profile.ID,
		client:    client,
		clock:     clock,
		initErr:   err,
		active:    make(map[uint64]*activeChain),
	}
}

func (c *Collector) now() time.Time {
	return c.clock().UTC().Round(0)
}

// Observe inspects a single MaaCore callback event. Non-Fight chains and
// unrelated callbacks are ignored.
func (c *Collector) Observe(e maacore.Event) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.initErr != nil {
		return c.initErr
	}
	if e.Data == nil {
		return nil
	}
	taskID, ok := asUint64(e.Data["taskid"])
	if !ok {
		return nil
	}
	if asString(e.Data["taskchain"]) != "Fight" {
		return nil
	}
	now := c.now()
	switch e.Code {
	case 10001:
		if _, exists := c.active[taskID]; !exists {
			c.active[taskID] = &activeChain{
				onSession: c.OnSession,
				home:      c.home,
				profileID: c.profileID,
				client:    c.client,
				session: Session{
					StartTime: now,
					Drops:     make(map[string]uint32),
				},
				index:       -1,
				previousDay: make(map[string]uint32),
			}
		}
		return nil
	case 10000, 10002, 10004:
		if active, exists := c.active[taskID]; exists {
			delete(c.active, taskID)
			return active.finish(now)
		}
		return nil
	}

	active, exists := c.active[taskID]
	if !exists {
		return nil
	}
	d, _ := e.Data["details"].(map[string]any)
	what := asString(e.Data["what"])
	switch {
	case e.Code == 20001 && asString(e.Data["subtask"]) == "ProcessTask" && asString(d["task"]) == "StoneConfirm":
		active.stones = saturatingAdd32(active.stones, 1)
	case e.Code == 20003 && what == "UseMedicine":
		count, _ := asUint32(d["count"])
		if asBool(d["is_expiring"]) {
			active.expiring = saturatingAdd32(active.expiring, count)
		} else {
			active.medicine = saturatingAdd32(active.medicine, count)
		}
	case e.Code == 20003 && what == "FightTimes":
		if asBool(d["finished"]) {
			active.round = nil
		} else {
			series := uint32(1)
			if s, ok := asUint32(d["series"]); ok && s >= 1 && s <= 10 {
				series = s
			}
			cost, hasCost := asUint32(d["sanity_cost"])
			active.round = &fightRound{
				start:   now,
				series:  series,
				cost:    cost,
				hasCost: hasCost,
			}
		}
	case e.Code == 20003 && what == "StageDrops" && d != nil:
		return active.settle(d, now)
	}
	return nil
}

// Close finishes and saves any still-open Fight sessions, flushing pending
// supplies. Calling Close more than once is safe.
func (c *Collector) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.initErr != nil {
		return c.initErr
	}
	if len(c.active) == 0 {
		return nil
	}
	ids := make([]uint64, 0, len(c.active))
	for id := range c.active {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	now := c.now()
	var errs []error
	for _, id := range ids {
		active := c.active[id]
		delete(c.active, id)
		if err := active.finish(now); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (a *activeChain) collectSupplies() {
	a.session.MedicinesUsed = saturatingAdd32(a.session.MedicinesUsed, a.medicine)
	a.medicine = 0
	a.session.ExpiringMedicinesUsed = saturatingAdd32(a.session.ExpiringMedicinesUsed, a.expiring)
	a.expiring = 0
	a.session.StonesUsed = saturatingAdd32(a.session.StonesUsed, a.stones)
	a.stones = 0
}

func (a *activeChain) save() error {
	day := GameDay(a.session.StartTime, a.client)
	return Save(a.home, a.profileID, day, &a.index, a.session)
}

func (a *activeChain) finish(now time.Time) error {
	a.collectSupplies()
	return a.endSession(now)
}

func (a *activeChain) endSession(now time.Time) error {
	end := now.UTC().Round(0)
	a.session.EndTime = &end
	if a.onSession != nil && !a.session.Empty() {
		a.onSession(a.session.clone())
	}
	return a.save()
}

func (a *activeChain) settle(data map[string]any, now time.Time) error {
	stage := ""
	if st, ok := data["stage"].(map[string]any); ok {
		stage = strings.TrimSpace(asString(st["stageCode"]))
	}
	round := fightRound{start: now, series: 1}
	if a.round != nil {
		round = *a.round
		a.round = nil
	}
	changed := stage != "" && a.session.Stage != "" && stage != a.session.Stage
	rollover := GameDay(round.start, a.client) != GameDay(a.session.StartTime, a.client)
	var prevErr error
	if changed || rollover {
		if changed {
			clear(a.previousDay)
		} else {
			for id, n := range a.session.Drops {
				a.previousDay[id] = saturatingAdd32(a.previousDay[id], n)
			}
		}
		next := Session{
			StartTime: round.start,
			Drops:     make(map[string]uint32),
		}
		if !changed {
			next.Stage = a.session.Stage
		}
		// Medicine and stones consumed before this settlement belong to the new stage/day.
		prevErr = a.endSession(round.start)
		a.index = -1
		a.session = next
	}
	if stage != "" && len(stage) <= maxStageBytes && !hasControl(stage) {
		a.session.Stage = stage
	}
	a.collectSupplies()
	times := round.series
	if cur, ok := asUint32(data["cur_times"]); ok && cur >= 1 && cur <= 10 {
		times = cur
	}
	a.session.Times = saturatingAdd32(a.session.Times, times)
	a.session.Rounds = saturatingAdd32(a.session.Rounds, 1)
	if round.hasCost {
		var cost uint32
		if times == round.series {
			cost = round.cost
		} else {
			cost = saturatingMul32(round.cost/round.series, times)
		}
		a.session.Sanity = saturatingAdd32(a.session.Sanity, cost)
	}
	totals := parseDrops(data["stats"])
	if len(totals) > 0 {
		for id, prev := range a.previousDay {
			if cur, ok := totals[id]; ok {
				if cur > prev {
					totals[id] = cur - prev
				} else {
					delete(totals, id)
				}
			}
		}
		a.session.Drops = totals
	} else {
		if a.session.Drops == nil {
			a.session.Drops = make(map[string]uint32)
		}
		for id, n := range parseDrops(data["drops"]) {
			a.session.Drops[id] = saturatingAdd32(a.session.Drops[id], n)
		}
	}
	return errors.Join(prevErr, a.save())
}

func parseDrops(v any) map[string]uint32 {
	items := make(map[string]uint32)
	addItem := func(row map[string]any) {
		if row == nil {
			return
		}
		var id string
		if asString(row["itemName"]) == "furni" {
			id = "3401"
		} else {
			id = strings.TrimSpace(asString(row["itemId"]))
		}
		if id == "" || len(id) > maxItemIDBytes || hasControl(id) {
			return
		}
		if n, ok := asUint32(row["quantity"]); ok && n > 0 {
			items[id] = saturatingAdd32(items[id], n)
		}
	}
	switch list := v.(type) {
	case []any:
		for _, elem := range list {
			row, _ := elem.(map[string]any)
			addItem(row)
		}
	case []map[string]any:
		for _, row := range list {
			addItem(row)
		}
	}
	return items
}

func saturatingAdd32(a, b uint32) uint32 {
	if math.MaxUint32-a < b {
		return math.MaxUint32
	}
	return a + b
}

func saturatingMul32(a, b uint32) uint32 {
	p := uint64(a) * uint64(b)
	if p > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(p)
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func asUint64(v any) (uint64, bool) {
	switch n := v.(type) {
	case json.Number:
		s := n.String()
		if s == "" || s[0] == '-' {
			return 0, false
		}
		u, err := strconv.ParseUint(s, 10, 64)
		return u, err == nil
	case uint:
		return uint64(n), true
	case uint8:
		return uint64(n), true
	case uint16:
		return uint64(n), true
	case uint32:
		return uint64(n), true
	case uint64:
		return n, true
	case int:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int8:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int16:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int32:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int64:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || math.Trunc(n) != n || n >= float64(uint64(1)<<53) {
			return 0, false
		}
		return uint64(n), true
	default:
		return 0, false
	}
}

func asUint32(v any) (uint32, bool) {
	u, ok := asUint64(v)
	if !ok || u > math.MaxUint32 {
		return 0, false
	}
	return uint32(u), true
}
