package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/keleus/maa-mygo/internal/store"
)

type updateFixture struct {
	mu              sync.Mutex
	base            string
	coreVersion     string
	coreResource    string
	resourceVersion string
	coreArchive     []byte
	resourceArchive []byte
	badDigest       bool
	failResource    bool
	requests        []string
}

func newUpdateFixture(t *testing.T) (*updateFixture, *httptest.Server) {
	t.Helper()
	fixture := &updateFixture{}
	fixture.setRelease(t, "v1.2.3", "2026-01-01 00:00:00", "2026-01-02 00:00:00")
	server := httptest.NewServer(http.HandlerFunc(fixture.serveHTTP))
	fixture.base = server.URL
	t.Cleanup(server.Close)
	return fixture, server
}

func (f *updateFixture) setRelease(t *testing.T, version, base, resource string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.coreVersion = version
	f.coreResource = base
	f.resourceVersion = resource
	f.coreArchive = zipFixture(t, map[string][]byte{
		"bundle/libMaaCore.dylib":      []byte("core-" + version),
		"bundle/resource/version.json": []byte(fmt.Sprintf(`{"last_updated":%q}`, base)),
		"bundle/not-installed.sh":      []byte("ignored"),
	})
	f.resourceArchive = zipFixture(t, map[string][]byte{
		"MaaResource-main/resource/version.json":      []byte(fmt.Sprintf(`{"last_updated":%q}`, resource)),
		"MaaResource-main/resource/item_index.json":   []byte(`{}`),
		"MaaResource-main/resource/tasks/sample.json": []byte(`{"name":"sample"}`),
		"MaaResource-main/README.md":                  []byte("ignored"),
	})
}

