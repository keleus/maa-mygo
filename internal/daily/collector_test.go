package daily

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
)

func fightEvent(taskID int, code int32, what string, details map[string]any) maacore.Event {
	data := map[string]any{
		"taskid":    json.Number(itoa(taskID)),
		"taskchain": "Fight",
		"subtask":   "ProcessTask",
		"what":      what,
	}
	if details != nil {
		data["details"] = details
	}
	return maacore.Event{Code: code, Data: data}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func stageDetails(code string, qty int) map[string]any {
	return map[string]any{
		"stage": map[string]any{"stageCode": code},
		"stats": []any{
			map[string]any{"itemId": "30012", "quantity": json.Number(itoa(qty))},
		},
	}
}

func loadGameDayReport(t *testing.T, home string, p model.Profile, at time.Time) *Report {
	t.Helper()
	client, _ := p.Device["client"].(string)
	rep, err := LoadReport(home, p.ID, client, PeriodDay, GameDay(at, client))
	if err != nil {
		t.Fatalf("LoadReport: %v", err)
	}
	return rep
}

func TestCollectorSettlementsAndCumulativeDropDeduplication(t *testing.T) {
	home := t.TempDir()
	p := model.BlankProfile("作战")
	base := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	now := base
	c := NewCollectorWithClock(home, p, func() time.Time { return now })

	step := func(offsetSec int, code int32, what string, details map[string]any) {
		t.Helper()
		now = base.Add(time.Duration(offsetSec) * time.Second)
		if err := c.Observe(fightEvent(1, code, what, details)); err != nil {
			t.Fatalf("Observe(%d, %s): %v", code, what, err)
		}
	}

	step(0, 10001, "", nil)
	step(1, 20003, "UseMedicine", map[string]any{"count": json.Number("2")})
	step(2, 20003, "FightTimes", map[string]any{"series": json.Number("6"), "sanity_cost": json.Number("36")})

	dir, _ := Directory(home, p.ID)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory should not exist before first settlement")
	}

	first := stageDetails("1-7", 5)
	first["cur_times"] = json.Number("4")
	step(60, 20003, "StageDrops", first)

	a := loadGameDayReport(t, home, p, base)
	if a.Total.Times != 4 || a.Total.Sanity != 24 || a.Total.Medicine != 2 || a.Total.Open != 1 {
		t.Fatalf("unexpected mid-session totals: %+v", a.Total)
	}

	step(61, 20003, "FightTimes", map[string]any{"series": json.Number("3"), "sanity_cost": json.Number("18")})
	// Cumulative stats replaces 5 with 8 (does not sum to 13).
	step(120, 20003, "StageDrops", stageDetails("", 8))
	step(121, 20003, "FightTimes", map[string]any{"series": json.Number("6"), "sanity_cost": json.Number("36"), "finished": true})
	step(123, 10002, "", nil)

	b := loadGameDayReport(t, home, p, base)
	if len(b.Sessions) != 1 || b.Sessions[0].Stage != "1-7" {
		t.Fatalf("unexpected sessions: %+v", b.Sessions)
	}
	if b.Total.Drops["30012"] != 8 {
		t.Fatalf("expected cumulative drop 8, got %d", b.Total.Drops["30012"])
	}
	if b.Total.Times != 7 || b.Total.Rounds != 2 || b.Total.Sanity != 42 || b.Total.Open != 0 {
		t.Fatalf("unexpected final totals: %+v", b.Total)
	}
	if avg, ok := b.Total.Average(); !ok || avg != 62 {
		t.Fatalf("expected avg=62, got %d ok=%v", avg, ok)
	}
}

