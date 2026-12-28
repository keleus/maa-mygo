package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
)

func prepare(t *testing.T) (string, *store.SettingsFile, *model.Settings) {
	t.Helper()
	home := t.TempDir()
	file, s, err := store.LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	p := &s.Profiles[0]
	p.Tasks = []model.Task{model.NewTask("Fight"), model.NewTask("Fight")}
	p.Tasks[0].Name, p.Tasks[1].Name = "同名", "同名"
	p.Tasks[1].Enabled = false
	p.Tasks[1].Params["future"] = json.Number("9007199254740993")
	p.Timers[0].TaskIDs = &[]string{p.Tasks[0].ID}
	p.Timers[0].Enabled = true
	p.Push = map[string]any{"bark": map[string]any{"target": "secret", "enabled": true}}
	if err = file.Save(s); err != nil {
		t.Fatal(err)
	}
	return home, file, s
}
func TestSaveByIDAndAtomicFailure(t *testing.T) {
	home, file, s := prepare(t)
	view, actions := New(home, file, s, nil)
	if view.CoreReady || view.CoreError == "" || len(view.Kinds) != 22 {
		t.Fatal("missing no-core editing support")
	}
	p := view.Profiles[0]
	p.Tasks[0], p.Tasks[1] = p.Tasks[1], p.Tasks[0]
	view.TaskID = p.Tasks[0].ID
	p.Tasks[1].Params["times"] = 0
	if _, err := actions.Save(view); err == nil {
		t.Fatal("allowed invalid count")
	}
	p.Tasks[1].Params["times"] = 3
	saved, err := actions.Save(view)
	if err != nil {
		t.Fatal(err)
	}
	if saved.TaskID != p.Tasks[0].ID || saved.Profiles[0].Tasks[0].Enabled {
		t.Fatal("selection or alias lost")
	}
	if _, present := s.Profiles[0].Tasks[0].Params["times"]; present {
		t.Fatal("edited caller state")
	}
	saved.Profiles[0].Tasks = saved.Profiles[0].Tasks[:1]
	if _, err := actions.Save(saved); err != nil {
		t.Fatal(err)
	}
	_, got, err := store.LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	gp := got.Profiles[0]
	if gp.Timers[0].Enabled || gp.Timers[0].TaskIDs == nil || len(*gp.Timers[0].TaskIDs) != 0 || len(gp.Push) != 1 || gp.Tasks[0].Params["future"] != json.Number("9007199254740993") {
		t.Fatal("lost hidden fields or widened timer")
	}
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.Save(saved); err == nil {
		t.Fatal("overwrote external edit")
	}
}
func TestOnlySelectedTaskGoesToWorker(t *testing.T) {
	home, file, s := prepare(t)
	checked := false
	view, actions := New(home, file, s, func(ctx context.Context, rt store.Runtime, p model.Profile, log func(string)) error {
		checked = true
		if len(p.Tasks) != 1 || !p.Tasks[0].Enabled || p.Tasks[0].ID != s.Profiles[0].Tasks[1].ID || len(p.Push) > 0 || rt.CIRun == nil || *rt.CIRun != 42 {
			t.Fatal("wrong worker input")
		}
		p.Tasks[0].Params["future"] = nil
		return nil
	})
	id := view.Profiles[0].Tasks[1].ID
	if err := actions.Verify(t.Context(), view, id, nil); !errors.Is(err, store.ErrNoCore) || checked {
		t.Fatal("worker without core", err)
	}
	if err := os.WriteFile(filepath.Join(home, "installation.json"), []byte(`{"active":{"core":"v1.2.3","ci_run":42}}`), 0600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "runtime", "v1.2.3")
	if err := os.MkdirAll(filepath.Join(root, "resource"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "libMaaCore.dylib"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := actions.Verify(t.Context(), view, id, nil); err != nil || !checked {
		t.Fatal(err)
	}
	if view.Profiles[0].Tasks[1].Enabled || view.Profiles[0].Tasks[1].Params["future"] == nil {
		t.Fatal("verification altered the UI")
	}
	if err := actions.Verify(t.Context(), view, "stale", nil); err == nil {
		t.Fatal("stale task verified")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := actions.Verify(ctx, view, id, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestRejectsForgedViewWithoutLosingSavedFile(t *testing.T) {
	home, file, s := prepare(t)
	for _, edit := range []func(*Snapshot){
		func(v *Snapshot) { v.Selected = -1 },
		func(v *Snapshot) { v.Profiles[0].ID = model.NewID() },
		func(v *Snapshot) { v.Profiles[0].Tasks[1].ID = v.Profiles[0].Tasks[0].ID },
		func(v *Snapshot) { v.Profiles[0].Tasks[0].Kind = "CloseDown" },
	} {
		view, actions := New(home, file, s, nil)
		edit(&view)
		if _, err := actions.Save(view); err == nil {
			t.Fatal("invalid edit accepted")
		}
	}
	view, actions := New(home, file, s, nil)
	view.Dark = true
	if err := os.Mkdir(filepath.Join(home, "task-selection.json"), 0700); err != nil {
		t.Fatal(err)
	}
	after, err := actions.Save(view)
	if err != nil || after.Warning == "" || !after.Dark {
		t.Fatal("a navigation error obscured committed settings", err)
	}
}