func (f *updateFixture) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.URL.RequestURI())
	version := f.coreVersion
	core := append([]byte(nil), f.coreArchive...)
	resource := append([]byte(nil), f.resourceArchive...)
	resourceVersion := f.resourceVersion
	badDigest := f.badDigest
	failResource := f.failResource
	base := f.base
	f.mu.Unlock()

	name := "MAA-" + version + "-macos-runtime-universal.zip"
	official := "/" + upstreamRepository + "/releases/download/" + version + "/" + name
	mirror := "/" + deltaRepository + "/releases/download/" + version + "/" + name
	switch {
	case r.URL.Path == "/repos/"+upstreamRepository+"/releases/latest":
		digest := sha256.Sum256(core)
		hexDigest := hex.EncodeToString(digest[:])
		if badDigest {
			hexDigest = strings.Repeat("0", 64)
		}
		writeJSON(w, map[string]any{
			"tag_name": version, "draft": false, "prerelease": false,
			"html_url": base + "/" + upstreamRepository + "/releases/tag/" + version,
			"assets": []any{map[string]any{
				"name": name, "size": len(core), "digest": "sha256:" + hexDigest,
				"browser_download_url": base + official,
			}},
		})
	case r.URL.Path == mirror || r.URL.Path == official:
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(core)
	case strings.HasSuffix(r.URL.Path, "/manifest.json"):
		http.NotFound(w, r)
	case r.URL.Path == "/resource-version":
		writeJSON(w, map[string]any{"last_updated": resourceVersion})
	case r.URL.Path == "/resource.zip":
		if failResource {
			http.Error(w, "resource unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(resource)
	case strings.HasPrefix(r.URL.Path, "/api/"):
		writeJSON(w, map[string]any{"fixture": r.URL.Path})
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func zipFixture(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, data := range files {
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func useFixtureConfig(t *testing.T, server *httptest.Server) {
	t.Helper()
	oldConfig := configForRun
	oldProbe := probeRuntimeForRun
	configForRun = oldConfig
	configForRun.githubAPI = server.URL
	configForRun.releaseBase = server.URL
	configForRun.nightlyBase = server.URL
	configForRun.deltaBase = server.URL
	configForRun.otaAPI = server.URL + "/api"
	configForRun.resourceVersionURL = server.URL + "/resource-version"
	configForRun.resourceVersionCDN = server.URL + "/resource-version-cdn"
	configForRun.resourceArchiveURL = server.URL + "/resource.zip"
	configForRun.resourceRelayURL = server.URL + "/resource-relay.zip"
	configForRun.resourceTreeURL = server.URL + "/resource-tree"
	configForRun.proxyPrefix = ""
	configForRun.allowHTTP = true
	configForRun.client = server.Client()
	probeRuntimeForRun = func(ctx context.Context, home string, runtime store.Runtime) error {
		if err := contextError(ctx); err != nil {
			return err
		}
		_, err := runtime.Layers(home)
		return err
	}
	t.Cleanup(func() {
		configForRun = oldConfig
		probeRuntimeForRun = oldProbe
	})
}

func TestSetupInstallResourcesAndRollbackWithLocalServer(t *testing.T) {
	fixture, server := newUpdateFixture(t)
	useFixtureConfig(t, server)
	home := t.TempDir()

	var logs []string
	if err := Run(context.Background(), home, actionSetup, "stable", func(line string) { logs = append(logs, line) }); err != nil {
		t.Fatalf("setup failed: %v\n%s", err, strings.Join(logs, "\n"))
	}
	first, err := store.ReadInstallation(home)
	if err != nil {
		t.Fatal(err)
	}
	if first.Active.Core != "v1.2.3" || first.Active.Resource != "2026-01-02 00:00:00" || first.Active.OTA == "" || first.Previous != nil {
		t.Fatalf("unexpected first installation: %#v", first)
	}
	if _, err := first.Active.Layers(home); err != nil {
		t.Fatal(err)
	}
	for _, layer := range []string{
		filepath.Join(home, "runtime", first.Active.Core),
		filepath.Join(home, "resources", first.Active.Resource),
		filepath.Join(home, "ota", first.Active.OTA),
	} {
		if !managed(layer) {
			t.Fatalf("layer is not marked as managed: %s", layer)
		}
	}

	fixture.setRelease(t, "v1.2.4", "2026-01-03 00:00:00", "2026-01-03 00:00:00")
	if err := Run(context.Background(), home, actionInstall, "stable", nil); err != nil {
		t.Fatalf("core update failed: %v", err)
	}
	second, err := store.ReadInstallation(home)
	if err != nil {
		t.Fatal(err)
	}
	if second.Active.Core != "v1.2.4" || second.Active.Resource != "" || second.Previous == nil || second.Previous.Core != "v1.2.3" {
		t.Fatalf("unexpected upgraded installation: %#v", second)
	}
	if second.Active.OTA != first.Active.OTA {
		t.Fatal("a core-only update discarded the OTA layer")
	}

	if err := Run(context.Background(), home, actionRollback, "stable", nil); err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
	rolledBack, err := store.ReadInstallation(home)
	if err != nil {
		t.Fatal(err)
	}
	if rolledBack.Active.Core != "v1.2.3" || rolledBack.Previous == nil || rolledBack.Previous.Core != "v1.2.4" {
		t.Fatalf("rollback did not atomically exchange pointers: %#v", rolledBack)
	}
}

func TestCheckIsReadOnlyAndWrongOfficialDigestPreventsInstall(t *testing.T) {
	fixture, server := newUpdateFixture(t)
	useFixtureConfig(t, server)
	home := t.TempDir()
	if err := Run(context.Background(), home, actionCheck, "stable", nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("check wrote to the data directory: %v", entries)
	}
	fixture.mu.Lock()
	fixture.badDigest = true
	fixture.mu.Unlock()
	if err := Run(context.Background(), home, actionInstall, "stable", nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("wrong official digest was not rejected: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "installation.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed digest check created an installation pointer: %v", err)
	}
}

func TestAutomaticStableUpdateReplacesAlphaWithoutSpecialProtection(t *testing.T) {
	_, server := newUpdateFixture(t)
	useFixtureConfig(t, server)
	home := t.TempDir()
	run := uint64(99)
	alpha := store.Runtime{Core: "v1.2.2-5-gabcdef0", CIRun: &run, Base: "2025-12-31 00:00:00"}
	seedRuntime(t, home, alpha, []byte("old-alpha"))
	writeInstallation(t, home, store.Installation{Active: alpha})

	if err := Run(context.Background(), home, actionAutoCore, "stable", nil); err != nil {
		t.Fatal(err)
	}
	state, err := store.ReadInstallation(home)
	if err != nil {
		t.Fatal(err)
	}
	if state.Active.Core != "v1.2.3" || state.Active.CIRun != nil {
		t.Fatalf("stable selection did not replace alpha: %#v", state.Active)
	}
	if state.Previous == nil || state.Previous.CIRun == nil || *state.Previous.CIRun != run {
		t.Fatalf("alpha was not retained as rollback target: %#v", state.Previous)
	}
}

func TestFailedProbeRestoresPointerAndPublishedDirectory(t *testing.T) {
	fixture, server := newUpdateFixture(t)
	useFixtureConfig(t, server)
	home := t.TempDir()
	old := store.Runtime{Core: "v1.2.2", Base: "2025-12-31 00:00:00"}
	seedRuntime(t, home, old, []byte("old-stable"))
	writeInstallation(t, home, store.Installation{Active: old})
	pointer := filepath.Join(home, "installation.json")
	before, err := os.ReadFile(pointer)
	if err != nil {
		t.Fatal(err)
	}
	probeRuntimeForRun = func(context.Context, string, store.Runtime) error { return errors.New("fixture probe failure") }
	fixture.setRelease(t, "v1.2.4", "2026-01-03 00:00:00", "2026-01-03 00:00:00")

	if err := Run(context.Background(), home, actionAutoCore, "stable", nil); err == nil || !strings.Contains(err.Error(), "fixture probe failure") {
		t.Fatalf("expected probe failure, got %v", err)
	}
	after, err := os.ReadFile(pointer)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("failed probe changed installation.json")
	}
	if _, err := os.Lstat(filepath.Join(home, "runtime", "v1.2.4")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed candidate directory was not rolled back: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(home, "runtime", old.Core, "libMaaCore.dylib")); err != nil || string(got) != "old-stable" {
		t.Fatalf("old runtime changed after failed probe: %q, %v", got, err)
	}
}

func TestSameVersionRepairIsProbedAndRestoredOnFailure(t *testing.T) {
	_, server := newUpdateFixture(t)
	useFixtureConfig(t, server)
	home := t.TempDir()
	broken := store.Runtime{Core: "v1.2.3", Base: "2026-01-01 00:00:00"}
	seedRuntime(t, home, broken, []byte("broken"))
	if err := os.Remove(filepath.Join(home, "runtime", broken.Core, "libMaaCore.dylib")); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(home, "runtime", broken.Core, "original")
	if err := os.WriteFile(original, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	writeInstallation(t, home, store.Installation{Active: broken})
	before, _ := os.ReadFile(filepath.Join(home, "installation.json"))
	probeRuntimeForRun = func(context.Context, string, store.Runtime) error { return errors.New("repair rejected") }

	if err := Run(context.Background(), home, actionInstall, "stable", nil); err == nil || !strings.Contains(err.Error(), "repair rejected") {
		t.Fatalf("same-version repair was not probed: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(home, "installation.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("same-version repair rewrote the pointer on failure")
	}
	if got, err := os.ReadFile(original); err != nil || string(got) != "preserve" {
		t.Fatalf("failed repair did not restore the former directory: %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(home, "runtime", broken.Core, "libMaaCore.dylib")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed repair left the candidate library active: %v", err)
	}
}

func TestResourceFailureRollsBackNewCoreBeforeActivation(t *testing.T) {
	fixture, server := newUpdateFixture(t)
	useFixtureConfig(t, server)
	home := t.TempDir()
	old := store.Runtime{Core: "v1.2.2", Base: "2025-12-31 00:00:00"}
	seedRuntime(t, home, old, []byte("old"))
	writeInstallation(t, home, store.Installation{Active: old})
	pointer := filepath.Join(home, "installation.json")
	before, _ := os.ReadFile(pointer)
	fixture.mu.Lock()
	fixture.failResource = true
	fixture.mu.Unlock()

	err := Run(context.Background(), home, actionAutoAll, "stable", nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("expected resource error, got %v", err)
	}
	after, _ := os.ReadFile(pointer)
	if !bytes.Equal(before, after) {
		t.Fatal("partial auto-all update changed active pointer")
	}
	if _, err := os.Lstat(filepath.Join(home, "runtime", "v1.2.3")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partially published core survived rollback: %v", err)
	}
}

func TestDownloadCancellationRemovesPartialFile(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10485760")
		_, _ = w.Write(make([]byte, 128<<10))
		if flush, ok := w.(http.Flusher); ok {
			flush.Flush()
		}
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	home := t.TempDir()
	u := updater{ctx: ctx, home: home, cfg: configForRun, log: func(string) {}}
	u.cfg.allowHTTP = true
	u.cfg.client = server.Client()
	destination := filepath.Join(home, "partial.zip")
	done := make(chan error, 1)
	go func() { done <- u.download(server.URL, destination, 10<<20, nil) }()
	<-started
	cancel()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "已取消") {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial download was retained: %v", err)
	}
}

func seedRuntime(t *testing.T, home string, runtime store.Runtime, library []byte) {
	t.Helper()
	root := filepath.Join(home, "runtime", runtime.Core)
	if err := os.MkdirAll(filepath.Join(root, "resource"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "libMaaCore.dylib"), library, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "resource", "version.json"), []byte(fmt.Sprintf(`{"last_updated":%q}`, runtime.Base)), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".maa-managed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func writeInstallation(t *testing.T, home string, state store.Installation) {
	t.Helper()
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "installation.json"), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestUnpackRejectsTraversalSymlinkAndDuplicatePaths(t *testing.T) {
	for _, test := range []struct {
		name    string
		entries []zipTestEntry
	}{
		{"parent", []zipTestEntry{{"../escape", 0, []byte("bad")}}},
		{"nested-parent", []zipTestEntry{{"bundle/resource/../../escape", 0, []byte("bad")}}},
		{"absolute", []zipTestEntry{{"/absolute", 0, []byte("bad")}}},
		{"symlink", []zipTestEntry{{"bundle/resource/link", os.ModeSymlink | 0777, []byte("../../escape")}}},
		{"duplicate", []zipTestEntry{{"bundle/resource/a", 0, []byte("a")}, {"bundle/resource/a", 0, []byte("b")}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			archive := filepath.Join(root, "bad.zip")
			writeZipEntries(t, archive, test.entries)
			if err := unpackArchive(context.Background(), archive, filepath.Join(root, "out"), resourcePackage); err == nil {
				t.Fatal("unsafe archive was accepted")
			}
			if _, err := os.Lstat(filepath.Join(root, "escape")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("archive escaped destination: %v", err)
			}
		})
	}
}

func TestUnpackRejectsInvalidLibraryAliases(t *testing.T) {
	const name = "bundle/libonnxruntime.dylib"
	const target = "libonnxruntime.1.29.0.dylib"
	link := func(path, value string) zipTestEntry {
		return zipTestEntry{path, os.ModeSymlink, []byte(value)}
	}
	alias := link(name, target)
	library := zipTestEntry{"bundle/" + target, 0, []byte("onnx")}
	for _, test := range []struct {
		name    string
		kind    packageKind
		entries []zipTestEntry
	}{
		{"resource-package", resourcePackage, []zipTestEntry{alias, library}},
		{"nested", corePackage, []zipTestEntry{link("bundle/resource/libonnxruntime.dylib", target), library}},
		{"unknown", corePackage, []zipTestEntry{link("bundle/other.dylib", target), library}},
		{"wrong-library", corePackage, []zipTestEntry{link("bundle/libopencv_world4.dylib", target), library}},
		{"absolute", corePackage, []zipTestEntry{link(name, "/"+target), library}},
		{"traversal", corePackage, []zipTestEntry{link(name, "../"+target), library}},
		{"oversize", corePackage, []zipTestEntry{link(name, "libonnxruntime."+strings.Repeat("1", 256)+".dylib")}},
		{"invalid-version", corePackage, []zipTestEntry{link(name, "libonnxruntime.1..2.dylib"), {"bundle/libonnxruntime.1..2.dylib", 0, nil}}},
		{"missing", corePackage, []zipTestEntry{alias}},
		{"wrong-root", corePackage, []zipTestEntry{alias, {"other/" + target, 0, nil}}},
		{"chain", corePackage, []zipTestEntry{alias, link("bundle/"+target, "other.dylib")}},
		{"duplicate", corePackage, []zipTestEntry{alias, library, {name, 0, nil}}},
		{"special", corePackage, []zipTestEntry{alias, {"bundle/" + target, os.ModeNamedPipe, nil}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			archive := filepath.Join(root, "bad.zip")
			writeZipEntries(t, archive, test.entries)
			if err := unpackArchive(context.Background(), archive, filepath.Join(root, "out"), test.kind); err == nil {
				t.Fatal("unsafe archive was accepted")
			}
		})
	}
}

type zipTestEntry struct {
	name string
	mode os.FileMode
	data []byte
}

func writeZipEntries(t *testing.T, destination string, entries []zipTestEntry) {
	t.Helper()
	file, err := os.Create(destination)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Store}
		if entry.mode != 0 {
			header.SetMode(entry.mode)
		}
		out, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestGitTreeRequiresExactBlobSetAndDigest(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "resource"), 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte("hello\n")
	file := filepath.Join(root, "resource", "test")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha1.New()
	_, _ = fmt.Fprintf(hash, "blob %d%c", len(data), byte(0))
	_, _ = hash.Write(data)
	truncated := false
	tree := gitTree{Truncated: &truncated, Items: []gitTreeItem{{Path: "resource/test", Type: "blob", Mode: "100644", SHA: hex.EncodeToString(hash.Sum(nil))}}}
	u := updater{ctx: context.Background(), home: root, log: func(string) {}}
	if err := u.verifyGitTree(root, tree); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "resource", "extra"), []byte("extra"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := u.verifyGitTree(root, tree); err == nil {
		t.Fatal("extra resource file was accepted")
	}
	if err := os.Remove(filepath.Join(root, "resource", "extra")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("other\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := u.verifyGitTree(root, tree); err == nil {
		t.Fatal("wrong Git blob digest was accepted")
	}
}

func TestVersionPrecedenceAndDeltaManifestValidation(t *testing.T) {
	ordered := []string{"v1.2.3-alpha.1", "v1.2.3-beta.1", "v1.2.3-rc.1", "v1.2.3", "v1.2.4"}
	for index := 1; index < len(ordered); index++ {
		left, err := parseVersion(ordered[index-1])
		if err != nil {
			t.Fatal(err)
		}
		right, err := parseVersion(ordered[index])
		if err != nil {
			t.Fatal(err)
		}
		if compareVersions(left, right) >= 0 {
			t.Fatalf("wrong version order: %s >= %s", ordered[index-1], ordered[index])
		}
	}
	for _, invalid := range []string{"v1.2", "v01.2.3", "v1.2.3-01", "../v1.2.3"} {
		if _, err := parseVersion(invalid); err == nil {
			t.Fatalf("invalid version accepted: %s", invalid)
		}
	}
	official := releaseAsset{size: 100, digest: "sha256:" + strings.Repeat("a", 64)}
	manifest := deltaManifest{Format: 1, From: "v1.2.2", To: "v1.2.3", Size: 100, Digest: official.digest,
		Files: []deltaMember{{Path: "libMaaCore.dylib", Offset: 10, Compressed: 3, Size: 3, Edits: []int64{0}}}}
	if literals, blocks, err := manifest.validate("v1.2.2", "v1.2.3", official); err != nil || literals != 97 || blocks != 3 {
		t.Fatalf("valid delta manifest failed: %d %d %v", literals, blocks, err)
	}
	manifest.Files[0].Path = "resource/../settings.json"
	if _, _, err := manifest.validate("v1.2.2", "v1.2.3", official); err == nil {
		t.Fatal("unsafe delta path was accepted")
	}
}

func TestDeltaReconstructionUsesLocalFilesWithoutChangingThem(t *testing.T) {
	if _, err := os.Stat("/usr/bin/zip"); err != nil {
		t.Skip("system zip is required by the v1 delta format")
	}
	home := t.TempDir()
	current := store.Runtime{Core: "v1.2.2", Base: "2026-01-01 00:00:00"}
	seedRuntime(t, home, current, []byte("old"))

	target := storedZipFixture(t, "bundle/libMaaCore.dylib", []byte("new"))
	offset := bytes.Index(target, []byte("new"))
	if offset < 0 {
		t.Fatal("target fixture did not contain stored payload")
	}
	digest := sha256.Sum256(target)
	official := releaseAsset{size: int64(len(target)), digest: "sha256:" + hex.EncodeToString(digest[:])}
	manifest := map[string]any{
		"format": 1, "from": current.Core, "to": "v1.2.3", "size": len(target), "digest": official.digest,
		"files": []any{[]any{"libMaaCore.dylib", offset, 3, 3, []any{0}}},
	}
	manifestBytes, _ := json.Marshal(manifest)
	patch := filepath.Join(home, "patch.zip")
	writeZipEntries(t, patch, []zipTestEntry{
		{"manifest.json", 0, manifestBytes},
		{"blocks", 0, []byte("new")},
		{"literals", 0, append(append([]byte(nil), target[:offset]...), target[offset+3:]...)},
	})
	destination := filepath.Join(home, "rebuilt.zip")
	u := updater{ctx: context.Background(), home: home, log: func(string) {}}
	if err := u.rebuildDelta(patch, destination, current, "v1.2.3", official); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rebuilt, target) {
		t.Fatal("rebuilt ZIP differs from official archive")
	}
	if got, _ := os.ReadFile(filepath.Join(home, "runtime", current.Core, "libMaaCore.dylib")); string(got) != "old" {
		t.Fatal("delta reconstruction modified the active baseline")
	}
}

func storedZipFixture(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