func TestCollectorSwitchedStagesAndSuppliesAndFurniture(t *testing.T) {
	home := t.TempDir()
	p := model.BlankProfile("作战")
	base := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	now := base
	c := NewCollectorWithClock(home, p, func() time.Time { return now })

	step := func(offsetSec int, code int32, what string, details map[string]any) {
		t.Helper()
		now = base.Add(time.Duration(offsetSec) * time.Second)
		if err := c.Observe(fightEvent(1, code, what, details)); err != nil {
			t.Fatalf("Observe(%d, %s): %v", code, what, err)
		}
	}

	step(0, 10001, "", nil)
	step(2, 20003, "StageDrops", stageDetails("1-7", 6))
	step(3, 20003, "UseMedicine", map[string]any{"count": 1, "is_expiring": true})
	step(4, 20001, "", map[string]any{"task": "StoneConfirm"})
	step(5, 20003, "FightTimes", map[string]any{"series": 2, "sanity_cost": 36})
	step(10, 20003, "StageDrops", stageDetails("2-1", 3))
	step(11, 20003, "StageDrops", map[string]any{
		"drops": []any{map[string]any{"itemId": "furni", "itemName": "furni", "quantity": 1}},
	})
	step(13, 20003, "UseMedicine", map[string]any{"count": 2})
	step(15, 10004, "", nil)

	b := loadGameDayReport(t, home, p, base)
	if len(b.Sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(b.Sessions))
	}
	wantEnd := base.Add(5 * time.Second)
	if b.Sessions[0].EndTime == nil || !b.Sessions[0].EndTime.Equal(wantEnd) {
		t.Fatalf("unexpected first session endTime: %v want %v", b.Sessions[0].EndTime, wantEnd)
	}
	if b.Sessions[0].StonesUsed != 0 || b.Sessions[0].ExpiringMedicinesUsed != 0 {
		t.Fatalf("supplies before stage switch must belong to new stage: %+v", b.Sessions[0])
	}
	if b.Sessions[1].Times != 3 || b.Sessions[1].Sanity != 36 || b.Sessions[1].StonesUsed != 1 {
		t.Fatalf("unexpected second session: %+v", b.Sessions[1])
	}
	if b.Total.Expiring != 1 || b.Total.Medicine != 2 || b.Total.Stones != 1 {
		t.Fatalf("unexpected supply totals: %+v", b.Total)
	}
	if b.Total.Drops["30012"] != 9 || b.Total.Drops["3401"] != 1 {
		t.Fatalf("unexpected drops: %+v", b.Total.Drops)
	}
}

func TestCollectorSkipsEmptyChainsOtherChainsAndFlushesOnClose(t *testing.T) {
	home := t.TempDir()
	p := model.BlankProfile("作战")
	now := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	c := NewCollectorWithClock(home, p, func() time.Time { return now })
	var published []Session
	c.OnSession = func(s Session) { published = append(published, s) }

	if err := c.Observe(fightEvent(1, 10001, "", nil)); err != nil {
		t.Fatal(err)
	}
	other := fightEvent(1, 20003, "StageDrops", stageDetails("1-7", 9))
	other.Data["taskchain"] = "Copilot"
	if err := c.Observe(other); err != nil {
		t.Fatal(err)
	}
	if err := c.Observe(fightEvent(2, 20003, "StageDrops", stageDetails("1-7", 5))); err != nil {
		t.Fatal(err)
	}
	if err := c.Observe(fightEvent(1, 20003, "FightTimes", map[string]any{"sanity_cost": 36, "series": 6})); err != nil {
		t.Fatal(err)
	}
	if err := c.Observe(fightEvent(1, 10000, "", nil)); err != nil {
		t.Fatal(err)
	}

	dir, _ := Directory(home, p.ID)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("empty chain should not create DailyReport directory")
	}

	if err := c.Observe(fightEvent(3, 10001, "", nil)); err != nil {
		t.Fatal(err)
	}
	if err := c.Observe(fightEvent(3, 20003, "UseMedicine", map[string]any{"count": 2})); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Second)
	if err := c.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	// Second Close is a safe no-op.
	if err := c.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if len(published) != 1 || published[0].MedicinesUsed != 2 || published[0].EndTime == nil {
		t.Fatalf("expected just one finalized refill: %+v", published)
	}

	b := loadGameDayReport(t, home, p, now)
	if b.Total.Medicine != 2 || b.Total.Times != 0 || b.Total.Sanity != 0 || b.Total.Open != 0 {
		t.Fatalf("unexpected Close totals: %+v", b.Total)
	}
}

