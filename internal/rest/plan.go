// Package rest schedules and verifies one-shot dorm revisits.
// A revisit belongs to the original device and task; the resident queue
// never sleeps or alters the user's recurring timers.
package rest

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/schedule"
)

// Prefix marks serialized rest plans emitted by a worker process.
const Prefix = "@maamac:rest:"

// Plan describes a pending dorm revisit batch derived from observed bed timers.
type Plan struct {
	Task         string      `json:"task"`
	At           time.Time   `json:"at"`
	Waiting      int         `json:"waiting"`
	Beds         int         `json:"beds"`
	Rooms        int         `json:"rooms"`
	Ready        []time.Time `json:"ready"`
	LastRotation *time.Time  `json:"last_rotation"`
}

// Enabled reports whether task has explicitly opted in to smart rest with Dorm.
func Enabled(t model.Task) bool {
	if t.Kind != "Infrast" || !t.Enabled || t.Params == nil {
		return false
	}
	if smart, ok := t.Params["smart_rest"].(bool); !ok || !smart {
		return false
	}
	return hasDorm(t.Params["facility"])
}

func hasDorm(v any) bool {
	switch a := v.(type) {
	case []string:
		return slices.Contains(a, "Dorm")
	case []any:
		for _, item := range a {
			if s, ok := item.(string); ok && s == "Dorm" {
				return true
			}
		}
	}
	return false
}

// BuildPlan chooses the earliest revisit time from observed bed completion times.
// It uses a fixed one-hour window from the first completion (never a sliding
// window) and stops as soon as waiting demand is met, keeping simultaneous ties.
func BuildPlan(task string, waiting int, times []time.Time) (*Plan, bool) {
	if waiting <= 0 || len(times) == 0 {
		return nil, false
	}
	sorted := make([]time.Time, len(times))
	for i, t := range times {
		sorted[i] = normalizeTime(t)
	}
	slices.SortFunc(sorted, time.Time.Compare)

	end := sorted[0].Add(time.Hour)
	count := sort.Search(len(sorted), func(i int) bool {
		return sorted[i].After(end)
	})
	if count > waiting {
		count = waiting
	}
	at := sorted[count-1]
	rooms := len(sorted) / 5

	ready := make([]time.Time, 0, len(sorted))
	for _, t := range sorted {
		if !t.After(at) {
			ready = append(ready, t)
		}
	}
	return &Plan{
		Task:         task,
		At:           at,
		Waiting:      waiting,
		Beds:         len(ready),
		Rooms:        rooms,
		Ready:        ready,
		LastRotation: nil,
	}, true
}

// Cutoff returns the start of the 30-minute safety window before the next
// eligible recurring timer across all profiles, in UTC.
func Cutoff(s *model.Settings, now time.Time) *time.Time {
	when, _, ok := schedule.Next(s, now.In(time.Local))
	if !ok || when.Location() != time.Local {
		return nil
	}
	limit := normalizeTime(when.Add(-30 * time.Minute))
	return &limit
}

// AvoidTimers adjusts At and Beds to the latest real completion in Ready that
// does not fall inside a recurring timer's safety window. It preserves Ready so
// later timer edits can restore a larger batch.
func (p *Plan) AvoidTimers(s *model.Settings, now time.Time) bool {
	if p == nil {
		return false
	}
	now = normalizeTime(now)
	candidates := p.Ready
	for len(candidates) > 0 {
		at := normalizeTime(candidates[len(candidates)-1])
		// Advancing a batch must not turn a failed swap into an immediate retry.
		if p.LastRotation != nil && !at.After(*p.LastRotation) {
			return false
		}
		start := at
		if now.After(start) {
			start = now
		}
		if limit := Cutoff(s, start); limit != nil && !start.Before(*limit) {
			if !now.Before(*limit) {
				return false
			}
			cut := sort.Search(len(candidates), func(i int) bool {
				return !candidates[i].Before(*limit)
			})
			candidates = candidates[:cut]
			continue
		}
		p.At = at
		p.Beds = len(candidates)
		return true
	}
	return false
}

// Revisit binds a validated Plan to one unchanged profile device and Infrast task.
type Revisit struct {
	Profile string
	Device  map[string]any
	Plan    Plan
	params  []byte
}

