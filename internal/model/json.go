package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/keleus/maa-mygo/internal/jsondoc"
)

// Decode is the settings file boundary. In particular, do not strip a BOM or
// recover from bad input by returning a fresh profile.
func Decode(data []byte) (*Settings, error) {
	var s Settings
	if err := jsondoc.Decode(data, &s); err != nil {
		return nil, fmt.Errorf("无法读取配置: %w", err)
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

func Encode(s *Settings) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		return nil, errors.New("配置包含无效 JSON 值")
	}
	return buf.Bytes(), nil
}

func (s *Settings) UnmarshalJSON(data []byte) error {
	v := settingsDefaults()
	version, selected := uint32(v.Version), uint(0)
	if err := jsondoc.Fields(data, map[string]any{
		"version": &version, "profiles": &v.Profiles, "selected": &selected,
		"onboarding": &v.Onboarding, "auto_resource": &v.AutoResource, "auto_core": &v.AutoCore,
		"auto_coreml": &v.AutoCoreML, "auto_prebuilt_coreml": &v.AutoPrebuilt,
		"core_channel": &v.CoreChannel, "auto_client": &v.AutoClient, "auto_install_client": &v.AutoInstallClient,
		"dark": &v.Dark, "menu_bar": &v.MenuBar, "prevent_sleep": &v.PreventSleep,
		"update_hours": &v.UpdateHours, "update_lead_minutes": &v.UpdateLeadMinutes,
	}); err != nil {
		return err
	}
	v.Version, v.Selected = int(version), int(selected)
	if v.Profiles == nil {
		v.Profiles = []Profile{starter()}
	}
	*s = v
	return nil
}

func (p *Profile) UnmarshalJSON(data []byte) error {
	v := Profile{ScheduledStart: "queue", Copilot: defaultBook(), Device: defaultDevice(), Push: map[string]any{}}
	var device json.RawMessage
	var push map[string]destination
	if err := jsondoc.Fields(data, map[string]any{
		"id": &v.ID, "name": &v.Name, "device": &device, "adb_debug": &v.ADBDebug, "tasks": &v.Tasks,
		"copilot": &v.Copilot, "timers": &v.Timers, "notify": &v.Notify, "push": &push,
		"back_home": &v.BackHome, "after_queue": &v.AfterQueue, "scheduled_power": &v.ScheduledPower,
		"run_limit_minutes": &v.RunLimitMinutes, "scheduled_start": &v.ScheduledStart,
		"reminder_minutes": &v.ReminderMinutes,
	}, "id", "name", "device", "tasks", "timers"); err != nil {
		return err
	}
	id, err := canonicalID(v.ID)
	if err != nil {
		return err
	}
	v.ID = id
	fields := map[string]any{}
	for k, val := range v.Device {
		fields[k] = &val
	}
	if err := jsondoc.Fields(device, fields); err != nil {
		return fmt.Errorf("设备: %w", err)
	}
	for k, ptr := range fields {
		v.Device[k] = *ptr.(*any)
	}
	for k, d := range push {
		if k != "bark" && k != "webhook" {
			return errors.New("未知推送渠道")
		}
		entry := map[string]any{"enabled": d.Enabled, "target": d.Target}
		if d.additional != nil {
			entry["additional"] = d.additional
		}
		v.Push[k] = entry
	}
	if err := v.Validate(); err != nil {
		return err
	}
	*p = v
	return nil
}

