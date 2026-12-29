package model

import (
	"errors"
	"fmt"
	"slices"
)

// Never stringify entire profiles in errors or diagnostics. Push targets can
// contain bearer credentials and task parameters may identify an account.
func (p Profile) String() string {
	return fmt.Sprintf("Profile{tasks=%d timers=%d}", len(p.Tasks), len(p.Timers))
}

func (p Profile) GoString() string { return p.String() }

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneValue(v)
	}
	return dst
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMap(x)
	case []any:
		out := slices.Clone(x)
		for i := range out {
			out[i] = cloneValue(out[i])
		}
		return out
	case []PushTarget:
		return slices.Clone(x)
	case []string:
		return slices.Clone(x)
	case []int:
		return slices.Clone(x)
	case []map[string]any:
		out := slices.Clone(x)
		for i := range out {
			out[i] = cloneMap(out[i])
		}
		return out
	default:
		// All remaining decoded JSON values, including json.Number, are immutable.
		return v
	}
}

func (s *Settings) Clone() *Settings {
	if s == nil {
		return nil
	}
	copy := *s
	copy.Profiles = slices.Clone(s.Profiles)
	for i, p := range s.Profiles {
		copy.Profiles[i] = p.Clone()
	}
	return &copy
}

func (t Task) Clone() Task {
	t.Params = cloneMap(t.Params)
	return t
}

func (p Profile) Clone() Profile {
	p.Device = cloneMap(p.Device)
	p.Push = cloneMap(p.Push)
	p.AfterQueue = slices.Clone(p.AfterQueue)
	p.Copilot = p.Copilot.clone()
	p.Tasks = slices.Clone(p.Tasks)
	for i := range p.Tasks {
		p.Tasks[i] = p.Tasks[i].Clone()
	}
	p.Timers = slices.Clone(p.Timers)
	for i := range p.Timers {
		t := &p.Timers[i]
		if t.Last != nil {
			last := *t.Last
			t.Last = &last
		}
		if t.TaskIDs != nil {
			ids := slices.Clone(*t.TaskIDs)
			t.TaskIDs = &ids
		}
	}
	return p
}

// WithoutPush returns an independent snapshot safe for worker requests and
// single-profile exports. Other user data, such as local paths, may remain.
func (p Profile) WithoutPush() Profile {
	p.Push = nil
	return p.Clone()
}

func (p Profile) Duplicate(name string) Profile {
	p = p.WithoutPush()
	p.ID, p.Name, p.ScheduledPower = NewID(), name, false
	p.Push = map[string]any{}
	ids := make(map[string]string, len(p.Tasks))
	for i := range p.Tasks {
		t := &p.Tasks[i]
		next := NewID()
		ids[t.ID] = next
		t.ID = next
	}
	for i := range p.Timers {
		t := &p.Timers[i]
		t.ID, t.Enabled, t.Last = NewID(), false, nil
		if t.TaskIDs != nil {
			mapped := []string{}
			for _, id := range *t.TaskIDs {
				if next, ok := ids[id]; ok {
					mapped = append(mapped, next)
				}
			}
			slices.Sort(mapped)
			*t.TaskIDs = slices.Compact(mapped)
		}
	}
	return p
}

func (p *Profile) TaskIndex(id string) int {
	return slices.IndexFunc(p.Tasks, func(t Task) bool { return t.ID == id })
}

var errStaleTask = errors.New("任务列表已更新，请重试")

// MoveTask uses the desired final index. Reordering never touches timer IDs.
func (p *Profile) MoveTask(id string, to int) error {
	from := p.TaskIndex(id)
	if from < 0 || to < 0 || to >= len(p.Tasks) {
		return errStaleTask
	}
	task := p.Tasks[from]
	if from < to {
		copy(p.Tasks[from:to], p.Tasks[from+1:to+1])
	}
	if to < from {
		copy(p.Tasks[to+1:from+1], p.Tasks[to:from])
	}
	p.Tasks[to] = task
	return nil
}

func (p *Profile) DuplicateTask(id string) (string, error) {
	i := p.TaskIndex(id)
	if i < 0 {
		return "", errStaleTask
	}
	t := p.Tasks[i].Clone()
	t.ID, t.Enabled = NewID(), false
	p.Tasks = slices.Insert(p.Tasks, i+1, t)
	return t.ID, nil
}

func (p *Profile) SetTaskEnabled(id string, enabled bool) error {
	i := p.TaskIndex(id)
	if i < 0 {
		return errStaleTask
	}
	p.Tasks[i].Enabled = enabled
	return nil
}

func (p *Profile) RemoveTask(id string) error {
	i := p.TaskIndex(id)
	if i < 0 {
		return errStaleTask
	}
	p.Tasks = slices.Delete(p.Tasks, i, i+1)
	for i := range p.Timers {
		t := &p.Timers[i]
		if t.TaskIDs == nil {
			continue
		}
		old := *t.TaskIDs
		*t.TaskIDs = slices.DeleteFunc(old, func(other string) bool { return other == id })
		if len(old) != 0 && len(*t.TaskIDs) == 0 {
			t.Enabled = false
		}
	}
	return nil
}
