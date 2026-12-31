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

func TestPrebuiltFollowsOfficialAlpha(t *testing.T) {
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
		if action != "install-coreml" || channel != "alpha" || dir != home {
			t.Error("unexpected action", action, channel)
		}
		calls++
		return errors.New("not published yet")
	}
	tick := func(want int) {
		t.Helper()
		s.tick(now)
		waitOperation(t, s)
		if calls != want {
			t.Fatal("unexpected downloads", calls, want)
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
