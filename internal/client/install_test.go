package client

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/store"
)

func TestBundleVerificationUsesExactMetadataArchitectureAndSignature(t *testing.T) {
	app := filepath.Join(t.TempDir(), AppName+".app")
	binaryPath := filepath.Join(app, "Contents", "MacOS", AppName)
	if err := os.MkdirAll(filepath.Dir(binaryPath), 0700); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 8)
	binary.LittleEndian.PutUint32(header[:4], 0xfeedfacf)
	binary.LittleEndian.PutUint32(header[4:], 0x0100000c)
	if err := os.WriteFile(binaryPath, append(header, []byte("synthetic Mach-O")...), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte("synthetic; parsed by fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	metadata := map[string]string{
		"CFBundleIdentifier": Bundle, "CFBundleShortVersionString": "9.0.0", "CFBundleExecutable": AppName,
	}
	output := func(_ context.Context, command string, args ...string) ([]byte, error) {
		if command != "/usr/bin/plutil" || len(args) != 6 || args[0] != "-extract" {
			return nil, errors.New("unexpected metadata command")
		}
		return []byte(metadata[args[1]] + "\n"), nil
	}
	signatureOK := func(_ context.Context, command string, args ...string) error {
		if command != "/usr/bin/codesign" || !reflect.DeepEqual(args, []string{"--verify", "--deep", "--strict", app}) {
			return errors.New("unexpected signature command")
		}
		return nil
	}
	if err := verifyWith(context.Background(), app, "9.0.0", output, signatureOK); err != nil {
		t.Fatalf("valid synthetic signed bundle failed: %v", err)
	}

	metadata["CFBundleIdentifier"] = "other.bundle"
	if err := verifyWith(context.Background(), app, "9.0.0", output, signatureOK); err == nil || !strings.Contains(err.Error(), "标识") {
		t.Fatalf("wrong bundle identifier passed: %v", err)
	}
	metadata["CFBundleIdentifier"] = Bundle
	if err := verifyWith(context.Background(), app, "9.0.0", output, func(context.Context, string, ...string) error {
		return errors.New("bad signature")
	}); err == nil || !strings.Contains(err.Error(), "签名") {
		t.Fatalf("bad code signature passed: %v", err)
	}

	binary.LittleEndian.PutUint32(header[4:], 0x01000007)
	if err := os.WriteFile(binaryPath, header, 0700); err != nil {
		t.Fatal(err)
	}
	if err := verifyWith(context.Background(), app, "9.0.0", output, signatureOK); err == nil || !strings.Contains(err.Error(), "Apple Silicon") {
		t.Fatalf("wrong architecture passed: %v", err)
	}

	link := filepath.Join(t.TempDir(), AppName+".app")
	if err := os.Symlink(app, link); err != nil {
		t.Fatal(err)
	}
	if err := verifyWith(context.Background(), link, "9.0.0", output, signatureOK); err == nil || !strings.Contains(err.Error(), "目录无效") {
		t.Fatalf("symlink application passed: %v", err)
	}
}

func TestSignatureContinuityAllowsOnlyPinnedFirstReleaseOrExactIdentity(t *testing.T) {
	t.Run("ad hoc to pinned release", func(t *testing.T) {
		certificates := map[string]string{"old": "", "new": releaseCertificate}
		err := continuityWith(context.Background(), "old", "new",
			func(_ context.Context, app string) (string, error) { return certificates[app], nil },
			func(context.Context, string) (string, error) {
				t.Fatal("requirements should not be read")
				return "", nil
			},
			func(context.Context, string, string) error { t.Fatal("requirement should not be verified"); return nil },
		)
		if err != nil {
			t.Fatal(err)
		}
	})

	for name, certificates := range map[string]map[string]string{
		"unsigned candidate":       {"old": "", "new": ""},
		"untrusted first identity": {"old": "", "new": strings.Repeat("1", 64)},
		"changed identity":         {"old": strings.Repeat("2", 64), "new": strings.Repeat("3", 64)},
	} {
		t.Run(name, func(t *testing.T) {
			err := continuityWith(context.Background(), "old", "new",
				func(_ context.Context, app string) (string, error) { return certificates[app], nil },
				func(context.Context, string) (string, error) { return "rule", nil },
				func(context.Context, string, string) error { return nil },
			)
			if err == nil {
				t.Fatal("untrusted signature transition passed")
			}
		})
	}

	identity := strings.Repeat("4", 64)
	certificates := func(context.Context, string) (string, error) { return identity, nil }
	requirements := map[string]string{"old": `identifier "local.maamac.desktop"`, "new": `identifier "local.maamac.desktop"`}
	verified := false
	err := continuityWith(context.Background(), "old", "new", certificates,
		func(_ context.Context, app string) (string, error) { return requirements[app], nil },
		func(_ context.Context, rule, app string) error {
			verified = rule == requirements["old"] && app == "new"
			return nil
		})
	if err != nil || !verified {
		t.Fatalf("matching identity and requirement failed: %v, verified=%v", err, verified)
	}
	requirements["new"] = "changed rule"
	if err := continuityWith(context.Background(), "old", "new", certificates,
		func(_ context.Context, app string) (string, error) { return requirements[app], nil },
		func(context.Context, string, string) error { return nil }); err == nil {
		t.Fatal("changed designated requirement passed")
	}
}

