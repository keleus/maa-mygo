package update

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/store"
)

func TestInitialCompileAfterNoopAndRememberSuccess(t *testing.T) {
	_, server := newUpdateFixture(t)
	useFixtureConfig(t, server)
	home, _ := localSeed(t)
	calls := 0
	configForRun.localBuilder = func(_ context.Context, stage string, job localBuild) error {
		calls++
		if calls == 1 {
			return errors.New("offline")
		}
		fakeBuild(t, stage, job)
		return nil
	}
	run := func(action string, enabled bool, wantCalls int, wantBuilt bool) {
		t.Helper()
		err := RunWithOptions(t.Context(), home, action, "alpha", Options{AutoCoreML: enabled}, nil)
		state, readErr := store.ReadInstallation(home)
		if err != nil || readErr != nil || calls != wantCalls || state.HasBuiltCoreML() != wantBuilt {
			t.Fatal(calls, state, readErr, err)
		}
	}
	run(actionResources, false, 0, false)
	run(actionResources, true, 1, false)
	run(actionResources, true, 2, true)
	run(actionOfficialCore, true, 2, true)
	run(actionResources, true, 2, true)
	run(actionResources, true, 2, true)
}

func TestLegacyCoreMLSourcePin(t *testing.T) {
	run := uint64(19806)
	rt := store.Runtime{Core: "v6.24.0-beta.1-5-g1b82605302", CIRun: &run}
	u := updater{ctx: t.Context()}
	got, err := u.sourceCommit(rt)
	if err != nil || got != "1b82605302a9c041ea080f3e3093623d59b06de6" {
		t.Fatal(got, err)
	}
	rt.CICommit = strings.Repeat("a", 40)
	if _, err = u.sourceCommit(rt); err == nil {
		t.Fatal("ignored conflicting manifest")
	}
	rt.CICommit = ""
	run++
	if _, err = u.sourceCommit(rt); err == nil {
		t.Fatal("pin reused across runs")
	}
}