// NewRevisit validates plan against source profile p and snapshots the bound
// device and task parameters.
func NewRevisit(p model.Profile, plan Plan) (*Revisit, error) {
	if plan.Rooms < 1 || plan.Rooms > 4 ||
		plan.Beds <= 0 ||
		plan.Beds != len(plan.Ready) ||
		plan.Beds > plan.Rooms*5 ||
		!isSortedTimes(plan.Ready) ||
		!plan.Ready[len(plan.Ready)-1].Equal(plan.At) ||
		plan.Waiting <= 0 {
		return nil, errors.New("智能休息计划无效")
	}
	var matched *model.Task
	for i := range p.Tasks {
		t := &p.Tasks[i]
		if t.ID == plan.Task && Enabled(*t) {
			matched = t
			break
		}
	}
	if matched == nil {
		return nil, errors.New("未找到已启用智能休息的基建任务")
	}
	deviceCopy := p.Clone().Device
	if _, err := canonicalJSON(deviceCopy); err != nil {
		return nil, errors.New("设备配置无法序列化")
	}
	paramsJSON, err := canonicalJSON(matched.Params)
	if err != nil {
		return nil, errors.New("任务参数无法序列化")
	}

	planCopy := clonePlan(plan)
	return &Revisit{
		Profile: p.ID,
		Device:  deviceCopy,
		Plan:    planCopy,
		params:  paramsJSON,
	}, nil
}

// Source resolves the still-matching profile and task for r before expiry.
func (r *Revisit) Source(s *model.Settings, now time.Time) (*model.Profile, *model.Task, bool) {
	if r == nil || s == nil {
		return nil, nil, false
	}
	if now.After(r.Plan.At.Add(time.Hour)) {
		return nil, nil, false
	}
	expectedDevice, err := canonicalJSON(r.Device)
	if err != nil {
		return nil, nil, false
	}
	for i := range s.Profiles {
		p := &s.Profiles[i]
		if p.ID != r.Profile {
			continue
		}
		gotDevice, err := canonicalJSON(p.Device)
		if err != nil || !bytes.Equal(gotDevice, expectedDevice) {
			continue
		}
		for j := range p.Tasks {
			t := &p.Tasks[j]
			if t.ID != r.Plan.Task || !Enabled(*t) {
				continue
			}
			gotParams, err := canonicalJSON(t.Params)
			if err != nil || !bytes.Equal(gotParams, r.params) {
				continue
			}
			return p, t, true
		}
	}
	return nil, nil, false
}

// Job constructs an isolated one-task profile for executing the revisit.
// It never inherits StartUp, timers, completion actions, notifications, or push targets.
func (r *Revisit) Job(s *model.Settings, now time.Time) (model.Profile, bool) {
	p, task, ok := r.Source(s, now)
	if !ok {
		return model.Profile{}, false
	}
	job := model.BlankProfile(p.Name)
	job.ID = p.ID
	job.Device = p.Clone().Device
	job.BackHome = p.BackHome
	job.RunLimitMinutes = p.RunLimitMinutes
	taskCopy := task.Clone()
	taskCopy.Days = [7]bool{true, true, true, true, true, true, true}
	job.Tasks = []model.Task{taskCopy}
	return job, true
}

func normalizeTime(t time.Time) time.Time {
	return t.UTC().Round(0)
}

func isSortedTimes(ts []time.Time) bool {
	for i := 1; i < len(ts); i++ {
		if ts[i].Before(ts[i-1]) {
			return false
		}
	}
	return true
}

func clonePlan(p Plan) Plan {
	p.At = normalizeTime(p.At)
	if p.Ready != nil {
		ready := make([]time.Time, len(p.Ready))
		for i, t := range p.Ready {
			ready[i] = normalizeTime(t)
		}
		p.Ready = ready
	}
	if p.LastRotation != nil {
		t := normalizeTime(*p.LastRotation)
		p.LastRotation = &t
	}
	return p
}

func canonicalJSON(m map[string]any) ([]byte, error) {
	if m == nil {
		m = map[string]any{}
	}
	return json.Marshal(m)
}
