package daily

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

func sampleSession(t time.Time, dropQty uint32) Session {
	end := t.Add(2 * time.Minute)
	drops := map[string]uint32{}
	if dropQty > 0 {
		drops["30012"] = dropQty
	}
	return Session{
		Stage:         "1-7",
		StartTime:     t.UTC(),
		EndTime:       &end,
		Times:         6,
		Rounds:        1,
		Sanity:        36,
		MedicinesUsed: 1,
		Drops:         drops,
	}
}

func TestV1CompatibilityAndPreserveBadFiles(t *testing.T) {
	home := t.TempDir()
	p1 := model.NewID()
	p2 := model.NewID()
	date := "2026-08-12"
	start := time.Date(2026, 8, 12, 1, 0, 0, 0, time.UTC)

	row := sampleSession(start, 5)
	if err := Save(home, p1, date, nil, row); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	dir, err := Directory(home, p1)
	if err != nil {
		t.Fatalf("Directory failed: %v", err)
	}
	file := filepath.Join(dir, date+".json")
	rawBytes, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	// Verify v1 camelCase JSON field names compatible with Rust & MaaWpfGui.
	var doc map[string]any
	if err := json.Unmarshal(rawBytes, &doc); err != nil {
		t.Fatalf("unmarshal v1 JSON: %v", err)
	}
	if doc["version"] != float64(1) {
		t.Fatalf("expected version=1, got %v", doc["version"])
	}
	sessions := doc["sessions"].([]any)
	first := sessions[0].(map[string]any)
	for _, key := range []string{
		"stage", "startTime", "endTime", "times", "rounds", "sanity",
		"medicinesUsed", "expiringMedicinesUsed", "stonesUsed", "drops",
	} {
		if _, ok := first[key]; !ok {
			t.Fatalf("missing v1 field %q in %s", key, string(rawBytes))
		}
	}

	rep1, err := LoadReport(home, p1, "Official", PeriodDay, date)
	if err != nil || rep1.Total.Times != 6 {
		t.Fatalf("unexpected report p1: rep=%+v err=%v", rep1, err)
	}
	rep2, err := LoadReport(home, p2, "Official", PeriodDay, date)
	if err != nil || rep2.Total.Times != 0 {
		t.Fatalf("expected empty isolated profile p2, got rep=%+v err=%v", rep2, err)
	}

	badPayloads := []string{
		"{",
		"{}",
		`{"version":2,"sessions":[]}`,
		`{"version":1}`,
		`{"version":1,"sessions":[{}]}`,
		`{"version":1,"sessions":[{"stage":"1-7\u0007","startTime":"2026-08-12T01:00:00Z","times":1,"sanity":6}]}`,
		`{"version":1,"sessions":[{"stage":"1-7","startTime":"2026-08-12T01:00:00Z","times":1,"sanity":6,"drops":{"":1}}]}`,
	}
	for _, raw := range badPayloads {
		if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Save(home, p1, date, nil, row); err == nil {
			t.Fatalf("expected Save to fail on bad file %q", raw)
		}
		got, err := os.ReadFile(file)
		if err != nil || string(got) != raw {
			t.Fatalf("bad file was modified: got %q want %q", string(got), raw)
		}
		month, err := LoadReport(home, p1, "Official", PeriodMonth, date)
		if err != nil {
			t.Fatalf("LoadReport should warn, not fail: %v", err)
		}
		if len(month.Warnings) != 1 || len(month.Sessions) != 0 {
			t.Fatalf("expected 1 warning and 0 sessions, got %d warnings", len(month.Warnings))
		}
	}
}