func TestCollectorRolloverAcross04ServerReset(t *testing.T) {
	servers := []struct {
		client    string
		resetHour int
	}{
		{"Official", 20},
		{"Bilibili", 20},
		{"YoStarJP", 19},
		{"YoStarKR", 19},
		{"YoStarEN", 11},
	}

	for _, sv := range servers {
		t.Run(sv.client, func(t *testing.T) {
			home := t.TempDir()
			p := model.BlankProfile("跨日")
			p.Device["client"] = sv.client
			reset := time.Date(2026, 12, 1, sv.resetHour, 0, 0, 0, time.UTC)
			now := reset
			c := NewCollectorWithClock(home, p, func() time.Time { return now })
			var published []Session
			c.OnSession = func(s Session) { published = append(published, s) }

			step := func(offsetSec int, code int32, what string, details map[string]any) {
				t.Helper()
				now = reset.Add(time.Duration(offsetSec) * time.Second)
				if err := c.Observe(fightEvent(1, code, what, details)); err != nil {
					t.Fatalf("Observe: %v", err)
				}
			}

			step(-120, 10001, "", nil)
			step(-50, 20003, "FightTimes", map[string]any{"series": 2, "sanity_cost": 12})
			step(10, 20003, "StageDrops", stageDetails("1-7", 3))
			step(15, 20003, "FightTimes", map[string]any{"series": 2, "sanity_cost": 12})
			step(60, 20003, "StageDrops", stageDetails("1-7", 6))
			step(90, 20003, "StageDrops", stageDetails("1-7", 8))
			step(91, 10002, "", nil)
			if len(published) != 2 || published[0].Drops["30012"] != 3 || published[1].Drops["30012"] != 5 ||
				published[0].Times != 2 || published[1].Times != 3 {
				t.Fatalf("expected each finalized session once: %+v", published)
			}

			yesterday := loadGameDayReport(t, home, p, reset.Add(-time.Minute))
			today := loadGameDayReport(t, home, p, reset)
			if yesterday.Total.Drops["30012"] != 3 || today.Total.Drops["30012"] != 5 {
				t.Fatalf("drops mismatch: yesterday=%d today=%d", yesterday.Total.Drops["30012"], today.Total.Drops["30012"])
			}
			if yesterday.Total.Times != 2 || today.Total.Times != 3 {
				t.Fatalf("times mismatch: yesterday=%d today=%d", yesterday.Total.Times, today.Total.Times)
			}
			if today.Buckets[0].Totals.Times != 3 {
				t.Fatalf("expected 04:00 bucket[0] times=3, got %d", today.Buckets[0].Totals.Times)
			}
		})
	}
}

func TestNewCollectorInvalidPathReturnsErrorWithoutTouchingDisk(t *testing.T) {
	p := model.BlankProfile("bad")
	c := NewCollector("relative-home", p)
	if err := c.Observe(fightEvent(1, 10001, "", nil)); err == nil {
		t.Fatalf("expected Observe to fail on relative home")
	}
	if err := c.Close(); err == nil {
		t.Fatalf("expected Close to fail on relative home")
	}

	home := t.TempDir()
	p.ID = "../escape"
	c2 := NewCollector(home, p)
	if err := c2.Observe(fightEvent(1, 10001, "", nil)); err == nil {
		t.Fatalf("expected Observe to fail on traversal profileID")
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid collector should not create files, got %v err=%v", entries, err)
	}
}

