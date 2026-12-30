package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/update"
)

func TestFirstCoreMLCompileIsOptInAndOncePerSession(t *testing.T) {
	for _, mode := range []string{"startup", "enable", "offline", "stable", "built", "disabled", "legacy", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			s, now := clockFixture(t)
			s.editor.saved.Profiles[0].Timers = nil
			s.editor.saved.CoreChannel = "alpha"
			s.editor.saved.AutoCoreML = mode != "disabled" && mode != "enable"
			s.editor.saved.AutoCore = mode == "offline"
			home := s.editor.home
			root := filepath.Join(home, "runtime", "v1.0.0-1-g1234567")
			if err := os.MkdirAll(filepath.Join(root, "resource"), 0700); err != nil {
				t.Fatal(err)
			}
			extra := `,"ci_run":88`
			if mode == "stable" {
				extra = ""
			}
			doc := `{"active":{"core":"v1.0.0-1-g1234567"` + extra + `}`
			if mode == "built" {
				doc += `,"coreml_built":true`
			}
			if mode == "legacy" {
				doc += `,"previous":{"core":"v1.0.0-1-g1234567+mygo.coreml.local.abc","ci_run":88}`
			}
			for f, body := range map[string]string{filepath.Join(root, "libMaaCore.dylib"): "", filepath.Join(home, "installation.json"): doc + "}"} {
				if err := os.WriteFile(f, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			started := make(chan struct{}, 2)
			s.update = func(ctx context.Context, home, action, channel string, opts update.Options, log func(string)) error {
				if action == "auto-core" && mode == "offline" {
					return errors.New("offline")
				}
				if action != "build-coreml" || channel != "alpha" {
					t.Error(action, channel)
				}
				started <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			}
			s.tick(now)
			if mode == "offline" || mode == "enable" {
				waitOperation(t, s)
				if s.snapshot().Compiling {
					t.Fatal("early compile")
				}
				s.editor.saved.AutoCoreML = true
				s.tick(now.Add(time.Second))
			}
			if mode == "stable" || mode == "disabled" || mode == "built" || mode == "legacy" {
				if s.snapshot().Compiling {
					t.Fatal("unexpected first build")
				}
				return
			}
			awaitCompileEvent(t, started)
			s.mu.Lock()
			op := s.build
			s.mu.Unlock()
			s.cancelCompile()
			awaitCompileEvent(t, op.done)
			s.tick(now.Add(time.Minute))
			if s.snapshot().Compiling {
				t.Fatal("retried cancelled build")
			}
			if mode == "cancel" {
				s.editor.saved.AutoCoreML = false
				s.tick(now.Add(2 * time.Minute))
				s.editor.saved.AutoCoreML = true
				s.tick(now.Add(3 * time.Minute))
				awaitCompileEvent(t, started)
				s.cancelCompile()
			}
		})
	}
}

func TestPrebuiltFollowsOfficialAlphaWithoutLocalBuild(t *testing.T) {
	s, now := clockFixture(t)
	cfg := s.editor.saved
	cfg.Profiles[0].Timers = nil
	cfg.CoreChannel = "alpha"
	home := s.editor.home
	install := func(version string) {
		root := filepath.Join(home, "runtime", version)
		if err := os.MkdirAll(filepath.Join(root, "resource"), 0700); err != nil {
			t.Fatal(err)
		}
		doc := `{"active":{"core":"` + version + `","ci_run":88}}`
		if err := os.WriteFile(filepath.Join(root, "libMaaCore.dylib"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "installation.json"), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	s.update = func(ctx context.Context, dir, action, channel string, opts update.Options, log func(string)) error {
		if action != "install-coreml" || opts.AutoCoreML || channel != "alpha" || dir != home {
			t.Error("unexpected action", action, opts.AutoCoreML, channel)
		}
		calls++
		return errors.New("not published yet")
	}
	tick := func(want int) {
		t.Helper()
		s.tick(now)
		waitOperation(t, s)
		if calls != want || s.snapshot().Compiling {
			t.Fatal("unexpected downloads or build", calls, want)
		}
		now = now.Add(time.Minute)
	}
	install("v1.0.0-1-g1234567")
	tick(0)
	cfg.AutoPrebuilt = true
	tick(1)
	tick(1)
	now = now.Add(time.Duration(cfg.UpdateHours) * time.Hour)
	tick(2)
	install("v1.0.0-2-gabcdef0")
	tick(3)
	install("v1.0.0-2-gabcdef0+mygo.coreml.2")
	now = now.Add(24 * time.Hour)
	tick(4)
	install("v1.0.0-2-gabcdef0+mygo.coreml.3")
	now = now.Add(24 * time.Hour)
	tick(4)
}
