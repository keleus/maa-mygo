package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/keleus/maa-mygo/internal/store"
)

func TestAlphaDeltaAuthenticatesOuterArtifactAndFallsBack(t *testing.T) {
	if _, err := os.Stat("/usr/bin/zip"); err != nil {
		t.Skip("system zip is required by the v1 delta format")
	}
	const tag = "alpha-77-456"
	const old = "v2.0.0-4-g1234567890"
	const version = "v2.0.0-5-gabcdef0123"
	const mirror = "/" + deltaRepository + "/releases/download/" + tag
	const upstream = "/" + upstreamRepository + "/actions/artifacts/456.zip"
	const patchName = "MaaCore-" + old + "-to-" + tag + "-macos-universal.delta.zip"
	hash := func(data []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }
	// A stored member with an unchanged local payload plus compressible ZIP
	// literals keeps the patch smaller than the complete Actions archive.
	archive := filepath.Join(t.TempDir(), "core.zip")
	writeZipEntries(t, archive, []zipTestEntry{
		{"bundle/libMaaCore.dylib", 0, []byte("XYZ")},
		{"bundle/resource/padding", 0, make([]byte, 4096)},
	})
	inner, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	outer := alphaOuter(t, "MAA-"+version+"-macos-runtime-universal.zip", inner)
	offset := bytes.Index(outer, []byte("XYZ"))
	if offset < 0 {
		t.Fatal("missing reusable payload")
	}
	meta, err := json.Marshal(map[string]any{
		"format": 1, "from": old, "to": tag, "size": len(outer), "digest": hash(outer),
		"files": []any{[]any{"libMaaCore.dylib", offset, 3, 3, []int{}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	patch := zipFixture(t, map[string][]byte{
		"manifest.json": meta, "blocks": {},
		"literals": append(bytes.Clone(outer[:offset]), outer[offset+3:]...),
	})
	for _, tc := range []struct {
		name               string
		index, patch, full int32
	}{
		{"success", 1, 1, 0},
		{"local-coreml", 1, 1, 0},
		{"prebuilt-coreml", 1, 1, 0},
		{"wrong-digest", 1, 0, 1},
		{"no-base", 1, 0, 1},
		{"corrupt-patch", 1, 1, 1},
		{"changed-local-library", 1, 1, 1},
		{"first-install", 0, 0, 1},
		{"from-stable", 0, 0, 1},
		{"cancel", 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			prev := uint64(76)
			rt := store.Runtime{Core: old, CIRun: &prev}
			if tc.name == "from-stable" {
				rt = store.Runtime{Core: "v1.0.0"}
			}
			if tc.name == "first-install" {
				rt = store.Runtime{}
			} else if tc.name == "changed-local-library" {
				seedRuntime(t, home, rt, []byte("BAD"))
			} else {
				seedRuntime(t, home, rt, []byte("XYZ"))
				if tc.name == "prebuilt-coreml" {
					rt.Core += store.PrebuiltCoreMLSuffix
					seedRuntime(t, home, rt, []byte("prebuilt arm64"))
				}
				if tc.name == "local-coreml" {
					rt.Core += store.LocalCoreMLSuffix + "abc"
					seedRuntime(t, home, rt, []byte("local arm64"))
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var indexes, patches, full atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case mirror + "/manifest.json":
					indexes.Add(1)
					if tc.name == "cancel" {
						cancel()
						return
					}
					index := deltaIndex{Format: 1, Tag: tag, Upstream: "http://" + r.Host + upstream,
						Full:    deltaFull{Name: tag + ".zip", Size: int64(len(outer)), Digest: hash(outer)},
						Patches: []deltaPatch{{From: old, Name: patchName, Size: int64(len(patch)), Digest: hash(patch)}},
					}
					if tc.name == "wrong-digest" {
						index.Full.Digest = hash(inner)
					}
					if tc.name == "no-base" {
						index.Patches = nil
					}
					writeJSON(w, index)
				case mirror + "/" + patchName:
					patches.Add(1)
					if tc.name == "corrupt-patch" {
						_, _ = w.Write(make([]byte, len(patch)))
					} else {
						_, _ = w.Write(patch)
					}
				case upstream:
					full.Add(1)
					_, _ = w.Write(outer)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			useFixtureConfig(t, server)
			u := updater{ctx: ctx, home: home, cfg: configForRun, log: func(s string) { t.Log(s) }}
			c := candidate{build: &build{number: 77, id: 456, commit: "abcdef0123" + strings.Repeat("a", 30), size: int64(len(outer)), digest: hash(outer)}}
			got, run, path, err := u.fetchCandidate(c, rt, t.TempDir())
			if tc.name == "cancel" {
				if err == nil || !strings.Contains(err.Error(), "取消") {
					t.Fatalf("expected cancellation, got %v", err)
				}
			} else {
				if err != nil || got != version || run == nil || *run != 77 {
					t.Fatalf("%s %v %v", got, run, err)
				}
				if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, inner) {
					t.Fatal("incorrect runtime", err)
				}
			}
			if indexes.Load() != tc.index || patches.Load() != tc.patch || full.Load() != tc.full {
				t.Fatalf("unexpected downloads: index %d patch %d full %d", indexes.Load(), patches.Load(), full.Load())
			}
		})
	}
}
