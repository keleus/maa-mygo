package ui

import (
	"bytes"
	"context"
	"image/png"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	"github.com/keleus/maa-mygo/assets"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func TestTrayTemplateIcons(t *testing.T) {
	idle, busy := trayOptions(false), trayOptions(true)
	if bytes.Equal(idle.Icon, busy.Icon) || idle.ToolTip == busy.ToolTip {
		t.Fatal("tray does not distinguish idle and running states")
	}
	icons := []mygo.TrayOptions{idle, busy}
	for i, frame := range assets.TrayFrames() {
		for _, other := range icons {
			if bytes.Equal(frame, other.Icon) {
				t.Fatalf("duplicate running frame %d", i)
			}
		}
		opts := busy
		opts.Icon = frame
		icons = append(icons, opts)
	}
	for _, opts := range icons {
		if opts.Title != "" || !opts.IconIsTemplate || opts.ToolTip == "" {
			t.Fatal("expected an image-only tray with a template and tooltip")
		}
		img, err := png.Decode(bytes.NewReader(opts.Icon))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 36 || img.Bounds().Dy() != 36 {
			t.Fatal("expected an 18 pt Retina icon")
		}
		var ink, clear bool
		for y := range 36 {
			for x := range 36 {
				r, g, b, alpha := img.At(x, y).RGBA()
				if r|g|b != 0 {
					t.Fatal("expected black template artwork")
				}
				ink = ink || alpha == 0xffff
				clear = clear || alpha == 0
			}
		}
		if !ink || !clear {
			t.Fatal("expected visible artwork on a transparent background")
		}
	}
}

func TestResidentTrayIconChangesWithoutWindow(t *testing.T) {
	apptest.Reset()
	b := newService()
	var a *desktop
	mygo.RunOnMain(func() {
		a = newDesktop(b.snapshot(), b.actions())
		a.tray = &mygo.Tray{}
		b.status.Busy = true
		a.statusChanged()
		if !a.trayBusy || a.animation == nil {
			t.Error("resident operation did not switch to the running icon")
		}
	})
	defer mygo.RunOnMain(a.stopTrayAnimation)
	deadline := time.Now().Add(2 * time.Second)
	for {
		var advanced bool
		mygo.RunOnMain(func() { advanced = a.animation != nil && a.animation.frame > 0 })
		if advanced {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("resident tray animation never advanced")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mygo.RunOnMain(func() {
		anim := a.animation
		a.statusChanged()
		if a.animation != anim {
			t.Error("a service update restarted the animation")
		}
		a.updateTrayIcon(true, true)
		if !a.trayBusy || a.animation != nil {
			t.Error("reduce motion should use a static running icon")
		}
		a.syncTrayIcon()
		if a.animation == nil {
			t.Error("animation did not resume")
		}
		b.status.Busy = false
		a.statusChanged()
		if a.trayBusy || a.animation != nil {
			t.Error("resident operation did not restore the idle icon")
		}
	})
}

func TestDraftLazyProfilesAndTasks(t *testing.T) {
	b := newService()
	b.settings.Profiles = append(b.settings.Profiles, model.Default().Profiles[0], model.Default().Profiles[0])
	doc := load(b.snapshot())
	if len(doc.settings.profiles) != 1 || doc.queues[1].tasks != nil || doc.queues[1].taskCount() != 7 {
		t.Fatal("unused profile initialized")
	}
	q := doc.queue()
	if q.tasks.Peek()[2].fields != nil {
		t.Fatal("unopened recruit inspector initialized")
	}
	doc.current.Set(1)
	q = doc.queue()
	q.selected.Set(q.tasks.Peek()[2].task.ID)
	q.current().fields["times"].value.Set("4")
	doc.settings.profiles[q.profile.ID].text["address"].Set("unsaved")
	doc.current.Set(0)
	out, err := doc.snapshot(nil)
	if err != nil || !doc.changed() || len(out.Profiles[2].Tasks) != 7 || doc.queues[2].tasks != nil {
		t.Fatal("lost unvisited tasks", err)
	}
	doc.current.Set(1)
	if doc.queue().current().fields["times"].text() != "4" || doc.settings.profiles[q.profile.ID].text["address"].Peek() != "unsaved" {
		t.Fatal("lost edits")
	}
}

func TestCleanResidentCloseAndRestore(t *testing.T) {
	apptest.Reset()
	mygo.RunOnMain(func() {
		b := newService()
		actions := b.actions()
		trimmed := 0
		actions.TrimCaches = func() { trimmed++ }
		a := newDesktop(b.snapshot(), actions)
		defer a.setResident(false)
		a.tray = &mygo.Tray{}
		w := a.open()
		defer w.Destroy()
		if _, err := w.CapturePage(); err != nil {
			t.Error(err)
			return
		}
		q := a.doc.Peek().queue()
		q.selected.Set(q.tasks.Peek()[1].task.ID)
		q.current().name.Set("draft")
		w.Close()
		if mygo.App.ActivationPolicy() != mygo.ActivationPolicyAccessory {
			t.Error("resident window still has a Dock icon")
		}
		if w.IsDestroyed() || trimmed != 0 {
			t.Error("disposed a live draft")
			return
		}
		q.current().name.Set(q.current().task.Name)
		w.Close()
		if !w.IsDestroyed() || a.win != nil || a.post != nil || trimmed != 1 {
			t.Error("clean renderer retained")
			return
		}
		a.setResident(false)
		if mygo.App.ActivationPolicy() != mygo.ActivationPolicyRegular {
			t.Error("reopening did not restore the Dock icon")
		}
		next := a.open()
		defer next.Destroy()
		if _, err := next.CapturePage(); err != nil || a.doc.Peek().queue().current() != q.current() {
			t.Error("reopen lost selection", err)
		}
	})
}

func TestNotifiedDesktopDoesNotPoll(t *testing.T) {
	b := newService()
	actions := b.actions()
	calls := 0
	actions.Status = func() workbench.Status { calls++; return b.status }
	actions.Changes = make(chan struct{}, 1)
	mygo.RunOnMain(func() {
		a, tt := mount(t, b.snapshot(), actions)
		a.tray = &mygo.Tray{}
		tt.Frame()
		base := calls
		tt.Advance(time.Minute)
		if calls != base || a.animation != nil {
			t.Errorf("idle tray scheduled work, polls %d", calls-base)
		}
		b.status.Completed++
		b.ready = false
		a.statusChanged()
		tt.Frame()
		if a.doc.Peek().base.CoreReady {
			t.Error("missed short operation")
		}
	})
}

func TestResidentServiceEvents(t *testing.T) {
	apptest.Reset()
	changes := make(chan struct{}, 1)
	defer close(changes)
	installed := make(chan string, 2)
	var a *desktop
	b := newService()
	mygo.RunOnMain(func() {
		actions := b.actions()
		actions.Changes = changes
		actions.Perform = func(_ context.Context, action, arg string, _ func(string)) error {
			installed <- action + " " + arg
			return nil
		}
		a = newDesktop(b.snapshot(), actions)
		a.listen()
		b.status.Busy = true
		a.tray = &mygo.Tray{}
		a.open()
		if _, err := a.win.CapturePage(); err != nil {
			t.Error(err)
		}
		a.readStatus()
		a.win.Close()
		if a.win == nil {
			t.Error("detached busy window")
		}
		b.status.Busy = false
		b.status.Completed++
		changes <- struct{}{}
	})
	defer mygo.RunOnMain(func() {
		a.stopTrayAnimation()
		a.setResident(false)
		if a.win != nil {
			a.win.Destroy()
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for {
		disposed := false
		mygo.RunOnMain(func() { disposed = a.win == nil })
		if disposed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("renderer was not released after completion")
		}
		time.Sleep(time.Millisecond * 5)
	}
	mygo.RunOnMain(func() {
		b.status.CanAutoInstall = true
		changes <- struct{}{}
	})
	select {
	case v := <-installed:
		if v != "install-client auto" {
			t.Fatal(v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resident update lost")
	}
	mygo.RunOnMain(func() { a.statusChanged() })
	if len(installed) != 0 {
		t.Fatal("repeated automatic install")
	}
}
