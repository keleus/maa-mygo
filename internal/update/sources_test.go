package update

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCurrentAlphaChecksOnlyWorkflow(t *testing.T) {
	home, rt := localSeed(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/repos/"+upstreamRepository+"/actions/workflows/ci.yml/runs" {
			t.Errorf("unexpected query %s", r.URL.Path)
		}
		repo := repositoryInfo{ID: upstreamRepositoryID, FullName: upstreamRepository}
		writeJSON(w, workflowRuns{Runs: []workflowRun{{ID: 23, RunNumber: *rt.CIRun, HeadBranch: alphaBranch, HeadSHA: rt.CICommit,
			Repository: repo, HeadRepository: repo, Path: alphaWorkflow, Event: "push", Status: "completed", Conclusion: "success"}}})
	}))
	defer server.Close()
	useFixtureConfig(t, server)
	if err := Run(t.Context(), home, actionAutoCore, "alpha", nil); err != nil || requests.Load() != 1 {
		t.Fatal(requests.Load(), err)
	}
}

func TestResourceCDNVersionFallbackAndOfficialArchiveFirst(t *testing.T) {
	fixture, server := newUpdateFixture(t)
	useFixtureConfig(t, server)
	cfg := configForRun
	cfg.resourceVersionCDN = cfg.resourceVersionURL
	cfg.resourceVersionURL = server.URL + "/unavailable"
	cfg.proxyPrefix = server.URL + "/cdn/"
	u := updater{home: t.TempDir(), cfg: cfg, ctx: t.Context(), log: func(string) {}}
	version, err := u.latestResourceVersion()
	if err != nil || version != fixture.resourceVersion {
		t.Fatal(version, err)
	}
	tx := transaction{}
	defer tx.finish()
	_, got, err := u.fetchResource(version, &tx)
	if err != nil || got != version {
		t.Fatal(got, err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if calls := strings.Join(fixture.requests, ","); calls != "/unavailable,/resource-version,/resource.zip" {
		t.Fatal(calls)
	}
}

func TestPreferDirectMirrorAndAvoidRelayOnDenial(t *testing.T) {
	for _, status := range []int{200, 403, 404, 429, 502} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var direct, relay atomic.Int32
			const data = "verified"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/cdn/") {
					if direct.Load() != 1 {
						t.Error("proxy before repository")
					}
					relay.Add(1)
				} else {
					direct.Add(1)
					if status != 200 {
						w.WriteHeader(status)
						return
					}
				}
				fmt.Fprint(w, data)
			}))
			defer server.Close()
			useFixtureConfig(t, server)
			cfg := configForRun
			cfg.proxyPrefix = server.URL + "/cdn/"
			u := updater{cfg: cfg, ctx: t.Context(), log: func(string) {}}
			err := u.fetchVerified(releaseAsset{url: server.URL + "/" + deltaRepository + "/releases/download/tag/file", size: int64(len(data)), digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(data)))}, filepath.Join(t.TempDir(), "file"))
			if (err == nil) != (status == 200 || status == 502) || direct.Load() != 1 || (relay.Load() == 1) != (status == 502) {
				t.Fatal(err, direct.Load(), relay.Load())
			}
		})
	}
}
