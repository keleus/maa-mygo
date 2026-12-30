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
