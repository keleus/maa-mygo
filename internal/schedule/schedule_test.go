package schedule

import (
	"bytes"
	"errors"
	"slices"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/keleus/maa-mygo/internal/model"
)

var china = time.FixedZone("UTC+8", 8*60*60)

func monday(hour, minute int) time.Time {
	return time.Date(2026, 12, 28, hour, minute, 35, 999, china)
}

func timer(clock string, ids ...string) model.Timer {
	t := model.NewTimer(clock)
	t.Enabled = true
	if ids != nil {
		t.TaskIDs = &ids
	}
	return t
}

func saveOK(*model.Settings) error { return nil }

func encode(t *testing.T, s *model.Settings) []byte {
	t.Helper()
	data, err := model.Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestClaimCommitsBeforeDispatchAndDoesNotReplay(t *testing.T) {
	now := monday(8, 0)
	s := model.Default()
	p := &s.Profiles[0]
	a, b, c, disabled := p.Tasks[0].ID, p.Tasks[3].ID, p.Tasks[5].ID, p.Tasks[4].ID
	p.Tasks[3].Days[0] = false // The server calendar is a later execution step.
	p.Timers = []model.Timer{
		timer("08:00", c, b, disabled), timer("08:00", b, a), timer("12:00"),
	}
	p.Timers[0].Once = true
	p.Push["bark"] = map[string]any{"enabled": true, "target": "initial"}
	p.Tasks[0].Params["nested"] = []any{map[string]any{"value": "saved"}}
	second := p.Duplicate("夜间")
	second.Timers = []model.Timer{timer("08:00"), timer("08:00")}
	for i := range second.Timers {
		second.Timers[i].Once = true
	}
	s.Profiles = append(s.Profiles, second)
	s.Selected = 1
	before := encode(t, s)
	var disk []byte
	writes := 0
	jobs, err := Claim(s, now, func(candidate *model.Settings) error {
		writes++
		if !bytes.Equal(before, encode(t, s)) {
			t.Fatal("live state changed before commit")
		}
		for _, q := range candidate.Profiles {
			for _, clock := range q.Timers {
				if clock.Time == "12:00" {
					if clock.Last != nil {
						t.Fatal("unrelated timer changed")
					}
					continue
				}
				if clock.Last == nil || *clock.Last != "2026-12-28" || clock.Enabled == clock.Once {
					t.Fatal("incomplete claim transaction")
				}
			}
		}
		disk = encode(t, candidate)
		return nil
	})
	if err != nil || len(jobs) != 2 || writes != 1 || !bytes.Equal(disk, encode(t, s)) {
		t.Fatal("claims were not committed together")
	}
	if jobs[0].ID != s.Profiles[0].ID || jobs[1].ID != second.ID || len(jobs[0].Timers) != 0 || len(jobs[1].Timers) != 0 ||
		len(jobs[1].Tasks) != 5 || len(s.Profiles[0].Tasks) != 7 {
		t.Fatal("incorrect dispatch order or queue snapshot")
	}
	var got []string
	for _, task := range jobs[0].Tasks {
		got = append(got, task.ID)
	}
	if !slices.Equal(got, []string{a, b, c}) || jobs[0].Tasks[1].Days[0] {
		t.Fatal("incorrect union, queue order or disabled state")
	}
	s.Profiles[0].Tasks[0].Params["nested"].([]any)[0].(map[string]any)["value"] = "changed"
	s.Profiles[0].Push["bark"].(map[string]any)["target"] = "changed"
	if jobs[0].Tasks[0].Params["nested"].([]any)[0].(map[string]any)["value"] != "saved" ||
		jobs[0].Push["bark"].(map[string]any)["target"] != "initial" || len(jobs[0].WithoutPush().Push) != 0 {
		t.Fatal("snapshot shares mutable settings or lost push opt-ins")
	}
	// Simulate exiting after the successful save, before enqueueing any jobs.
	reloaded, err := model.Decode(disk)
	if err != nil {
		t.Fatal(err)
	}
	for _, current := range []*model.Settings{s, reloaded} {
		again, err := Claim(current, now.Add(5*time.Second), func(*model.Settings) error { t.Fatal("duplicate write"); return nil })
		if err != nil || len(again) > 0 {
			t.Fatal("repeated a claimed minute")
		}
	}
	again, err := Claim(reloaded, now.AddDate(0, 0, 1), saveOK)
	if err != nil || len(again) != 1 || len(again[0].Tasks) != 2 || again[0].Tasks[0].ID != a || again[0].Tasks[1].ID != b {
		t.Fatal("one-shot selection returned the next day")
	}
}

func TestFailedClaimIsRetryableAndNeverDispatched(t *testing.T) {
	now := monday(8, 0)
	s := model.Default()
	s.Profiles[0].Timers = []model.Timer{timer("08:00"), timer("08:00")}
	s.Profiles[0].Timers[0].Once = true
	before := encode(t, s)
	failure := errors.New("simulated failed save")
	jobs, err := Claim(s, now, func(next *model.Settings) error {
		if next.Profiles[0].Timers[0].Enabled || next.Profiles[0].Timers[1].Last == nil {
			t.Fatal("callback received unclaimed state")
		}
		return failure
	})
	if !errors.Is(err, failure) || len(jobs) > 0 || !bytes.Equal(before, encode(t, s)) {
		t.Fatal("failed save dispatched jobs or changed state")
	}
	if jobs, err := Claim(s, now, nil); err == nil || len(jobs) > 0 || !bytes.Equal(before, encode(t, s)) {
		t.Fatal("missing save function dispatched jobs")
	}
	if jobs, err := Claim(s, now.Add(time.Second), saveOK); err != nil || len(jobs) != 1 {
		t.Fatal("retry after a failed save was blocked")
	}
	s.Profiles[0].Timers = []model.Timer{timer("08:00")}
	s.UpdateHours = 0
	jobs, err = Claim(s, now, func(*model.Settings) error { t.Fatal("invalid state reached persistence"); return nil })
	if err == nil || len(jobs) > 0 || s.Profiles[0].Timers[0].Last != nil {
		t.Fatal("invalid claim committed")
	}
}

func TestEmptyScopesAreClaimedWithoutJobs(t *testing.T) {
	now := monday(8, 0)
	for _, ids := range [][]string{{}, {model.NewID()}, nil} {
		s := model.Default()
		p := &s.Profiles[0]
		if ids == nil {
			for i := range p.Tasks {
				p.Tasks[i].Enabled = false
			}
		}
		p.Timers = []model.Timer{timer("08:00", ids...)}
		p.Timers[0].Once = true
		p.ReminderMinutes = 5
		if HasTasksFor(*p, p.Timers[0]) {
			t.Fatal("empty scope matched a task")
		}
		if _, _, ok := Next(s, now); ok {
			t.Fatal("advertised empty schedule")
		}
		if _, ok := Reminder(*p, now.Add(-5*time.Minute)); ok {
			t.Fatal("reminded about empty schedule")
		}
		writes := 0
		jobs, err := Claim(s, now, func(*model.Settings) error { writes++; return nil })
		clock := s.Profiles[0].Timers[0]
		if err != nil || len(jobs) > 0 || writes != 1 || clock.Enabled || clock.Last == nil {
			t.Fatal("empty claim must still consume the one-shot timer")
		}
	}
}

func TestLocalMinuteWeekdaysAndNoCatchUp(t *testing.T) {
	now := monday(0, 2)
	clock := timer("00:02")
	clock.Days = [7]bool{true}
	if !Due(clock, now) || Due(clock, now.UTC()) || Due(clock, now.Add(time.Minute)) || Due(clock, now.AddDate(0, 0, 1)) {
		t.Fatal("used wrong local minute/day")
	}
	if next, ok := NextTimer(clock, now); !ok || !next.Equal(now.Truncate(time.Minute)) || next.Location() != now.Location() {
		t.Fatal("current minute not included")
	}
	today := now.Format(time.DateOnly)
	clock.Last = &today
	if Due(clock, now) {
		t.Fatal("already claimed today")
	}
	if next, ok := NextTimer(clock, now); !ok || next.Format("2006-01-02 15:04") != "2027-01-04 00:02" {
		t.Fatal("did not wrap to next Monday")
	}
	clock.Last = nil
	s := model.Default()
	s.Profiles[0].Timers = []model.Timer{clock}
	if jobs, err := Claim(s, now.Add(time.Minute), nil); err != nil || len(jobs) != 0 || s.Profiles[0].Timers[0].Last != nil {
		t.Fatal("replayed a missed timer")
	}
	jobs, err := Claim(s, now, saveOK)
	if err != nil || len(jobs) != 1 || *s.Profiles[0].Timers[0].Last != "2026-12-28" {
		t.Fatal("stored UTC date instead of local date")
	}
	for _, v := range []string{"25:01", "8:00", "00:61", "08:00:00"} {
		if _, ok := NextTimer(timer(v), now); ok {
			t.Errorf("invalid next minute %s", v)
		}
	}
	clock.Days = [7]bool{}
	if _, ok := NextTimer(clock, now); ok {
		t.Fatal("timer without any weekday has an occurrence")
	}
}

func TestReminderCrossesMidnightAndNextBreaksTiesByProfileOrder(t *testing.T) {
	now := monday(0, 2).Add(-5 * time.Minute)
	s := model.Default()
	p := &s.Profiles[0]
	p.Name = "早班"
	clock := timer("00:02")
	clock.Days = [7]bool{true}
	p.Timers = []model.Timer{clock, clock}
	if _, ok := Reminder(*p, now); ok {
		t.Fatal("reminders default on")
	}
	p.ReminderMinutes = 5
	if msg, ok := Reminder(*p, now); !ok || msg != "早班 将在 00:02 运行" {
		t.Fatalf("unexpected reminder %q", msg)
	}
	if _, ok := Reminder(*p, now.AddDate(0, 0, 1)); ok {
		t.Fatal("wrong reminder weekday")
	}
	other := p.Duplicate("次班")
	other.Timers = []model.Timer{timer("00:02"), timer("00:01"), model.NewTimer("23:58")}
	s.Profiles = append(s.Profiles, other)
	s.Selected = 1
	if next, name, ok := Next(s, now); !ok || name != "次班" || next.Format("15:04") != "00:01" {
		t.Fatal("wrong earliest timer")
	}
	s.Profiles[1].Timers[1].TaskIDs = &[]string{}
	if _, name, ok := Next(s, now); !ok || name != "早班" {
		t.Fatal("tie did not preserve profile order")
	}
	date := "2026-12-28"
	for i := range s.Profiles[0].Timers {
		s.Profiles[0].Timers[i].Last = &date
	}
	if _, ok := Reminder(s.Profiles[0], now); ok {
		t.Fatal("reminded after date was already claimed")
	}
}

func TestDSTGapAndRepeatedMinute(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, 3, 8, 1, 59, 0, 0, loc)
	clock := timer("02:30")
	if next, ok := NextTimer(clock, before); !ok || next.Format("2006-01-02 15:04") != "2026-03-08 02:30" {
		t.Fatal("display did not preserve the Rust civil minute")
	}
	after := before.Add(31 * time.Minute)
	if Due(clock, after) {
		t.Fatal("a missing local minute must never run at 03:30")
	}
	if next, ok := NextTimer(clock, after); !ok || next.Format("2006-01-02 15:04") != "2026-03-09 02:30" {
		t.Fatal("wrong next day after DST change")
	}

	first := time.Date(2026, 11, 1, 5, 30, 10, 0, time.UTC).In(loc)
	second := first.Add(time.Hour)
	s := model.Default()
	s.Profiles[0].Timers = []model.Timer{timer("01:30")}
	if next, ok := NextTimer(s.Profiles[0].Timers[0], second); !ok || !next.Equal(second.Truncate(time.Minute)) {
		t.Fatal("returned an already elapsed occurrence")
	}
	if jobs, err := Claim(s, first, saveOK); err != nil || len(jobs) != 1 {
		t.Fatal("first occurrence did not run")
	}
	if jobs, err := Claim(s, second, nil); err != nil || len(jobs) != 0 {
		t.Fatal("fallback repeated the same local date")
	}
}

func TestPowerActionsRequireScheduledConsent(t *testing.T) {
	for _, power := range []string{"sleep", "shutdown"} {
		p := model.BlankProfile("模拟")
		p.AfterQueue = model.Actions{"close_game", "close_emulator", power}
		if actions := ScheduledActions(p); !slices.Equal(actions, p.AfterQueue[:2]) || p.AfterQueue[2] != power {
			t.Fatal("power action was implicitly approved or manual setting changed")
		}
		p.ScheduledPower = true
		actions := ScheduledActions(p)
		if !slices.Equal(actions, p.AfterQueue) {
			t.Fatal("explicit consent lost")
		}
		actions[0] = "changed"
		if p.AfterQueue[0] != "close_game" {
			t.Fatal("action snapshot aliases settings")
		}
	}
}