func TestImportWindowsV1PreservesOpenSessionAndDeduplicates(t *testing.T) {
	home := t.TempDir()
	profileID := model.NewID()
	date := "2026-08-12"
	start := time.Date(2026, 8, 12, 1, 0, 0, 0, time.UTC)

	row := sampleSession(start, 5)
	row.EndTime = nil
	slot := -1
	if err := Save(home, profileID, date, &slot, row); err != nil {
		t.Fatalf("Save open session: %v", err)
	}
	if slot != 0 {
		t.Fatalf("expected slot 0, got %d", slot)
	}

	importFile := filepath.Join(home, date+".json")
	winPayload := "\xef\xbb\xbf" + `{"version":1,"sessions":[{"stage":"1-7","startTime":"2026-08-12T15:00:00.0000000+08:00","endTime":"2026-08-12T15:03:00+08:00","times":6,"rounds":1,"sanity":36,"medicinesUsed":1,"expiringMedicinesUsed":2,"stonesUsed":3,"drops":{"30012":7}}]}`
	if err := os.WriteFile(importFile, []byte(winPayload), 0o600); err != nil {
		t.Fatal(err)
	}

	msg, err := Import(home, profileID, []string{importFile})
	if err != nil || !strings.Contains(msg, "导入 1 条") {
		t.Fatalf("first Import unexpected: msg=%q err=%v", msg, err)
	}
	msg2, err := Import(home, profileID, []string{importFile})
	if err != nil || !strings.Contains(msg2, "跳过 1 条") {
		t.Fatalf("second Import unexpected: msg=%q err=%v", msg2, err)
	}

	openRep, err := LoadReport(home, profileID, "Official", PeriodDay, date)
	if err != nil {
		t.Fatal(err)
	}
	if openRep.Total.Open != 1 {
		t.Fatalf("expected 1 open session, got %d", openRep.Total.Open)
	}
	if avg, ok := openRep.Total.Average(); !ok || avg != 180 {
		t.Fatalf("expected avg=180, got %d ok=%v", avg, ok)
	}
	if openRep.Total.Drops["30012"] != 12 {
		t.Fatalf("expected drops 12, got %d", openRep.Total.Drops["30012"])
	}

	row.Drops["30012"] = 8
	end := start.Add(2 * time.Minute)
	row.EndTime = &end
	if err := Save(home, profileID, date, &slot, row); err != nil {
		t.Fatalf("closing open session at slot %d failed: %v", slot, err)
	}

	rep, err := LoadReport(home, profileID, "Official", PeriodDay, date)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(rep.Sessions))
	}
	if rep.Total.Times != 12 || rep.Total.Rounds != 2 || rep.Total.Drops["30012"] != 15 {
		t.Fatalf("unexpected totals: %+v", rep.Total)
	}
	if avg, ok := rep.Total.Average(); !ok || avg != 150 {
		t.Fatalf("expected avg=150, got %d ok=%v", avg, ok)
	}
	if rep.Total.Medicine != 2 || rep.Total.Expiring != 2 || rep.Total.Stones != 3 {
		t.Fatalf("unexpected supplies: med=%d exp=%d stones=%d", rep.Total.Medicine, rep.Total.Expiring, rep.Total.Stones)
	}
	if rep.Buckets[5].Totals.Times != 6 || rep.Buckets[11].Totals.Times != 6 {
		t.Fatalf("unexpected hourly buckets: [5]=%d [11]=%d", rep.Buckets[5].Totals.Times, rep.Buckets[11].Totals.Times)
	}

	badName := filepath.Join(home, "settings.json")
	if err := os.WriteFile(badName, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(home, profileID, []string{badName}); err == nil {
		t.Fatalf("expected Import to reject non-date filename")
	}
}

