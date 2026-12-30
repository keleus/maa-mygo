package workbench

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
)

type Verifier func(context.Context, store.Runtime, model.Profile, func(string)) error

type controller struct {
	mu     sync.Mutex
	home   string
	file   *store.SettingsFile
	saved  *model.Settings
	verify Verifier
}

func New(home string, file *store.SettingsFile, settings *model.Settings, verify Verifier) (Snapshot, Actions) {
	c := &controller{home: home, file: file, saved: settings.Clone(), verify: verify}
	return c.snapshot(), c.actions()
}

func (c *controller) actions() Actions {
	return Actions{Save: c.save, Verify: c.check, NewID: model.NewID, Refresh: c.refresh, Configure: c.configure, Shifts: NewShiftLibrary(c.home)}
}

func (c *controller) refresh() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot()
}

func (c *controller) settings() *model.Settings {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saved.Clone()
}

// Edit the latest snapshot under the lock shared with timer claims. Commit
// first, then detach all slices/maps so an editor cannot mutate saved state.
func (c *controller) configure(edit func(*model.Settings) error) (Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.saved.Clone()
	if err := edit(next); err != nil {
		return Snapshot{}, err
	}
	if err := c.file.Save(next); err != nil {
		return Snapshot{}, err
	}
	c.saved = next.Clone()
	return c.snapshot(), nil
}

func (c *controller) snapshot() Snapshot {
	s := c.saved
	view := Snapshot{
		Settings: s.Clone(), Selected: s.Selected, Dark: s.Dark, TaskID: c.file.Selection(s.Profiles[s.Selected]),
	}
	inst, err := store.ReadInstallation(c.home)
	view.CoreLabel = inst.Active.Label()
	if err == nil {
		_, err = inst.Active.Layers(c.home)
	}
	view.CoreReady = err == nil
	view.AlphaReady = view.CoreReady && inst.Active.CIRun != nil
	view.CoreMLActive = view.AlphaReady && inst.Active.Core != inst.Active.OfficialCore()
	if err != nil {
		view.CoreError = err.Error()
	}
	for _, p := range s.Profiles {
		item := Profile{ID: p.ID, Name: p.Name}
		for _, t := range p.Tasks {
			item.Tasks = append(item.Tasks, Task{ID: t.ID, Name: t.Name, Kind: t.Kind, Enabled: t.Enabled, Days: t.Days, Params: t.Clone().Params})
		}
		view.Profiles = append(view.Profiles, item)
	}
	for _, spec := range catalog.Specs() {
		kind := Kind{ID: spec.Kind, Name: spec.Title, Description: spec.Hint, Defaults: model.DraftTask(spec.Kind).Params}
		view.Kinds = append(view.Kinds, kind)
	}
	return view
}

// Merge by UUID, not by title or row. Only the queue, selection and theme are
// editable here. Other settings, including credential-bearing destinations,
// cannot be replaced by a UI-supplied document.
func merge(saved *model.Settings, view Snapshot) (*model.Settings, error) {
	if len(view.Profiles) != len(saved.Profiles) || view.Selected < 0 || view.Selected >= len(saved.Profiles) {
		return nil, errors.New("配置列表已改变，请重新打开")
	}
	next := saved.Clone()
	next.Selected, next.Dark = view.Selected, view.Dark
	for i, edited := range view.Profiles {
		p := &next.Profiles[i]
		if edited.ID != p.ID {
			return nil, errors.New("配置 ID 不匹配")
		}
		original := make(map[string]string, len(p.Tasks))
		for _, t := range p.Tasks {
			original[t.ID] = t.Kind
		}
		tasks := make([]model.Task, 0, len(edited.Tasks))
		kept := make(map[string]bool, len(edited.Tasks))
		for _, t := range edited.Tasks {
			if t.ID == "" || kept[t.ID] {
				return nil, errors.New("任务 ID 缺失或重复")
			}
			if kind, ok := original[t.ID]; ok && kind != t.Kind {
				return nil, errors.New("不能更改已有任务的类型")
			}
			entry := model.Task{ID: t.ID, Kind: t.Kind, Name: t.Name, Enabled: t.Enabled, Days: t.Days, Params: t.Params}
			tasks = append(tasks, entry.Clone())
			kept[t.ID] = true
		}
		// Reuse the same timer-reference cleanup as an explicit deletion.
		for id := range original {
			if !kept[id] {
				if err := p.RemoveTask(id); err != nil {
					return nil, err
				}
			}
		}
		p.Tasks = tasks
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}
	return next, nil
}

func (c *controller) save(view Snapshot) (Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next, err := merge(c.saved, view)
	if err != nil {
		return Snapshot{}, err
	}
	for i, profile := range next.Profiles {
		before := make(map[string]model.Task, len(c.saved.Profiles[i].Tasks))
		for _, t := range c.saved.Profiles[i].Tasks {
			before[t.ID] = t
		}
		for _, t := range profile.Tasks {
			old, known := before[t.ID]
			if known && (!t.Enabled || old.Enabled) && reflect.DeepEqual(old.Params, t.Params) {
				continue
			}
			validate := catalog.ValidateFields
			if t.Enabled || t.Kind == "Fight" {
				validate = catalog.Validate
			}
			if err := validate(t.Kind, t.Params); err != nil {
				return Snapshot{}, fmt.Errorf("%s · %s · %w", profile.Name, t.Kind, err)
			}
		}
	}
	if err := c.file.Save(next); err != nil {
		return Snapshot{}, err
	}
	c.saved = next
	p := next.Profiles[next.Selected]
	var warning string
	if p.TaskIndex(view.TaskID) >= 0 || len(p.Tasks) == 0 {
		// A view preference never makes a committed settings write look like
		// a failure or causes it to be rolled back.
		if err := c.file.Remember(p.ID, view.TaskID); err != nil {
			warning = "配置已保存，未能记住任务位置 · " + err.Error()
		}
	}
	result := c.snapshot()
	result.Warning = warning
	return result, nil
}

func (c *controller) check(ctx context.Context, view Snapshot, id string, log func(string)) error {
	c.mu.Lock()
	next, err := merge(c.saved, view)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	p := next.Profiles[next.Selected].WithoutPush()
	if id != "" {
		index := p.TaskIndex(id)
		if index < 0 {
			return errors.New("任务已被删除")
		}
		p.Tasks = []model.Task{p.Tasks[index]}
		p.Tasks[0].Enabled = true
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	inst, err := store.ReadInstallation(c.home)
	if err != nil {
		return err
	}
	if _, err := inst.Active.Layers(c.home); err != nil {
		return fmt.Errorf("%s · %w", inst.Active.Label(), err)
	}
	return c.verify(ctx, inst.Active, p, log)
}
