package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func put(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadOnlyActiveAlpha(t *testing.T) {
	home := t.TempDir()
	run := uint64(19805)
	state := Installation{Active: Runtime{Core: "v6.24.0-beta.1-4-g1b4a608889", CIRun: &run, Base: "2026-12-01", Resource: "2026-12-24 08:20:11", OTA: "20261228_0700"}, Previous: &Runtime{Core: "v6.23.5"}}
	data, err := json.MarshalIndent(state, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	ptr := filepath.Join(home, "installation.json")
	put(t, ptr, data)
	want := []string{filepath.Join(home, "runtime", state.Active.Core), filepath.Join(home, "resources", state.Active.Resource), filepath.Join(home, "ota", state.Active.OTA)}
	for _, layer := range want {
		put(t, filepath.Join(layer, "resource", "sentinel"), []byte("original"))
	}
	lib := filepath.Join(want[0], "libMaaCore.dylib")
	put(t, lib, []byte("alpha"))
	for _, other := range []string{state.Previous.Core, "v99.0.0"} {
		put(t, filepath.Join(home, "runtime", other, "libMaaCore.dylib"), []byte("other"))
	}
	got, err := ReadInstallation(home)
	if err != nil || got.Previous == nil || *got.Previous != *state.Previous || !strings.Contains(got.Active.Label(), "内测版 #19805") {
		t.Fatalf("%+v %v", got, err)
	}
	layers, err := got.Active.Layers(home)
	if err != nil || !slices.Equal(layers, want) {
		t.Fatalf("layers %v %v", layers, err)
	}
	f, s, err := LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	s.CoreChannel = "stable"
	s.AutoCore = true
	if err = f.Save(s); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, read(t, ptr)) || string(read(t, lib)) != "alpha" {
		t.Fatal("client settings modified installation")
	}
	if err = os.Remove(lib); err != nil {
		t.Fatal(err)
	}
	if _, err := got.Active.Layers(home); err == nil {
		t.Fatal("fell back to another version")
	}
	if err := os.Symlink(filepath.Join(home, "runtime", state.Previous.Core, "libMaaCore.dylib"), lib); err != nil {
		t.Fatal(err)
	}
	if _, err := got.Active.Layers(home); err == nil {
		t.Fatal("followed linked library")
	}
	put(t, filepath.Join(home, "runtime", "v6.23.5", "resource", "sentinel"), nil)
	if err := os.Rename(want[0], want[0]+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "runtime", state.Previous.Core), want[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := got.Active.Layers(home); err == nil {
		t.Fatal("followed linked layer")
	}
	if !bytes.Equal(read(t, ptr), data) {
		t.Fatal("repaired pointer implicitly")
	}
}

func TestDamagedManifestIsNeverRepaired(t *testing.T) {
	home := t.TempDir()
	if _, err := ReadInstallation(home); !errors.Is(err, ErrNoCore) {
		t.Fatal(err)
	}
	for _, s := range []string{`{`, `null`, `{}`, `{"active":null}`, `{"active":{"Core":"v1.2.3"}}`,
		`{"active":{"core":"v1.2.3","ci_run":1,"ci_run":null}}`,
		`{"active":{"core":"v1.2.3","ci_run":-1}}`,
		`{"active":{"core":"v1.2.3","ci_run":42,"ci_commit":"abcdef"}}`,
		`{"active":{"core":"v1.2.3","ci_commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`,
		`{"active":{"core":"v1.2.3","ci_run":42,"ci_commit":"","ci_commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`,
		`{"active":{"core":"v1.2.3","base":null}}`,
		`{"active":{"core":"../v1.2.3"}}`,
		`{"active":{"core":"v1.2.3","ota":"../foo"}}`,
		`{"active":{"core":"v1.2.3"},"previous":{"core":"broken"}}`,
		`{"active":{"core":"v1.2.3"}}{}`,
	} {
		path := filepath.Join(home, "installation.json")
		put(t, path, []byte(s))
		if _, err := ReadInstallation(home); err == nil || string(read(t, path)) != s {
			t.Errorf("accepted or rewrote %s", s)
		}
	}
	for _, v := range []string{"v1.2.3", "6.23.5-114-ga0ccdfdb51", "v6.24.0-beta.1+build-id", "v6.23.4+rc-1"} {
		if err := (Runtime{Core: v}).Validate(); err != nil {
			t.Error(v, err)
		}
	}
	for _, v := range []string{"v1.2", "v01.2.3", "v1.0.0-01", "v1.2.3.", "v1.2.18446744073709551616", "v1.2.3/gone"} {
		if err := (Runtime{Core: v}).Validate(); err == nil {
			t.Error("accepted", v)
		}
	}
}

func TestSaveDetectsStaleFileAndPreservesSelection(t *testing.T) {
	home := t.TempDir()
	file, s, err := LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	path := file.path()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("loading wrote a file")
	}
	if err = file.Save(s); err != nil {
		t.Fatal(err)
	}
	before := read(t, path)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe settings mode", err)
	}
	other, old, err := LoadSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Save(s); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.Stat(path); !os.SameFile(info, again) {
		t.Fatal("unchanged file replaced")
	}
	s.Dark = true
	if err = file.Save(s); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.Stat(path); os.SameFile(info, again) {
		t.Fatal("did not replace atomically")
	}
	if err = other.Save(old); err == nil {
		t.Fatal("stale snapshot overwrote edits")
	}
	p := s.Profiles[0]
	if file.Selection(p) != p.Tasks[0].ID {
		t.Fatal("bad default selection")
	}
	if err = file.Remember(p.ID, p.Tasks[2].ID); err != nil {
		t.Fatal(err)
	}
	p.Tasks[2], p.Tasks[0] = p.Tasks[0], p.Tasks[2]
	if file.Selection(p) != p.Tasks[0].ID {
		t.Fatal("selection based on row index")
	}
	if err = file.Remember(p.ID, ""); err != nil {
		t.Fatal(err)
	}
	if current := read(t, path); bytes.Equal(current, before) || !bytes.Contains(current, []byte(`"dark": true`)) {
		t.Fatal("save or navigation failed")
	}
	put(t, path, []byte("{"))
	if err = file.Save(s); err == nil {
		t.Fatal("damaged external settings overwritten")
	}
	if _, _, err = LoadSettings(home); err == nil || string(read(t, path)) != "{" {
		t.Fatal("bad file was reset")
	}
	if hits, _ := filepath.Glob(filepath.Join(home, ".maamac-write-*")); len(hits) > 0 {
		t.Fatal("temporary files leaked")
	}
}