type replaceFixture struct {
	root, home, current, stage, candidate string
	prepared                              *Prepared
}

func newReplaceFixture(t *testing.T) replaceFixture {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "Application Support", "MaaMac")
	current := filepath.Join(root, "Applications", AppName+".app")
	stage := filepath.Join(root, "cache", "client-stage")
	candidate := filepath.Join(stage, AppName+".app")
	for _, dir := range []string{home, current, candidate} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(current, "old"), []byte("old-client"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidate, "new"), []byte("new-client"), 0600); err != nil {
		t.Fatal(err)
	}
	return replaceFixture{
		root: root, home: home, current: current, stage: stage, candidate: candidate,
		prepared: &Prepared{Tag: "v999.0.0", current: current, stage: stage},
	}
}

func testExchange(first, second string) error {
	temporary := first + ".test-exchange"
	if err := os.Rename(first, temporary); err != nil {
		return err
	}
	if err := os.Rename(second, first); err != nil {
		_ = os.Rename(temporary, first)
		return err
	}
	if err := os.Rename(temporary, second); err != nil {
		_ = os.Rename(first, temporary+".candidate")
		_ = os.Rename(second, first)
		_ = os.Rename(temporary+".candidate", second)
		return err
	}
	return nil
}

func TestReplaceHandlesInitialSwapRestartAndRollbackFailures(t *testing.T) {
	t.Run("initial swap failure", func(t *testing.T) {
		fixture := newReplaceFixture(t)
		relaunched := false
		err := fixture.prepared.replace(fixture.candidate, func(string, string) error {
			return errors.New("exchange unavailable")
		}, func() error {
			relaunched = true
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "无法原子替换") || relaunched {
			t.Fatalf("wrong initial-swap result: %v, relaunched=%v", err, relaunched)
		}
		assertBundleMarker(t, fixture.current, "old", "old-client")
		assertBundleMarker(t, fixture.candidate, "new", "new-client")
	})

	t.Run("restart failure rolls back", func(t *testing.T) {
		fixture := newReplaceFixture(t)
		err := fixture.prepared.replace(fixture.candidate, testExchange, func() error {
			assertBundleMarker(t, fixture.current, "new", "new-client")
			return errors.New("relaunch unavailable")
		})
		if err == nil || !strings.Contains(err.Error(), "已恢复原应用") {
			t.Fatalf("restart failure was not reported as rolled back: %v", err)
		}
		assertBundleMarker(t, fixture.current, "old", "old-client")
		assertBundleMarker(t, fixture.candidate, "new", "new-client")
		if fixture.prepared.stage != fixture.stage {
			t.Fatal("retryable candidate was discarded after successful rollback")
		}
	})

	t.Run("rollback failure preserves old bundle in staging", func(t *testing.T) {
		fixture := newReplaceFixture(t)
		calls := 0
		swap := func(first, second string) error {
			calls++
			if calls == 2 {
				return errors.New("rollback unavailable")
			}
			return testExchange(first, second)
		}
		err := fixture.prepared.replace(fixture.candidate, swap, func() error { return errors.New("relaunch unavailable") })
		if err == nil || !strings.Contains(err.Error(), "未能自动回退") || !strings.Contains(err.Error(), fixture.candidate) {
			t.Fatalf("rollback failure did not expose recovery location: %v", err)
		}
		assertBundleMarker(t, fixture.current, "new", "new-client")
		assertBundleMarker(t, fixture.candidate, "old", "old-client")
		if fixture.prepared.stage != "" {
			t.Fatal("Close could still erase the only old bundle after rollback failure")
		}
		fixture.prepared.Close()
		assertBundleMarker(t, fixture.candidate, "old", "old-client")
	})
}

func TestClientExchangeLeavesExternalAlphaRuntimeAndConfigurationUnchanged(t *testing.T) {
	fixture := newReplaceFixture(t)
	run := uint64(19764)
	active := store.Runtime{
		Core: "v6.23.5-114-ga0ccdfdb51", CIRun: &run, Base: "2026-12-27 00:00:00",
		Resource: "2026-12-28 12:34:56", OTA: "123456789",
	}
	previous := store.Runtime{Core: "v6.23.5", Base: "2026-12-20 00:00:00"}
	seedClientRuntime(t, fixture.home, active, "alpha")
	seedClientRuntime(t, fixture.home, previous, "stable")
	state := store.Installation{Active: active, Previous: &previous}
	manifest, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	manifest = append(manifest, '\n')
	settings := []byte("{\n  \"version\": 1,\n  \"core_channel\": \"alpha\",\n  \"opaque\": \"keep exact bytes\"\n}\n")
	if err := os.WriteFile(filepath.Join(fixture.home, "installation.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture.home, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	before := snapshotTree(t, fixture.home)

	// First simulate a post-exchange launch failure. The app must roll back
	// without consulting or rewriting the Alpha runtime pointer.
	err = fixture.prepared.replace(fixture.candidate, testExchange, func() error {
		assertBundleMarker(t, fixture.current, "new", "new-client")
		return errors.New("simulated launch failure")
	})
	if err == nil {
		t.Fatal("simulated launch failure unexpectedly succeeded")
	}
	assertBundleMarker(t, fixture.current, "old", "old-client")
	assertExternalState(t, fixture.home, before, active, previous, settings)

	// A successful client-only exchange likewise changes only the .app paths.
	if err := fixture.prepared.replace(fixture.candidate, testExchange, func() error {
		assertBundleMarker(t, fixture.current, "new", "new-client")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertBundleMarker(t, fixture.current, "new", "new-client")
	assertBundleMarker(t, fixture.candidate, "old", "old-client")
	assertExternalState(t, fixture.home, before, active, previous, settings)

	fixture.prepared.Close()
	if _, err := os.Lstat(fixture.stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("client staging was not cleaned: %v", err)
	}
	assertExternalState(t, fixture.home, before, active, previous, settings)
}

func assertBundleMarker(t *testing.T, bundle, name, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(bundle, name))
	if err != nil || string(data) != want {
		t.Fatalf("bundle marker %s/%s = %q, %v; want %q", bundle, name, data, err, want)
	}
}

func seedClientRuntime(t *testing.T, home string, runtime store.Runtime, sentinel string) {
	t.Helper()
	core := filepath.Join(home, "runtime", runtime.Core)
	if err := os.MkdirAll(filepath.Join(core, "resource"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"libMaaCore.dylib": []byte(sentinel), ".maa-managed": nil, "sentinel": []byte(sentinel),
	} {
		if err := os.WriteFile(filepath.Join(core, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.Resource != "" {
		resource := filepath.Join(home, "resources", runtime.Resource)
		if err := os.MkdirAll(filepath.Join(resource, "resource"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(resource, ".maa-managed"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(resource, "sentinel"), []byte(sentinel+"-resource"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.OTA != "" {
		ota := filepath.Join(home, "ota", runtime.OTA)
		if err := os.MkdirAll(filepath.Join(ota, "resource"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ota, ".maa-managed"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ota, "sentinel"), []byte(sentinel+"-ota"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func snapshotTree(t *testing.T, root string) map[string][]byte {
	t.Helper()
	result := make(map[string][]byte)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		result[filepath.ToSlash(relative)] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func assertExternalState(t *testing.T, home string, before map[string][]byte, active, previous store.Runtime, settings []byte) {
	t.Helper()
	after := snapshotTree(t, home)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("client exchange changed external state\nbefore=%v\nafter=%v", mapSizes(before), mapSizes(after))
	}
	data, err := os.ReadFile(filepath.Join(home, "settings.json"))
	if err != nil || !bytes.Equal(data, settings) {
		t.Fatalf("settings.json changed: %q, %v", data, err)
	}
	installation, err := store.ReadInstallation(home)
	if err != nil {
		t.Fatal(err)
	}
	if installation.Active.Core != active.Core || installation.Active.CIRun == nil || *installation.Active.CIRun != *active.CIRun || installation.Previous == nil || installation.Previous.Core != previous.Core {
		t.Fatalf("Alpha installation changed: %#v", installation)
	}
}

func mapSizes(values map[string][]byte) map[string]string {
	result := make(map[string]string, len(values))
	for name, data := range values {
		result[name] = fmt.Sprintf("%d:%x", len(data), data)
	}
	return result
}
