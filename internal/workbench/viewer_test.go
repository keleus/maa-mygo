package workbench

import (
	"bytes"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/model"
)

type fakeWriteCloser struct {
	bytes.Buffer
	closed bool
}

func (f *fakeWriteCloser) Close() error {
	f.closed = true
	return nil
}

func TestViewerManagerLifecycleAndReuse(t *testing.T) {
	m := newViewerManager()
	var spawned []viewerSpec
	var pipes []*fakeWriteCloser
	m.spawn = func(binary string, spec viewerSpec) (*managedViewer, error) {
		spawned = append(spawned, spec)
		p := &fakeWriteCloser{}
		pipes = append(pipes, p)
		return &managedViewer{
			avdName: spec.AVDName,
			address: spec.Address,
			adb:     spec.ADB,
			stdin:   p,
		}, nil
	}

	p := model.BlankProfile("日常")
	p.Device["avd_name"] = "Arknights_CN"
	p.Device["address"] = "emulator-5564"
	p.Device["adb"] = "/opt/homebrew/bin/adb"

	// Guardrail: test mode blocks viewer launch.
	t.Run("test-mode-blocked", func(t *testing.T) {
		t.Setenv("MAA_MAC_TEST", "1")
		if err := m.open("/tmp/home", "/bin/mygo", p, false); err == nil || !strings.Contains(err.Error(), "禁止") {
			t.Fatalf("expected test mode block, got %v", err)
		}
	})
	m.testMode = func() bool { return false }

	// Unbound profile rejected.
	unbound := model.BlankProfile("bs")
	if err := m.open("/tmp/home", "/bin/mygo", unbound, false); err == nil {
		t.Fatal("expected error for profile without avd_name")
	}

	// First open spawns viewer.
	if err := m.open("/tmp/home", "/bin/mygo", p, false); err != nil {
		t.Fatal(err)
	}
	if len(spawned) != 1 || spawned[0].AVDName != "Arknights_CN" || spawned[0].Control {
		t.Fatalf("unexpected spawn: %+v", spawned)
	}

	// Second open for same AVD reuses viewer and sends focus + control.
	if err := m.open("/tmp/home", "/bin/mygo", p, true); err != nil {
		t.Fatal(err)
	}
	if len(spawned) != 1 {
		t.Fatalf("expected viewer reuse, spawned %d", len(spawned))
	}
	got := pipes[0].String()
	if !strings.Contains(got, `"op":"focus"`) || !strings.Contains(got, `"op":"control","enabled":true`) {
		t.Fatalf("missing focus/control commands: %q", got)
	}

	// A scheduled task may have started since the previous open.
	pipes[0].Reset()
	if err := m.open("/tmp/home", "/bin/mygo", p, false); err != nil {
		t.Fatal(err)
	}
	if got := pipes[0].String(); got != "{\"op\":\"control\"}\n{\"op\":\"focus\"}\n" {
		t.Fatalf("expected read-only before focus, got %q", got)
	}

	// Icon refresh sends live icon reload command.
	m.refreshIcon(p.ID)
	if !strings.Contains(pipes[0].String(), `"op":"icon"`) {
		t.Fatalf("missing icon command: %q", pipes[0].String())
	}

	// Changing AVD closes old viewer and spawns a new one.
	p.Device["avd_name"] = "Arknights_EN"
	p.Device["address"] = "emulator-5566"
	if err := m.open("/tmp/home", "/bin/mygo", p, false); err != nil {
		t.Fatal(err)
	}
	if len(spawned) != 2 || !pipes[0].closed || !strings.Contains(pipes[0].String(), `"op":"close"`) {
		t.Fatalf("expected old viewer closed on AVD change: spawned=%d closed=%v", len(spawned), pipes[0].closed)
	}

	m.closeAll()
	if !pipes[1].closed || !strings.Contains(pipes[1].String(), `"op":"close"`) {
		t.Fatalf("closeAll did not close viewer: closed=%v buf=%q", pipes[1].closed, pipes[1].String())
	}
}

func TestViewerCloseOnlyMatchingAVD(t *testing.T) {
	m := newViewerManager()
	first, other, changed := &fakeWriteCloser{}, &fakeWriteCloser{}, &fakeWriteCloser{}
	m.viewers["avd-First"] = &managedViewer{avdName: "First", address: "emulator-5554", stdin: first}
	m.viewers["profile"] = &managedViewer{avdName: "Other", address: "emulator-5556", stdin: other}
	m.viewers["another"] = &managedViewer{avdName: "First", address: "emulator-5558", stdin: changed}
	m.closeTarget("First", "emulator-5554")
	if !first.closed || !strings.Contains(first.String(), `"op":"close"`) || other.closed || changed.closed || len(m.viewers) != 2 {
		t.Fatal("incorrect target cleanup")
	}
}

func TestViewerInstanceIconRefreshAndDefaultMode(t *testing.T) {
	s := &service{editor: &controller{home: t.TempDir()}, viewers: newViewerManager()}
	if s.defaultAVDMode() != "tablet" {
		t.Fatal("expected tablet default")
	}
	if err := s.setDefaultAVDMode("phone"); err != nil {
		t.Fatal(err)
	}
	if err := s.setDefaultAVDMode("other"); err == nil || s.defaultAVDMode() != "phone" {
		t.Fatal("invalid default")
	}
	for _, id := range []string{"profile", "avd-Alpha", "other"} {
		name := "Alpha"
		if id == "other" {
			name = "Beta"
		}
		s.viewers.viewers[id] = &managedViewer{avdName: name, stdin: &fakeWriteCloser{}}
	}
	s.viewers.refreshInstanceIcon("Alpha")
	for id, v := range s.viewers.viewers {
		sent := strings.Contains(v.stdin.(*fakeWriteCloser).String(), `"op":"icon"`)
		if sent != (id != "other") {
			t.Fatal(id, sent)
		}
	}
}
