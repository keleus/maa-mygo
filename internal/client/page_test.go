package client

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/ghrelease"
)

func TestReleasePagePinsTagDigestAndExactSize(t *testing.T) {
	const tag = "v999.0.0"
	const root = "/" + Repo + "/releases/"
	const name = AppName + "-" + tag + "-macos-aarch64.dmg"
	const path = root + "download/" + tag + "/" + name
	digest := strings.Repeat("b", 64)
	row := `<li><a href="` + path + `">x</a><clipboard-copy value="sha256:` + digest + `"></clipboard-copy></li>`
	for _, mode := range []string{"ok", "current", "foreign", "beta", "bad-path", "wrong-row", "duplicate", "bad-size", "bad-digest", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case root + "latest":
					dest := root + "tag/" + tag
					switch mode {
					case "foreign":
						dest = "/someone/else/releases/tag/" + tag
					case "beta":
						dest += "-beta.1"
					case "current":
						dest = root + "tag/v" + Version
					}
					http.Redirect(w, r, dest, http.StatusFound)
				case root + "expanded_assets/" + tag:
					body := row
					switch mode {
					case "bad-path":
						body = strings.Replace(row, Repo, "other/project", 1)
					case "wrong-row":
						body = strings.Replace(row, "</a>", "</a></li><li>", 1)
					case "duplicate":
						body += row
					case "bad-digest":
						body = strings.Replace(row, digest, "abc", 1)
					case "redirect":
						http.Redirect(w, r, "/fake", http.StatusFound)
						return
					}
					fmt.Fprint(w, body)
				case "/fake":
					fmt.Fprint(w, row)
				case path:
					if r.Method != http.MethodHead {
						t.Error("downloaded image to check version")
					}
					if mode != "bad-size" {
						w.Header().Set("Content-Length", "8520479")
					}
				default:
					fmt.Fprint(w, `<div data-test-selector="body-content"><p>更新</p>  说明</div>`)
				}
			}))
			defer server.Close()
			got, err := checkPage(t.Context(), ghrelease.Source{Client: server.Client(), Base: server.URL, Repo: Repo})
			switch mode {
			case "ok":
				if err != nil || !got.Downloadable() || got.Digest != digest || got.Size != 8520479 || got.URL != "https://github.com"+path || got.Notes != "更新 说明" {
					t.Fatal(got, err)
				}
			case "current":
				if err != nil || got.Tag != "v"+Version || got.Downloadable() {
					t.Fatal(got, err)
				}
			default:
				if err == nil || got.Downloadable() {
					t.Fatal("accepted invalid page", got)
				}
			}
		})
	}
}
