//go:build maacore_integration

package update

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/store"
)

// Stage a verified archive using the real updater's parser. This test never
// changes the user's installation, selects a remote channel or starts a game.
func TestStageCoreMLRuntime(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "stage-coreml" || os.Getenv("MAA_MAC_TEST") != "1" {
		t.Skip("use scripts/verify-coreml.py")
	}
	home, err := store.PreviewHome()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("HOME") != filepath.Join(home, "user") || os.Getenv("CFFIXED_USER_HOME") != os.Getenv("HOME") {
		t.Fatal("requires isolated_test")
	}
	path := filepath.Join(home, "candidate.zip")
	digest := os.Getenv("MYGO_ARCHIVE_DIGEST")
	if err := validateDigest(digest); err != nil {
		t.Fatal(err)
	}
	got, err := fileSHA256(t.Context(), path)
	if err != nil || got != digest {
		t.Fatalf("invalid package digest: %v", err)
	}
	rt := store.Runtime{Core: os.Getenv("MYGO_ARCHIVE_VERSION")}
	if err := rt.Validate(); err != nil || !strings.Contains(rt.Core, "+mygo.coreml.") {
		t.Fatalf("unexpected core version %q: %v", rt.Core, err)
	}
	root := filepath.Join(home, "runtime")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	content := filepath.Join(root, rt.Core)
	if err := unpackArchive(t.Context(), path, content, corePackage); err != nil {
		t.Fatal(err)
	}
	rt.Base, err = localResourceVersion(content)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Layers(home); err != nil {
		t.Fatal(err)
	}
	models := []string{"skill", "direction", "bars"}
	if strings.HasSuffix(rt.Core, store.PrebuiltCoreMLSuffix) {
		models = append(models, "det", "rec")
	}
	for _, model := range models {
		if !regularFile(filepath.Join(content, "resource", "mygo-coreml", model+".mlmodelc", "coremldata.bin")) {
			t.Fatalf("missing compiled model %s", model)
		}
	}
	data, err := json.Marshal(store.Installation{Active: rt})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "installation.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("verified %s with resources %s", rt.Core, rt.Base)
}

// Run the production install path against a trusted, locally staged r2 ZIP.
// The only executable on this path is the absolute client probe.
func TestInstallCoreMLRuntime(t *testing.T) {
	if os.Getenv("MAA_MAC_CORE_TEST") != "install-coreml" || os.Getenv("MAA_MAC_TEST") != "1" {
		t.Skip("use scripts/verify-coreml.py --seed")
	}
	home, err := store.PreviewHome()
	if err != nil || os.Getenv("HOME") != filepath.Join(home, "user") || os.Getenv("CFFIXED_USER_HOME") != os.Getenv("HOME") {
		t.Fatal("requires isolated_test", err)
	}
	state, err := store.ReadInstallation(home)
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(home, "release")
	note, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m coreMLManifest
	if err = json.Unmarshal(note, &m); err != nil {
		t.Fatal(err)
	}
	if m.Core != state.Active.Core+store.PrebuiltCoreMLSuffix || m.Full.Digest != os.Getenv("MYGO_ARCHIVE_DIGEST") || state.Active.CIRun == nil ||
		m.Target.Release != fmt.Sprintf("coreml-r2-alpha-%d-%d", *state.Active.CIRun, state.Active.CIArtifact) {
		t.Fatal("not a matching r2 Alpha package")
	}
	serveCoreMLTestRelease(t, folder, m.Target.Release, m.Builder.Commit, "success")
	t.Setenv("PATH", t.TempDir())
	probeRuntimeForRun = func(ctx context.Context, dir string, next store.Runtime) error {
		data, _ := json.Marshal(next)
		cmd := exec.CommandContext(ctx, filepath.Join(home, "maa-mygo"), "--probe-runtime", string(data))
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Log(string(out))
		}
		return err
	}
	for _, action := range []string{actionInstallCoreML, actionOfficialCore, actionRollback} {
		if err := Run(t.Context(), home, action, "alpha", func(line string) { t.Log(line) }); err != nil {
			t.Fatal(err)
		}
		installed, err := store.ReadInstallation(home)
		want := state.Active
		if action != actionOfficialCore {
			want.Core = m.Core
		}
		if err != nil || !runtimeEqual(installed.Active, want) {
			t.Fatal(installed, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "coreml-cache")); !os.IsNotExist(err) {
		t.Fatal("unexpected compilation cache")
	}
}
