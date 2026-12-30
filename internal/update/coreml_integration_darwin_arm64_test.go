//go:build maacore_integration

package update

import (
	"encoding/json"
	"os"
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
	for _, model := range []string{"skill", "direction", "bars"} {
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
