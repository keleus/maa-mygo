// Package workbench owns the editor and serializes changes to persisted settings.
package workbench

import (
	"context"

	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/model"
)

type Task struct {
	ID, Kind, Name string
	Enabled        bool
	Days           [7]bool
	Params         map[string]any // JSON values, including json.Number
}

type Profile struct {
	ID, Name string
	Tasks    []Task
}

type Snapshot struct {
	Settings     *model.Settings // detached, read only. Use Configure for non-queue changes.
	Profiles     []Profile
	Selected     int    // profile index
	TaskID       string // remembered task in the selected profile
	Dark         bool
	CoreLabel    string // human-readable, e.g. "内测版 #123 · v6.23.5"
	CoreReady    bool
	AlphaReady   bool
	CoreMLActive bool
	CoreError    string // reason when unavailable
	Warning      string // non-fatal failure after committing settings
	Kinds        []Kind
}

type Kind struct {
	ID, Name, Description string
	Defaults              map[string]any
}

// APKUpdate captures one verified selection without keeping a temporary file
// or holding the execution slot while the confirmation dialog is open.
type APKUpdate struct {
	Summary string
	Apply   func(context.Context, func(string)) error
}

// Actions are supplied by the application. Save commits an edited snapshot
// atomically and returns a fresh copy. Verify is blocking: run it off the UI
// thread with an independent snapshot and a cancelable context. Empty taskID
// verifies the enabled queue, otherwise verify only that ID.
type Actions struct {
	Save               func(Snapshot) (Snapshot, error)
	RunOnce            func(context.Context, TemporaryRun, func(string)) error
	Verify             func(ctx context.Context, draft Snapshot, taskID string, log func(string)) error
	NewID              func() string
	Configure          func(edit func(*model.Settings) error) (Snapshot, error)
	RenameAVD          func(string, string) error
	DefaultAVDMode     func() string
	SetDefaultAVDMode  func(string) error
	SetAVDMode         func(context.Context, string, string, string, func(string)) error
	AVDInstanceIcon    func(string) []byte
	SetAVDInstanceIcon func(context.Context, string, string, func(string)) error
	AVDLauncher        func(context.Context, string, string, string, func(string)) error
	RunningAVDInfo     func(context.Context, device.AVDTarget) device.AVDInfo
	RunningAVDs        func(context.Context, string) ([]device.AVDTarget, error)
	StartAVD           func(context.Context, string, string, bool, func(string)) error
	ResolveAVD         func(context.Context, string, string, func(string)) (device.AVDTarget, error)
	CreateAVD          func(context.Context, device.AVDSetup, func(string)) error
	AVDApps            func(context.Context, string, string, func(string)) (device.AVDApps, error)
	AVDShortcut        func(context.Context, device.AVDTarget, string, string, func(string)) error
	ViewAVD            func(target device.AVDTarget, control bool) error
	CloseAVD           func(context.Context, device.AVDTarget, func(string)) error
	CheckAPK           func(context.Context, string, func(string)) (APKUpdate, error)
	OpenViewer         func(profileID string, control bool) error
	HasAVDIcon         func(profileID string) bool
	Perform            func(ctx context.Context, action, argument string, log func(string)) error
	Refresh            func() Snapshot
	Status             func() Status
	// Changes coalesces updates for the single desktop. Read Status for the latest value.
	Changes    <-chan struct{}
	Resume     func()
	TrimCaches func()
	Stop       func()
	Editing    func(bool)
	Results    func() ([]Result, error)
	Stages     func(client, query string, openOnly bool) []Stage
	ItemNames  func() map[string]string
	Builtins   func(query string) []Result
	Shifts     *ShiftLibrary
}

type Result struct{ Name, Summary, Path string }

type Stage struct {
	Code, Name, Detail string
	Open               bool
}

type Status struct {
	Execution      *Execution // latest admitted queue, independent of general history
	Automatic      bool
	Busy           bool
	Title          string
	Lines          []string // immutable snapshot, shared until the next journal change
	Completed      uint64   // detect jobs that started and finished between UI updates
	Next           string
	Client         string
	CanDownload    bool
	CanInstall     bool
	CanAutoInstall bool
	Restart        bool
}