func TestAverageCountsOnlyClosedSettledSessions(t *testing.T) {
	start := time.Date(2026, 8, 12, 1, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	var totals Totals
	totals.Add(Session{
		StartTime:  start,
		EndTime:    &end,
		StonesUsed: 1,
	})
	if _, ok := totals.Average(); ok {
		t.Fatalf("expected no average for zero-round session")
	}
	totals.Add(sampleSession(start, 4))
	if totals.Seconds != 180 || totals.Stones != 1 {
		t.Fatalf("unexpected totals: %+v", totals)
	}
	if avg, ok := totals.Average(); !ok || avg != 120 {
		t.Fatalf("expected avg=120, got %d ok=%v", avg, ok)
	}
}

func TestPeriodCalendarBoundaries(t *testing.T) {
	home := t.TempDir()
	id := model.NewID()
	leap := "2024-02-29"
	d := "2026-01-01"

	from, to, err := PeriodMonth.Range(leap)
	if err != nil || from != "2024-02-01" || to != leap {
		t.Fatalf("month leap range: %s..%s err=%v", from, to, err)
	}
	if next, err := PeriodMonth.Next(leap, true); err != nil || next != "2024-03-01" {
		t.Fatalf("month leap next: %s err=%v", next, err)
	}
	if prev, err := PeriodYear.Next(d, false); err != nil || prev != "2025-12-31" {
		t.Fatalf("year prev: %s err=%v", prev, err)
	}
	wFrom, wTo, err := PeriodWeek.Range(d)
	if err != nil || wFrom != "2025-12-29" || wTo != "2026-01-04" {
		t.Fatalf("week range: %s..%s err=%v", wFrom, wTo, err)
	}

	for _, day := range []string{leap, "2025-12-27", "2025-12-31", d, "2026-01-02"} {
		dt, _ := parseDate(day)
		if err := Save(home, id, day, nil, sampleSession(dt.Add(2*time.Hour), 2)); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		period   Period
		expected uint64
	}{
		{PeriodWeek, 3},
		{PeriodMonth, 2},
		{PeriodYear, 2},
		{PeriodAll, 4},
	}
	for _, tc := range cases {
		rep, err := LoadReport(home, id, "Official", tc.period, d)
		if err != nil {
			t.Fatalf("LoadReport(%v): %v", tc.period, err)
		}
		if rep.Total.Times != tc.expected*6 || uint64(rep.Days) != tc.expected {
			t.Fatalf("period %v: times=%d days=%d want %d", tc.period, rep.Total.Times, rep.Days, tc.expected)
		}
		var sum uint64
		for _, b := range rep.Buckets {
			if b.Label == "" {
				t.Fatalf("empty bucket label for period %v", tc.period)
			}
			sum += b.Totals.Times
		}
		if sum != tc.expected*6 {
			t.Fatalf("period %v: bucket sum=%d want %d", tc.period, sum, tc.expected*6)
		}
		if rep.Stages["1-7"].Drops["30012"] != 2*tc.expected {
			t.Fatalf("period %v: stage drops=%d", tc.period, rep.Stages["1-7"].Drops["30012"])
		}
		if tc.period == PeriodWeek {
			b := rep.Buckets[3]
			if !b.HasJump || b.JumpPeriod != PeriodDay || b.JumpDate != d {
				t.Fatalf("unexpected week bucket[3] jump: %+v", b)
			}
		}
		if tc.period == PeriodYear {
			if len(rep.Calendar) != 2 || rep.Calendar[d].Times != 6 || rep.Buckets[0].Totals.Times != 12 {
				t.Fatalf("unexpected year report: cal=%d jan=%d", len(rep.Calendar), rep.Buckets[0].Totals.Times)
			}
		}
	}
}

func TestRankingUsesAllSessionsIncludingZeroDrops(t *testing.T) {
	home := t.TempDir()
	id := model.NewID()
	start := time.Date(2024, 2, 27, 1, 0, 0, 0, time.UTC)

	add := func(stage string, offset int, qty, sanity uint32) {
		t.Helper()
		ts := start.AddDate(0, 0, offset)
		s := sampleSession(ts, qty)
		s.Stage = stage
		s.Sanity = sanity
		if qty == 0 {
			s.Drops = map[string]uint32{}
		}
		if err := Save(home, id, ts.Format(time.DateOnly), nil, s); err != nil {
			t.Fatal(err)
		}
	}

	for i := 0; i < 5; i++ {
		add("1-7", i, 6, 36)
		q := uint32(10)
		if i == 1 {
			q = 0
		}
		add("S2-5", i, q, 36)
		san := uint32(36)
		if i == 0 {
			san = 0
		}
		add("缺失", i, 5, san)
	}
	add("少量", 0, 3, 6)
	add("无掉落", 0, 0, 36)
	add("_INVALID_", 0, 10, 6)
	add("未来", 6, 90, 6)

	dir, err := Directory(home, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2024-01-01.json"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}

	last := start.AddDate(0, 0, 4).Format(time.DateOnly)
	rank, err := LoadRanking(home, id, "30012", last)
	if err != nil {
		t.Fatal(err)
	}
	if rank.Start != "2024-02-27" || rank.Skipped != 1 || len(rank.Rows) != 4 {
		t.Fatalf("unexpected rank meta: start=%q skipped=%d rows=%d", rank.Start, rank.Skipped, len(rank.Rows))
	}
	best := rank.Rows[0]
	if best.Stage != "1-7" || !best.Reliable() || best.RelativeError != 0 || best.PerItem != 6 {
		t.Fatalf("unexpected best row: %+v", best)
	}
	if rank.Rows[1].Stage != "少量" || rank.Rows[1].Reliable() {
		t.Fatalf("unexpected row[1]: %+v", rank.Rows[1])
	}
	b := rank.Rows[2]
	if b.Stage != "S2-5" || b.Count != 40 || b.Times != 30 || b.PerItem != 4.5 {
		t.Fatalf("unexpected S2-5 row: %+v", b)
	}
	if b.Reliable() || math.Abs(b.RelativeError-0.694) >= 1e-8 {
		t.Fatalf("unexpected S2-5 relErr=%v", b.RelativeError)
	}
	if !rank.Rows[3].MissingCost || rank.Rows[3].Reliable() {
		t.Fatalf("unexpected row[3]: %+v", rank.Rows[3])
	}

	emptyRank, err := LoadRanking(home, model.NewID(), "30012", last)
	if err != nil || len(emptyRank.Rows) != 0 {
		t.Fatalf("expected empty ranking for fresh profile: %+v err=%v", emptyRank, err)
	}

	year, err := LoadReport(home, id, "Official", PeriodYear, last)
	if err != nil {
		t.Fatal(err)
	}
	if year.Calendar["2024-02-29"].Times != 18 {
		t.Fatalf("expected 18 times on leap day, got %d", year.Calendar["2024-02-29"].Times)
	}
}

func TestPathSafetyAndNoSymlinks(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	badHomes := []string{"", "relative/path", "./local", "   ", home + "\x00bad"}
	for _, h := range badHomes {
		if _, err := Directory(h, model.NewID()); err == nil {
			t.Fatalf("expected Directory to reject home %q", h)
		}
		if _, err := Summary(h, model.NewID(), "Official", now, 7); err == nil {
			t.Fatalf("expected Summary to reject home %q", h)
		}
	}

	badIDs := []string{"", ".", "..", "../escape", "a/b", `a\b`, ".hidden", "id with space", "bad\x00id"}
	for _, id := range badIDs {
		if _, err := Directory(home, id); err == nil {
			t.Fatalf("expected Directory to reject profileID %q", id)
		}
		if _, err := Summary(home, id, "Official", now, 7); err == nil {
			t.Fatalf("expected Summary to reject profileID %q", id)
		}
		if err := Save(home, id, "2026-12-01", nil, sampleSession(now, 1)); err == nil {
			t.Fatalf("expected Save to reject profileID %q", id)
		}
	}

	// Symlinked home must be rejected.
	linkHome := filepath.Join(t.TempDir(), "sym-home")
	if err := os.Symlink(home, linkHome); err != nil {
		t.Fatal(err)
	}
	if _, err := Summary(linkHome, model.NewID(), "Official", now, 1); err == nil {
		t.Fatalf("expected symlinked home to be rejected")
	}

	// Symlinked daily file inside DailyReport must be rejected on read and write.
	pid := model.NewID()
	dir, err := ensureDailyDir(home, pid)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(outside, []byte(`{"version":1,"sessions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	symDay := filepath.Join(dir, "2026-12-01.json")
	if err := os.Symlink(outside, symDay); err != nil {
		t.Fatal(err)
	}
	if err := Save(home, pid, "2026-12-01", nil, sampleSession(now, 1)); err == nil {
		t.Fatalf("expected Save to reject symlinked day file")
	}
	rep, err := LoadReport(home, pid, "Official", PeriodDay, "2026-12-01")
	if err != nil || len(rep.Warnings) != 1 {
		t.Fatalf("expected warning on symlinked day file, got rep=%+v err=%v", rep, err)
	}
}

func TestConcurrentSavesAndAtomicWrite(t *testing.T) {
	home := t.TempDir()
	pid := model.NewID()
	date := "2026-12-01"
	base := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			s := sampleSession(base.Add(time.Duration(n)*time.Second), uint32(n+1))
			errs <- Save(home, pid, date, nil, s)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Save failed: %v", err)
		}
	}

	rep, err := LoadReport(home, pid, "Official", PeriodDay, date)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Sessions) != workers {
		t.Fatalf("expected %d sessions after concurrent writes, got %d", workers, len(rep.Sessions))
	}

	// Ensure no temporary atomic-write files are left behind.
	dir, _ := Directory(home, pid)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".daily-write-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestCrossProcessLockHelper(t *testing.T) {
	lockPath := os.Getenv("MAA_DAILY_TEST_LOCK_FILE")
	readyPath := os.Getenv("MAA_DAILY_TEST_READY_FILE")
	if lockPath == "" || readyPath == "" {
		return
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(readyPath, []byte("locked"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
}

func TestCrossProcessFlockBlocksUntilReleased(t *testing.T) {
	home := t.TempDir()
	pid := model.NewID()
	dir, err := ensureDailyDir(home, pid)
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, ".lock")
	readyPath := filepath.Join(home, "ready")

	cmd := exec.Command(os.Args[0], "-test.run=^TestCrossProcessLockHelper$")
	cmd.Env = append(os.Environ(),
		"MAA_DAILY_TEST_LOCK_FILE="+lockPath,
		"MAA_DAILY_TEST_READY_FILE="+readyPath,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start lock helper: %v", err)
	}
	defer cmd.Wait()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for child process to hold .lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	started := time.Now()
	now := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	if err := Save(home, pid, "2026-12-01", nil, sampleSession(now, 3)); err != nil {
		t.Fatalf("Save after cross-process lock failed: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 150*time.Millisecond {
		t.Fatalf("expected Save to block on child flock, finished too quickly in %v", elapsed)
	}
}
