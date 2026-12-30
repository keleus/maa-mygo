package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

func TestBetaResolutionBindsOfficialFeedTagAndReleaseAsset(t *testing.T) {
	const tag = "v2.0.0-beta.2"
	archive := storedZipFixture(t, "bundle/libMaaCore.dylib", []byte("beta"))
	digest := sha256.Sum256(archive)
	var base string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := "MAA-" + tag + "-macos-runtime-universal.zip"
		release := map[string]any{
			"tag_name": tag, "html_url": base + "/" + upstreamRepository + "/releases/tag/" + tag,
			"draft": false, "prerelease": true,
			"assets": []any{map[string]any{
				"name": name, "size": len(archive), "digest": "sha256:" + hex.EncodeToString(digest[:]),
				"browser_download_url": base + "/" + upstreamRepository + "/releases/download/" + tag + "/" + name,
			}},
		}
		switch r.URL.Path {
		case "/api/version/beta.json":
			writeJSON(w, map[string]any{"version": tag, "details": release})
		case "/repos/" + upstreamRepository + "/releases/tags/" + tag:
			writeJSON(w, release)
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	base = server.URL
	cfg := configForRun
	cfg.githubAPI = base
	cfg.releaseBase = base
	cfg.otaAPI = base + "/api"
	cfg.allowHTTP = true
	cfg.client = server.Client()
	u := updater{ctx: context.Background(), home: t.TempDir(), channel: "beta", cfg: cfg, log: func(string) {}}
	candidate, err := u.resolveCandidate(store.Runtime{})
	if err != nil {
		t.Fatal(err)
	}
	if candidate.release == nil || candidate.release.TagName != tag || candidate.backup {
		t.Fatalf("unexpected beta candidate: %#v", candidate)
	}
}

func TestAlphaResolutionAndArtifactExtractionRequireTrustedWorkflow(t *testing.T) {
	commit := "abcdef0123456789abcdef0123456789abcdef01"
	version := "v2.0.0-5-g" + commit[:10]
	innerPath := filepath.Join(t.TempDir(), "runtime.zip")
	writeZipEntries(t, innerPath, []zipTestEntry{
		{"bundle/libMaaCore.dylib", 0, []byte("alpha")},
		{"bundle/libopencv_world4.dylib", os.ModeSymlink, []byte("libopencv_world4.4.12.0.dylib")},
		{"bundle/libopencv_world4.4.12.0.dylib", 0, []byte("opencv")},
		{"bundle/libonnxruntime.1.29.0.dylib", 0, []byte("onnx")},
		{"bundle/libonnxruntime.dylib", os.ModeSymlink, []byte("libonnxruntime.1.29.0.dylib")},
		{"bundle/resource/version.json", 0, []byte(`{"last_updated":"2026-02-01 00:00:00.000"}`)},
	})
	inner, err := os.ReadFile(innerPath)
	if err != nil {
		t.Fatal(err)
	}
	outer := alphaOuter(t, "MAA-"+version+"-macos-runtime-universal.zip", inner)
	digest := sha256.Sum256(outer)
	var base string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		repository := map[string]any{"id": upstreamRepositoryID, "full_name": upstreamRepository}
		run := map[string]any{
			"id": 123, "event": "push", "head_branch": alphaBranch, "path": alphaWorkflow,
			"status": "completed", "conclusion": "success", "head_sha": commit, "run_number": 77,
			"repository": repository, "head_repository": repository,
		}
		switch r.URL.Path {
		case "/repos/" + upstreamRepository + "/commits/" + commit[:10]:
			writeJSON(w, map[string]string{"sha": commit})
		case "/repos/" + upstreamRepository + "/actions/workflows/ci.yml/runs":
			writeJSON(w, map[string]any{"workflow_runs": []any{run}})
		case "/repos/" + upstreamRepository + "/actions/runs/123/artifacts":
			writeJSON(w, map[string]any{"artifacts": []any{map[string]any{
				"id": 456, "name": alphaArtifact, "expired": false, "size_in_bytes": len(outer),
				"digest":               "sha256:" + hex.EncodeToString(digest[:]),
				"archive_download_url": base + "/repos/" + upstreamRepository + "/actions/artifacts/456/zip",
				"workflow_run": map[string]any{
					"id": 123, "repository_id": upstreamRepositoryID, "head_repository_id": upstreamRepositoryID,
					"head_branch": alphaBranch, "head_sha": commit,
				},
			}}})
		case "/" + upstreamRepository + "/actions/artifacts/456.zip":
			_, _ = w.Write(outer)
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	base = server.URL
	useFixtureConfig(t, server)
	configForRun.now = func() time.Time { return time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC) }
	u := updater{ctx: context.Background(), home: t.TempDir(), channel: "alpha", cfg: configForRun, log: func(string) {}}
	candidate, err := u.resolveCandidate(store.Runtime{})
	if err != nil {
		t.Fatal(err)
	}
	if candidate.build == nil || candidate.build.number != 77 || candidate.build.backup {
		t.Fatalf("unexpected alpha candidate: %#v", candidate)
	}
	folder := t.TempDir()
	actual, run, archivePath, err := u.fetchCandidate(candidate, store.Runtime{}, folder)
	if err != nil {
		t.Fatal(err)
	}
	if actual != version || run == nil || *run != 77 {
		t.Fatalf("wrong extracted alpha identity: %s %#v", actual, run)
	}
	got, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, inner) {
		t.Fatal("alpha outer archive did not yield the authenticated runtime ZIP")
	}

	oldRun := uint64(76)
	old := store.Runtime{Core: "v2.0.0-4-g1234567890", CIRun: &oldRun, Base: "2026-01-01 00:00:00"}
	seedRuntime(t, u.home, old, []byte("old"))
	writeInstallation(t, u.home, store.Installation{Active: old})
	if err := Run(u.ctx, u.home, actionAutoCore, "alpha", nil); err != nil {
		t.Fatal(err)
	}
	state, err := store.ReadInstallation(u.home)
	if err != nil {
		t.Fatal(err)
	}
	if state.Active.Core != version || state.Active.CICommit != commit || state.Active.CIArtifact != 456 || state.Active.Base != "2026-02-01 00:00:00" ||
		state.Active.CIRun == nil || *state.Active.CIRun != 77 || state.Previous == nil || state.Previous.Core != old.Core {
		t.Fatalf("unexpected activation: %#v", state)
	}
	legacy := state.Active
	legacy.CIArtifact = 0
	if id, err := u.installedArtifact(legacy, commit); err != nil || id != 456 {
		t.Fatal("legacy Alpha artifact lookup", id, err)
	}
	legacy.CICommit = ""
	if got, err := u.sourceCommit(legacy); err != nil || got != commit {
		t.Fatal("old manifest did not resolve its own run", got, err)
	}
	legacy.CIRun = &oldRun
	if _, err := u.sourceCommit(legacy); err == nil {
		t.Fatal("accepted a different Alpha run")
	}
	root := filepath.Join(u.home, "runtime", version)
	for _, name := range []string{"libopencv_world4.4.12.0.dylib", "libonnxruntime.1.29.0.dylib"} {
		if !regularFile(filepath.Join(root, name)) {
			t.Errorf("missing library %s", name)
		}
	}
	for _, name := range []string{"libopencv_world4.dylib", "libonnxruntime.dylib"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Errorf("alias %s should not be installed: %v", name, err)
		}
	}
}

func alphaOuter(t *testing.T, name string, inner []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(inner); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestTrustedAlphaMetadataRejectsForkAndMismatchedArtifact(t *testing.T) {
	repository := repositoryInfo{ID: upstreamRepositoryID, FullName: upstreamRepository}
	run := workflowRun{
		ID: 1, Event: "push", HeadBranch: alphaBranch, Path: alphaWorkflow, Status: "completed", Conclusion: "success",
		HeadSHA: strings.Repeat("a", 40), RunNumber: 2, Repository: repository, HeadRepository: repository,
	}
	if !trustedRun(run) {
		t.Fatal("valid upstream workflow was rejected")
	}
	run.HeadRepository.ID = 1
	if trustedRun(run) {
		t.Fatal("forked workflow was trusted")
	}
}
