// Package model owns the in-memory v1 settings shared by the editor and worker.
// File access and the decision to commit a snapshot belong to the caller.
package model

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/keleus/maa-mygo/assets"
	"github.com/keleus/maa-mygo/internal/jsondoc"
)

type Settings struct {
	Onboarding        string    `json:"onboarding"`
	Version           int       `json:"version"`
	Profiles          []Profile `json:"profiles"`
	Selected          int       `json:"selected"`
	AutoResource      bool      `json:"auto_resource"`
	AutoCore          bool      `json:"auto_core"`
	AutoCoreML        bool      `json:"auto_coreml,omitempty"`
	AutoPrebuilt      bool      `json:"auto_prebuilt_coreml,omitempty"`
	CoreChannel       string    `json:"core_channel"`
	AutoClient        bool      `json:"auto_client"`
	AutoInstallClient bool      `json:"auto_install_client"`
	Dark              bool      `json:"dark"`
	MenuBar           bool      `json:"menu_bar"`
	PreventSleep      bool      `json:"prevent_sleep"`
	UpdateHours       uint32    `json:"update_hours"`
	UpdateLeadMinutes uint32    `json:"update_lead_minutes"`
}

// ADBDebug holds the manual connection while Device targets a managed AVD.
// Running tasks only use the active Device fields.
type ADBDebug struct {
	Address    string `json:"address"`
	ADB        string `json:"adb"`
	Launch     string `json:"launch"`
	Hidden     bool   `json:"launch_hidden"`
	Fullscreen bool   `json:"bluestacks_fullscreen"`
}

type Profile struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Device          map[string]any `json:"device"`
	ADBDebug        ADBDebug       `json:"adb_debug,omitzero"`
	Tasks           []Task         `json:"tasks"`
	Copilot         Book           `json:"copilot,omitzero"`
	Timers          []Timer        `json:"timers"`
	Notify          bool           `json:"notify"`
	Push            map[string]any `json:"push,omitempty"`
	BackHome        bool           `json:"back_home"`
	AfterQueue      Actions        `json:"after_queue"`
	ScheduledPower  bool           `json:"scheduled_power"`
	RunLimitMinutes uint32         `json:"run_limit_minutes"`
	ScheduledStart  string         `json:"scheduled_start"`
	ReminderMinutes uint32         `json:"reminder_minutes"`
}

type Task struct {
	ID      string         `json:"id"`
	Kind    string         `json:"kind"`
	Enabled bool           `json:"enabled"`
	Params  map[string]any `json:"params"`
	Name    string         `json:"name,omitempty"`
	Days    [7]bool        `json:"days"`
}

type Timer struct {
	ID      string  `json:"-"` // Only a UI key. Rust also regenerates it on load.
	Enabled bool    `json:"enabled"`
	Time    string  `json:"time"`
	Days    [7]bool `json:"days"`
	Once    bool    `json:"once"`
	Last    *string `json:"last"`
	// nil means all enabled tasks. A non-nil empty selection means no tasks.
	TaskIDs *[]string `json:"task_ids,omitempty"`
}

func NewID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return formatID(b)
}