func TestLockLivesUntilFinalClose(t *testing.T) {
	home := t.TempDir()
	lock, err := Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	dup, err := syscall.Dup(int(lock.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if second, err := Lock(home); err == nil {
		second.Close()
		t.Fatal("worker lock lost on parent close")
	}
	syscall.Close(dup)
	lock, err = Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if err = os.Remove(filepath.Join(home, "instance.lock")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("settings.json", filepath.Join(home, "instance.lock")); err != nil {
		t.Fatal(err)
	}
	if _, err = Lock(home); err == nil {
		t.Fatal("followed symlink")
	}
}

func TestPreviewRequiresTemporaryMarkedDirectory(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	home := filepath.Join(tmp, "maamac-test-preview")
	t.Setenv("MAA_MAC_HOME", home)
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewHome(); err == nil {
		t.Fatal("missing marker")
	}
	put(t, filepath.Join(home, ".maamac-test"), nil)
	if _, err := PreviewHome(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"settings.json", "installation.json", "instance.lock", "task-selection.json", "core-data", "results"} {
		path := filepath.Join(home, name)
		if err := os.Symlink(tmp, path); err != nil {
			t.Fatal(err)
		}
		if _, err := PreviewHome(); err == nil {
			t.Errorf("accepted symlink %s", name)
		}
		os.Remove(path)
	}
	path := filepath.Join(home, "data")
	put(t, path, []byte("abc"))
	if _, err := ReadDocument(path, 2); err == nil {
		t.Fatal("accepted oversized file")
	}
	if _, err := ReadDocument(home, 100); err == nil {
		t.Fatal("accepted directory")
	}
}

func TestCoreMLPackageVersions(t *testing.T) {
	run := uint64(19857)
	const official = "v6.24.0-beta.1-18-g778dc3e3c6"
	for suffix, label := range map[string]string{
		"+mygo.coreml.2":         "预编译 Core ML",
		"+mygo.coreml.3":         "Core ML r3",
		"+mygo.coreml.local.abc": "本机 Core ML",
	} {
		rt := Runtime{Core: official + suffix, CIRun: &run}
		if rt.Validate() != nil || rt.OfficialCore() != official || !strings.Contains(rt.Label(), label) {
			t.Fatal(rt, rt.Label())
		}
		rt.CIRun = nil
		if rt.OfficialCore() != rt.Core {
			t.Fatal("rewrote a non-Alpha version")
		}
	}
}