func TestSummaryChineseTextAndDayOrdering(t *testing.T) {
	home := t.TempDir()
	p := model.BlankProfile("总结")
	p.Device["client"] = "Official"

	// 2026-12-03 03:30 UTC+8 (= 2026-12-02 19:30 UTC) still belongs to game day 2026-12-02!
	beforeReset := time.Date(2026, 12, 2, 19, 30, 0, 0, time.UTC)
	emptyLines, err := Summary(home, p.ID, "Official", beforeReset, 3)
	if err != nil {
		t.Fatalf("empty Summary: %v", err)
	}
	if len(emptyLines) != 1 || !strings.Contains(emptyLines[0], "2026-11-30 至 2026-12-02") || !strings.Contains(emptyLines[0], "暂无作战记录") {
		t.Fatalf("unexpected empty summary: %v", emptyLines)
	}

	// Record sessions on 2026-12-02 (today), 2026-11-30 (within 3 days), and 2026-11-29 (outside 3 days).
	saveAt := func(ts time.Time, stage string, times, sanity, med, exp, stones uint32, drops map[string]uint32) {
		t.Helper()
		end := ts.Add(90 * time.Second)
		s := Session{
			Stage:                 stage,
			StartTime:             ts,
			EndTime:               &end,
			Times:                 times,
			Rounds:                1,
			Sanity:                sanity,
			MedicinesUsed:         med,
			ExpiringMedicinesUsed: exp,
			StonesUsed:            stones,
			Drops:                 drops,
		}
		if err := Save(home, p.ID, GameDay(ts, "Official"), nil, s); err != nil {
			t.Fatal(err)
		}
	}

	saveAt(time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC), "1-7", 6, 36, 1, 1, 0, map[string]uint32{"30012": 8})
	saveAt(time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC), "CE-6", 4, 144, 0, 0, 1, map[string]uint32{"30012": 2, "3401": 1})
	saveAt(time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC), "LS-6", 5, 180, 0, 0, 0, map[string]uint32{"2004": 15})

	// Put a damaged file on 2026-12-01 to verify warning without aborting.
	dir, _ := Directory(home, p.ID)
	if err := os.WriteFile(filepath.Join(dir, "2026-12-01.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}

	lines, err := Summary(home, p.ID, "Official", beforeReset, 3)
	if err != nil {
		t.Fatalf("Summary failed: %v", err)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(lines[0], "近 3 天作战统计（2026-11-30 至 2026-12-02，有记录 2 天）") {
		t.Fatalf("unexpected header: %s", lines[0])
	}
	if !strings.Contains(lines[0], "实际 10 场（2 次结算）") || !strings.Contains(lines[0], "消耗理智 180") {
		t.Fatalf("header totals wrong: %s", lines[0])
	}
	if !strings.Contains(lines[0], "理智药 2（含临期 1）") || !strings.Contains(lines[0], "源石 1") {
		t.Fatalf("header supplies wrong: %s", lines[0])
	}
	if !strings.HasPrefix(lines[1], "2026-12-02 ·") || !strings.HasPrefix(lines[2], "2026-11-30 ·") {
		t.Fatalf("expected newest-to-oldest ordering, got:\n%s", joined)
	}
	if strings.Contains(joined, "2026-11-29") || strings.Contains(joined, "LS-6") {
		t.Fatalf("out-of-range day leaked into 3-day summary:\n%s", joined)
	}
	if !strings.Contains(joined, "累计掉落 · 30012×10、3401×1") {
		t.Fatalf("missing cumulative drops line:\n%s", joined)
	}
	if !strings.Contains(joined, "提示 · 2026-12-01") {
		t.Fatalf("missing damaged-file warning:\n%s", joined)
	}

	// Single day (and days <= 0 defaults to current game day).
	oneDay, err := Summary(home, p.ID, "Official", beforeReset, 0)
	if err != nil {
		t.Fatalf("single-day Summary failed: %v", err)
	}
	if !strings.HasPrefix(oneDay[0], "2026-12-02 作战统计 ·") || !strings.Contains(oneDay[0], "实际 6 场") {
		t.Fatalf("unexpected single-day summary: %v", oneDay)
	}
}
