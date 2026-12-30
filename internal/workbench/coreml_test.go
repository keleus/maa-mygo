package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/update"
	"github.com/keleus/maa-mygo/internal/worker"
)

func awaitCompileEvent(t *testing.T, event <-chan struct{}) {
	t.Helper()
	select {
	case <-event:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for compiler or queue")
	}
}

func TestCoreMLUpdateAndScheduledQueueOverlap(t *testing.T) {
	s, now := clockFixture(t)
	s.editor.saved.AutoCoreML = true
	s.editor.saved.Profiles[0].ScheduledStart = "skip"
	started, release := make(chan struct{}), make(chan struct{})
	s.update = func(ctx context.Context, home, action, channel string, opts update.Options, log func(string)) error {
		switch action {
		case "auto-resources":
			if !opts.AutoCoreML || opts.QueueCoreML == nil {
				t.Error("automatic updates must submit the build")
				return nil
			}
			opts.QueueCoreML()
			return nil
		case "build-coreml":
			opts.CompileProgress("编译中", 1, 2)
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				t.Error("parent update or scheduled queue cancelled the compiler")
				return ctx.Err()
			}
		default:
			t.Error(action)
			return nil
		}
	}
	s.mu.Lock()
	parent := s.beginLocked(s.ctx, "auto-resources", true)
	s.mu.Unlock()
	s.background(parent, s.editor.settings(), model.Profile{}, nil)
	awaitCompileEvent(t, started)
	if state := s.snapshot(); state.Busy || !state.Compiling || state.CompileDone != 1 {
		t.Fatal("the update should leave only the compiler running", state)
	}
	s.mu.Lock()
	build := s.build
	s.mu.Unlock()
	if err := s.startCompile(false); err == nil {
		t.Fatal("accepted duplicate build")
	}
	for _, action := range []string{"install", "resources", "rollback", "install-coreml", "use-official-core", "install-client"} {
		if op, err := s.acquire(t.Context(), action); err == nil {
			s.finish(op, nil)
			t.Fatal("allowed runtime replacement while compiling", action)
		}
	}

	ci := uint64(88)
	local := store.Runtime{Core: "v1.2.3" + store.LocalCoreMLSuffix + "123", CIRun: &ci, Resource: "2026-12-21", OTA: "123"}
	// Capture the actual worker requests without connecting to a device.
	home := s.editor.home
	t.Setenv("MAA_MAC_HOME", home)
	raw, err := json.Marshal(store.Installation{Active: local})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "installation.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	s.runner.Binary = filepath.Join(home, "fake-worker")
	if err := os.WriteFile(s.runner.Binary, []byte(`#!/bin/sh
IFS= read -r request || exit 1
printf '%s' "$request" > "$MAA_MAC_HOME/request.json"
echo '@maamac:worker-completed'
`), 0700); err != nil {
		t.Fatal(err)
	}
	s.runner.Lock, err = store.Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.runner.Lock.Close()
	checkRequest := func(mode, core string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(home, "request.json"))
		if err != nil {
			t.Fatal(err)
		}
		var req worker.Request
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		if req.Mode != mode || req.Runtime.Core != core || req.Runtime.Resource != local.Resource || req.Runtime.OTA != local.OTA {
			t.Fatal(req.Mode, req.Runtime)
		}
	}
	running, resume := make(chan struct{}), make(chan struct{})
	s.performRun = func(ctx context.Context, p model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		close(running)
		select {
		case <-resume:
			// The candidate was activated before the worker even read the manifest.
			return s.execute(ctx, p, mode, nil, log)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.tick(now)
	awaitCompileEvent(t, running)
	if state := s.snapshot(); !state.Busy || !state.Compiling || state.CompileDone != 1 {
		t.Fatal("missing concurrent queue and build", state)
	}
	close(release)
	awaitCompileEvent(t, build.done)
	if state := s.snapshot(); !state.Busy || state.Compiling || state.CompileTotal != 0 || state.Title != labels["scheduled"] {
		t.Fatal("build completion disturbed the queue", state)
	}
	close(resume)
	waitOperation(t, s)
	checkRequest("Scheduled", local.OfficialCore())
	s.performRun = s.execute
	if err := s.perform(t.Context(), "run", "", nil); err != nil {
		t.Fatal(err)
	}
	checkRequest("Queue", local.Core)
}

func TestCoreMLAndManualQueueCancelIndependently(t *testing.T) {
	s, _ := clockFixture(t)
	started := make(chan struct{})
	s.update = func(ctx context.Context, home, action, channel string, opts update.Options, log func(string)) error {
		opts.CompileProgress("回放中", 0, 0)
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	if err := s.startCompile(false); err != nil {
		t.Fatal(err)
	}
	awaitCompileEvent(t, started)
	s.mu.Lock()
	build := s.build
	s.mu.Unlock()
	s.performRun = func(ctx context.Context, p model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		s.stop()
		return ctx.Err()
	}
	if err := s.perform(t.Context(), "run", "", nil); !errors.Is(err, context.Canceled) {
		t.Fatal("stop did not cancel the manual run", err)
	}
	if state := s.snapshot(); state.Busy || !state.Compiling || state.CompileMessage != "回放中" || build.ctx.Err() != nil {
		t.Fatal("stop disturbed the compiler", state)
	}
	s.performRun = func(ctx context.Context, p model.Profile, mode string, _ *rest.Revisit, log func(string)) error {
		s.cancelCompile()
		awaitCompileEvent(t, build.done)
		return ctx.Err()
	}
	if err := s.perform(t.Context(), "run", "", nil); err != nil || s.snapshot().Compiling {
		t.Fatal("cancelling compilation disturbed the task", err)
	}
}
