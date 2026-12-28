// Package schedule evaluates v1 timers against a caller-supplied local clock.
// It never starts a timer, sends a reminder or dispatches a job on its own.
package schedule

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

func applies(t model.Timer, date time.Time) bool {
	weekday := (int(date.Weekday()) + 6) % 7 // v1 starts with Monday.
	return t.Enabled && t.Days[weekday] && (t.Last == nil || *t.Last != date.Format(time.DateOnly))
}

// Due matches only the current local minute. Missed minutes are not replayed.
func Due(t model.Timer, now time.Time) bool {
	return applies(t, now) && t.Time == now.Format("15:04")
}

// HasTasksFor checks the saved scope, independent of whether the timer is on.
// Per-task weekdays are evaluated later, against the game's server calendar.
func HasTasksFor(p model.Profile, t model.Timer) bool {
	return slices.ContainsFunc(p.Tasks, t.Includes)
}

// Reminder returns at most one message per profile for the requested minute.
func Reminder(p model.Profile, now time.Time) (string, bool) {
	if p.ReminderMinutes == 0 {
		return "", false
	}
	when := now.Add(time.Duration(p.ReminderMinutes) * time.Minute)
	for _, t := range p.Timers {
		if Due(t, when) && HasTasksFor(p, t) {
			return fmt.Sprintf("%s 将在 %s 运行", p.Name, when.Format("15:04")), true
		}
	}
	return "", false
}

// Rust's next-run display compares local calendar fields (NaiveDateTime).
// UTC here is only a carrier for civil arithmetic, not a timezone conversion.
func civilMinute(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
}

// NextTimer includes the current minute and the same weekday next week.
// This is a display value. Claim always checks the actual clock with Due.
func NextTimer(t model.Timer, now time.Time) (time.Time, bool) {
	if !t.Enabled {
		return time.Time{}, false
	}
	clock, err := time.Parse("15:04", t.Time)
	if err != nil || clock.Format("15:04") != t.Time {
		return time.Time{}, false
	}
	minute := civilMinute(now)
	for days := 0; days <= 7; days++ {
		candidate := time.Date(now.Year(), now.Month(), now.Day()+days, clock.Hour(), clock.Minute(), 0, 0, time.UTC)
		if candidate.Before(minute) || !applies(t, candidate) {
			continue
		}
		y, m, d := candidate.Date()
		local := time.Date(y, m, d, clock.Hour(), clock.Minute(), 0, 0, now.Location())
		if !civilMinute(local).Equal(candidate) {
			// During a spring-forward gap no real instant has this display
			// time. Preserve the wall fields instead of inventing a later run.
			name, offset := now.Zone()
			local = time.Date(y, m, d, clock.Hour(), clock.Minute(), 0, 0, time.FixedZone(name, offset))
		} else if local.Before(now.Truncate(time.Minute)) {
			// In a repeated hour time.Date may choose the first occurrence.
			local = now.Truncate(time.Minute).Add(candidate.Sub(minute))
		}
		return local, true
	}
	return time.Time{}, false
}

// Next returns the earliest eligible local minute and profile name. Equal
// times keep the original profile order, regardless of the selected profile.
func Next(s *model.Settings, now time.Time) (time.Time, string, bool) {
	if s == nil {
		return time.Time{}, "", false
	}
	var at time.Time
	var name string
	found := false
	for _, p := range s.Profiles {
		for _, t := range p.Timers {
			when, ok := NextTimer(t, now)
			if ok && (!found || civilMinute(when).Before(civilMinute(at))) && HasTasksFor(p, t) {
				at, name, found = when, p.Name, true
			}
		}
	}
	return at, name, found
}

// Claim commits every due timer in one transaction, even when its explicit
// scope has become empty. The owner must serialize edits and claims. save must
// persist the supplied snapshot synchronously, without mutating it.
func Claim(s *model.Settings, now time.Time, save func(*model.Settings) error) ([]model.Profile, error) {
	if s == nil {
		return nil, errors.New("缺少定时配置")
	}
	var next *model.Settings
	var jobs []model.Profile
	for i, p := range s.Profiles {
		var due []int
		for j, t := range p.Timers {
			if Due(t, now) {
				due = append(due, j)
			}
		}
		if len(due) == 0 {
			continue
		}
		if next == nil {
			if save == nil {
				return nil, errors.New("缺少定时状态保存方法")
			}
			next = s.Clone()
		}
		for _, j := range due {
			timer := &next.Profiles[i].Timers[j]
			date := now.Format(time.DateOnly)
			timer.Last = &date
			if timer.Once {
				timer.Enabled = false
			}
		}
		if job := scheduledRun(p, due); len(job.Tasks) > 0 {
			jobs = append(jobs, job)
		}
	}
	if next == nil {
		return nil, nil
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}
	if err := save(next); err != nil {
		return nil, err
	}
	*s = *next
	return jobs, nil
}

// Merge timer selections, then traverse the user's queue once. Retain the
// original opt-ins for the resident service. Worker requests use WithoutPush.
func scheduledRun(p model.Profile, due []int) model.Profile {
	selected := map[string]bool{}
	all := false
	for _, i := range due {
		ids := p.Timers[i].TaskIDs
		if ids == nil {
			all = true
			break
		}
		for _, id := range *ids {
			selected[id] = true
		}
	}
	tasks := p.Tasks
	p.Tasks = []model.Task{}
	p.Timers = []model.Timer{}
	for _, task := range tasks {
		if task.Enabled && (all || selected[task.ID]) {
			p.Tasks = append(p.Tasks, task)
		}
	}
	return p.Clone()
}

// ScheduledActions omits power actions unless this profile explicitly opted
// in to them for scheduled runs. It never performs the actions.
func ScheduledActions(p model.Profile) model.Actions {
	actions := slices.Clone(p.AfterQueue)
	if !p.ScheduledPower {
		actions = slices.DeleteFunc(actions, func(a string) bool { return a == "sleep" || a == "shutdown" })
	}
	return actions
}