func formatID(b [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Rust's uuid parser also accepts compact, braced and URN input. Compare IDs
// only after canonicalizing so alternate spellings cannot bypass uniqueness.
func canonicalID(id string) (string, error) {
	var b [16]byte
	if len(id) == 38 && id[0] == '{' && id[37] == '}' {
		id = id[1:37]
	} else if len(id) == 45 && strings.HasPrefix(id, "urn:uuid:") {
		id = id[9:]
	}
	if len(id) == 36 && id[8] == '-' && id[13] == '-' && id[18] == '-' && id[23] == '-' {
		id = strings.ReplaceAll(id, "-", "")
	}
	if len(id) != 32 {
		return "", fmt.Errorf("UUID 格式不正确")
	}
	if _, err := hex.Decode(b[:], []byte(id)); err != nil {
		return "", fmt.Errorf("UUID 格式不正确")
	}
	return formatID(b), nil
}

// DefaultADB can be set once by the application before creating or loading
// settings. An explicit saved path always wins.
var DefaultADB = "/opt/homebrew/bin/adb"

func ADBCandidates(home string) []string {
	paths := []string{
		"/opt/homebrew/bin/adb",
		"/usr/local/bin/adb",
		"/Library/Application Support/BlueStacks_polar/MacOS/hd-adb",
		"/Applications/BlueStacks.app/Contents/MacOS/hd-adb",
		"/Applications/BlueStacks.app/Contents/MacOS/adb",
		"/Applications/MuMuPlayer.app/Contents/MacOS/adb",
		"/Applications/MuMuPlayer Pro.app/Contents/MacOS/adb",
		"/Applications/MuMuPlayerPro.app/Contents/MacOS/adb",
		"/Applications/NoxAppPlayer.app/Contents/MacOS/adb",
	}
	if home != "" {
		paths = append(paths, filepath.Join(home, "Library/Android/sdk/platform-tools/adb"))
	}
	return paths
}

func defaultDevice() map[string]any {
	return map[string]any{
		"client": "Official", "touch": "maatouch", "address": "127.0.0.1:5555",
		"adb": DefaultADB, "capture": "MacSCK", "gpu": false, "pause": false,
		"lite": false, "gzip": false, "launch": "", "avd_name": "", "launch_hidden": false,
		"bluestacks_fullscreen": false, "wait_seconds": json.Number("10"),
	}
}

func everyDay() [7]bool {
	return [7]bool{true, true, true, true, true, true, true}
}

func NewTimer(clock string) Timer {
	return Timer{ID: NewID(), Time: clock, Days: everyDay()}
}

func BlankProfile(name string) Profile {
	return Profile{
		ID: NewID(), Name: name, Device: defaultDevice(), Tasks: []Task{}, Timers: []Timer{},
		Push: map[string]any{}, ScheduledStart: "queue", Copilot: defaultBook(),
	}
}

func settingsDefaults() Settings {
	return Settings{
		Version: 1, Onboarding: "welcome", CoreChannel: "stable", AutoClient: true,
		AutoResource: true, PreventSleep: true, UpdateHours: 6, UpdateLeadMinutes: 5,
	}
}

func starter() Profile {
	p := BlankProfile("日常托管")
	for _, kind := range []string{"StartUp", "Fight", "Recruit", "Infrast", "Mall", "Award", "Roguelike"} {
		task := NewTask(kind)
		task.Enabled = kind != "Mall" && kind != "Roguelike"
		p.Tasks = append(p.Tasks, task)
	}
	p.Timers = []Timer{NewTimer("08:00")}
	return p
}

func Default() *Settings {
	s := settingsDefaults()
	s.Profiles = []Profile{starter()}
	return &s
}

// Only the @ rows declare tasks. The editor and worker share these presets.
var taskDefaults = func() map[string]map[string]any {
	out := map[string]map[string]any{}
	for line := range strings.SplitSeq(string(assets.Tasks), "\n") {
		if !strings.HasPrefix(line, "@") {
			continue
		}
		row := strings.SplitN(line[1:], "|", 4)
		var params map[string]any
		if len(row) != 4 || jsondoc.Decode([]byte(row[3]), &params) != nil || params == nil {
			panic("assets/tasks.txt contains an invalid task preset")
		}
		out[row[0]] = params
	}
	return out
}()

func NewTask(kind string) Task {
	params := cloneMap(taskDefaults[kind])
	if params == nil {
		params = map[string]any{}
	}
	return Task{ID: NewID(), Kind: kind, Enabled: true, Params: params, Days: everyDay()}
}

// DraftTask starts disabled, with no implicit targets for the editor.
func DraftTask(kind string) Task {
	t := NewTask(kind)
	t.Enabled = false
	switch kind {
	case "Fight":
		t.Params = map[string]any{"series": t.Params["series"], "medicine": 0, "stone": 0, "medicine_expire_days": 0}
	case "Recruit":
		t.Params = map[string]any{"times": 0, "select": []any{}, "confirm": []any{}, "refresh": false, "force_refresh": false, "set_time": false, "expedite": false}
	case "Infrast":
		t.Params = map[string]any{"facility": []any{}, "drones": "_NotUse", "mode": 0}
	case "Mall":
		t.Params = map[string]any{"visit_friends": true, "shopping": false, "buy_first": []any{}, "blacklist": []any{}, "credit_fight": false}
	case "SwitchTheme":
		t.Params = map[string]any{"themes": []any{}}
	case "SingleStep":
		t.Params = map[string]any{"type": "copilot", "subtype": "stage", "details": map[string]any{}}
	}
	return t
}

func (t Timer) Includes(task Task) bool {
	return task.Enabled && (t.TaskIDs == nil || slices.Contains(*t.TaskIDs, task.ID))
}
