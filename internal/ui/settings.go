package ui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/push"
)

// Keep incomplete input across navigation and profile switches. Saving applies
// only the edited fields to the current settings, including when a scheduler
// has claimed a timer since the window was opened.
type settingsDraft struct {
	global   *form[model.Settings]
	profiles map[string]*profileForm
}

type form[T any] struct {
	text  map[string]*ui.Signal[string]
	flag  map[string]*ui.Signal[bool]
	edits []edit[T]
}

type edit[T any] struct {
	changed func() bool
	apply   func(*T) error
}

func newForm[T any]() *form[T] {
	return &form[T]{text: make(map[string]*ui.Signal[string]), flag: make(map[string]*ui.Signal[bool])}
}

func bind[T any, V comparable](f *form[T], value V, set func(*T, V) error) *ui.Signal[V] {
	signal := ui.NewSignal(value)
	f.edits = append(f.edits, edit[T]{
		changed: func() bool { return signal.Get() != value },
		apply:   func(target *T) error { return set(target, signal.Peek()) },
	})
	return signal
}

func (f *form[T]) boolean(key string, value bool, set func(*T, bool)) {
	f.flag[key] = bind(f, value, func(t *T, v bool) error { set(t, v); return nil })
}

func (f *form[T]) string(key, value string, set func(*T, string)) {
	f.text[key] = bind(f, value, func(t *T, v string) error { set(t, strings.TrimSpace(v)); return nil })
}

func (f *form[T]) number(key, title string, value any, set func(*T, uint32)) {
	f.text[key] = bind(f, fmt.Sprint(value), func(t *T, v string) error {
		n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 32)
		if err != nil {
			return fmt.Errorf("%s应为非负整数", title)
		}
		set(t, uint32(n))
		return nil
	})
}

func (f *form[T]) changed() bool {
	return slices.ContainsFunc(f.edits, func(e edit[T]) bool { return e.changed() })
}

func (f *form[T]) apply(target *T) error {
	for _, e := range f.edits {
		if e.changed() {
			if err := e.apply(target); err != nil {
				return err
			}
		}
	}
	return nil
}

func newSettingsDraft(s *model.Settings) *settingsDraft {
	if s == nil {
		return nil
	}
	f := newForm[model.Settings]()
	f.boolean("menu_bar", s.MenuBar, func(s *model.Settings, v bool) { s.MenuBar = v })
	f.boolean("prevent_sleep", s.PreventSleep, func(s *model.Settings, v bool) { s.PreventSleep = v })
	f.boolean("auto_resource", s.AutoResource, func(s *model.Settings, v bool) { s.AutoResource = v })
	f.boolean("auto_core", s.AutoCore, func(s *model.Settings, v bool) { s.AutoCore = v })
	mode := "off"
	if s.AutoPrebuilt {
		mode = "prebuilt"
	}
	f.string("coreml_mode", mode, func(s *model.Settings, v string) {
		s.AutoCoreML = false
		s.AutoPrebuilt = v == "prebuilt"
	})
	f.boolean("auto_client", s.AutoClient, func(s *model.Settings, v bool) { s.AutoClient = v })
	f.boolean("auto_install_client", s.AutoInstallClient, func(s *model.Settings, v bool) { s.AutoInstallClient = v })
	f.string("channel", s.CoreChannel, func(s *model.Settings, v string) { s.CoreChannel = v })
	f.number("hours", "检查间隔", s.UpdateHours, func(s *model.Settings, v uint32) { s.UpdateHours = v })
	f.number("lead", "提前检查时间", s.UpdateLeadMinutes, func(s *model.Settings, v uint32) { s.UpdateLeadMinutes = v })
	return &settingsDraft{global: f, profiles: make(map[string]*profileForm)}
}

type profileForm struct {
	*form[model.Profile]
	bark  *ui.Signal[[]*barkDevice]
	debug *ui.Signal[model.ADBDebug]
}

type barkDevice struct {
	enabled *ui.Signal[bool]
	address *ui.Signal[string]
}

func newBarkDevice(d push.Destination) *barkDevice {
	return &barkDevice{ui.NewSignal(d.Enabled), ui.NewSignal(d.Target)}
}

func bindAfterQueue(f *form[model.Profile], actions model.Actions) {
	for _, key := range []string{"close_game", "close_emulator"} {
		f.boolean(key, slices.Contains(actions, key), func(p *model.Profile, v bool) {
			p.AfterQueue = slices.DeleteFunc(p.AfterQueue, func(k string) bool { return k == key })
			if v {
				p.AfterQueue = append(p.AfterQueue, key)
			}
		})
	}
	power := "none"
	for _, v := range actions {
		if v == "sleep" || v == "shutdown" {
			power = v
		}
	}
	f.string("power", power, func(p *model.Profile, v string) {
		p.AfterQueue = slices.DeleteFunc(p.AfterQueue, func(k string) bool { return k == "sleep" || k == "shutdown" })
		if v != "none" {
			p.AfterQueue = append(p.AfterQueue, v)
		}
	})
}