// Go callers may clear a slice by assigning nil (for example, when preparing
// a single-task worker snapshot). Rust requires [] for these Vec fields.
func (p Profile) MarshalJSON() ([]byte, error) {
	if p.Tasks == nil {
		p.Tasks = []Task{}
	}
	if p.Timers == nil {
		p.Timers = []Timer{}
	}
	if p.Copilot.Items == nil {
		p.Copilot.Items = []Entry{}
	}
	if p.Copilot.Options == nil {
		p.Copilot.Options = map[string]any{}
	}
	// Keep the v1 device payload unchanged for profiles without AVD startup.
	if p.Device["avd_name"] == "" {
		p.Device = maps.Clone(p.Device)
		delete(p.Device, "avd_name")
	}
	type plain Profile
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(plain(p)); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

// PushTarget is also used for each additional Bark device. Keep the first
// device in the original v1 enabled/target fields for existing profiles.
type PushTarget struct {
	Enabled bool   `json:"enabled"`
	Target  string `json:"target"`
}

func (d PushTarget) String() string {
	return fmt.Sprintf("Destination{Enabled:%t, Target:<redacted>}", d.Enabled)
}
func (d PushTarget) GoString() string { return d.String() }

func (d *PushTarget) UnmarshalJSON(data []byte) error {
	var v PushTarget
	if err := jsondoc.Fields(data, map[string]any{"enabled": &v.Enabled, "target": &v.Target}); err != nil {
		return errors.New("推送目标格式有误")
	}
	*d = v
	return nil
}

type destination struct {
	PushTarget
	additional []PushTarget
}

func (d *destination) UnmarshalJSON(data []byte) error {
	var v destination
	if err := jsondoc.Fields(data, map[string]any{"enabled": &v.Enabled, "target": &v.Target, "additional": &v.additional}); err != nil {
		return errors.New("推送目标格式有误")
	}
	*d = v
	return nil
}

func (t *Task) UnmarshalJSON(data []byte) error {
	v := Task{Days: everyDay()}
	var rawID json.RawMessage
	if err := jsondoc.Fields(data, map[string]any{
		"id": &rawID, "kind": &v.Kind, "enabled": &v.Enabled, "params": &v.Params,
		"name": &v.Name, "days": &v.Days,
	}, "kind", "enabled", "params"); err != nil {
		return err
	}
	if rawID == nil {
		v.ID = NewID()
	} else {
		var id string
		if err := json.Unmarshal(rawID, &id); err != nil {
			return errors.New("任务 ID 格式有误")
		}
		canonical, err := canonicalID(id)
		if err != nil {
			return err
		}
		v.ID = canonical
	}
	*t = v
	return nil
}

func (t *Timer) UnmarshalJSON(data []byte) error {
	v := Timer{ID: NewID()}
	if err := jsondoc.Fields(data, map[string]any{
		"enabled": &v.Enabled, "time": &v.Time, "days": &v.Days, "once": &v.Once,
		"last": &v.Last, "task_ids": &v.TaskIDs,
	}, "enabled", "time", "days"); err != nil {
		return err
	}
	ids, err := normalizedIDs(v.TaskIDs)
	if err != nil {
		return err
	}
	v.TaskIDs = ids
	*t = v
	return nil
}

func normalizedIDs(ids *[]string) (*[]string, error) {
	if ids == nil {
		return nil, nil
	}
	out := make([]string, len(*ids))
	for i, id := range *ids {
		canonical, err := canonicalID(id)
		if err != nil {
			return nil, err
		}
		out[i] = canonical
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return &out, nil
}

func (t Timer) MarshalJSON() ([]byte, error) {
	ids, err := normalizedIDs(t.TaskIDs)
	if err != nil {
		return nil, err
	}
	t.TaskIDs = ids
	type plain Timer
	return json.Marshal(plain(t))
}

// Actions accepts the legacy single-action string and ordered combinations.
type Actions []string

// Normalized validates actions and returns a deduplicated copy in execution order.
func (a Actions) Normalized() (Actions, error) {
	out := Actions{}
	for _, name := range []string{"close_game", "close_emulator", "sleep", "shutdown"} {
		if slices.Contains(a, name) {
			out = append(out, name)
		}
	}
	for _, name := range a {
		if !slices.Contains(out, name) {
			return nil, errors.New("未知完成后动作")
		}
	}
	if slices.Contains(out, "sleep") && slices.Contains(out, "shutdown") {
		return nil, errors.New("完成后动作冲突")
	}
	return out, nil
}

func (a *Actions) UnmarshalJSON(data []byte) error {
	var names []string
	if len(data) > 0 && data[0] == '"' {
		var name string
		if err := json.Unmarshal(data, &name); err != nil {
			return err
		}
		if name != "none" {
			names = []string{name}
		}
	} else if bytes.Equal(data, []byte("null")) || json.Unmarshal(data, &names) != nil {
		return errors.New("完成后动作格式错误")
	}
	out, err := Actions(names).Normalized()
	if err != nil {
		return err
	}
	*a = out
	return nil
}

func (a Actions) MarshalJSON() ([]byte, error) {
	out, err := a.Normalized()
	if err != nil {
		return nil, err
	}
	switch len(out) {
	case 0:
		return []byte(`"none"`), nil
	case 1:
		return json.Marshal(out[0])
	default:
		return json.Marshal([]string(out))
	}
}