func newProfileForm(p model.Profile) *profileForm {
	f := newForm[model.Profile]()
	bindBook(f, p.Copilot)
	for _, key := range []string{"client", "address", "adb", "touch", "capture", "launch", "avd_name"} {
		v, _ := p.Device[key].(string)
		f.string(key, v, func(p *model.Profile, v string) { p.Device[key] = v })
	}
	for _, key := range []string{"gpu", "pause", "lite", "gzip", "launch_hidden", "bluestacks_fullscreen"} {
		v, _ := p.Device[key].(bool)
		f.boolean(key, v, func(p *model.Profile, v bool) { p.Device[key] = v })
	}
	f.number("wait", "启动等待时间", p.Device["wait_seconds"], func(p *model.Profile, v uint32) { p.Device["wait_seconds"] = v })
	f.number("limit", "最长执行时间", p.RunLimitMinutes, func(p *model.Profile, v uint32) { p.RunLimitMinutes = v })
	f.number("reminder", "提前提醒时间", p.ReminderMinutes, func(p *model.Profile, v uint32) { p.ReminderMinutes = v })
	f.string("scheduled_start", p.ScheduledStart, func(p *model.Profile, v string) { p.ScheduledStart = v })
	f.boolean("back_home", p.BackHome, func(p *model.Profile, v bool) { p.BackHome = v })
	f.boolean("notify", p.Notify, func(p *model.Profile, v bool) { p.Notify = v })
	f.boolean("scheduled_power", p.ScheduledPower, func(p *model.Profile, v bool) { p.ScheduledPower = v })
	bindAfterQueue(f, p.AfterQueue)
	webhook, _ := p.Push["webhook"].(map[string]any)
	on, _ := webhook["enabled"].(bool)
	address, _ := webhook["target"].(string)
	f.boolean("webhook", on, func(p *model.Profile, v bool) { pushTarget(p, "webhook")["enabled"] = v })
	f.string("webhook", address, func(p *model.Profile, v string) { pushTarget(p, "webhook")["target"] = v })

	original := push.Destinations(p, push.Bark)
	if len(original) == 0 {
		original = []push.Destination{{}}
	}
	var rows []*barkDevice
	for _, d := range original {
		rows = append(rows, newBarkDevice(d))
	}
	bark := ui.NewSignalFunc(rows, slices.Equal)
	f.edits = append(f.edits, edit[model.Profile]{
		changed: func() bool {
			current := bark.Get()
			if len(current) != len(original) {
				return true
			}
			for i, row := range current {
				if row.enabled.Get() != original[i].Enabled || row.address.Get() != original[i].Target {
					return true
				}
			}
			return false
		},
		apply: func(p *model.Profile) error {
			var devices []push.Destination
			for i, row := range bark.Peek() {
				d := push.Destination{Enabled: row.enabled.Peek(), Target: strings.TrimSpace(row.address.Peek())}
				if d.Enabled {
					if _, err := push.Bark.Normalize(d.Target); err != nil {
						return fmt.Errorf("Bark 设备 %d · %w", i+1, err)
					}
				}
				// Keep row numbers stable for per-device tests, including
				// when a preceding disabled row is still blank.
				devices = append(devices, d)
			}
			if len(devices) == 1 && devices[0].Target == "" {
				devices = nil
			}
			push.SetDestinations(p, push.Bark, devices)
			return nil
		},
	})
	debug := bind(f, p.ADBDebug, func(p *model.Profile, v model.ADBDebug) error {
		p.ADBDebug = v
		return nil
	})
	return &profileForm{form: f, bark: bark, debug: debug}
}

func pushTarget(p *model.Profile, key string) map[string]any {
	if p.Push == nil {
		p.Push = make(map[string]any)
	}
	target, _ := p.Push[key].(map[string]any)
	if target == nil {
		target = map[string]any{"enabled": false, "target": ""}
		p.Push[key] = target
	}
	return target
}

func (d *settingsDraft) changed() bool {
	if d == nil {
		return false
	}
	if d.global.changed() {
		return true
	}
	for _, f := range d.profiles {
		if f.changed() {
			return true
		}
	}
	return false
}

func (d *settingsDraft) apply(s *model.Settings) error {
	if err := d.global.apply(s); err != nil {
		return err
	}
	for id, f := range d.profiles {
		if !f.changed() {
			continue
		}
		p, err := profileByID(s, id)
		if err != nil {
			return err
		}
		if err := f.apply(p); err != nil {
			return fmt.Errorf("%s · %w", p.Name, err)
		}
	}
	return nil
}

func profileByID(s *model.Settings, id string) (*model.Profile, error) {
	for i := range s.Profiles {
		if s.Profiles[i].ID == id {
			return &s.Profiles[i], nil
		}
	}
	return nil, errors.New("配置已被移除，请重新选择")
}
