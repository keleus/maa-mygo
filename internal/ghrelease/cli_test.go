package ghrelease

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCLIOnlyAllowsPublicGitHubMetadata(t *testing.T) {
	const target = "/repos/keleus/maa-mygo/releases/latest"
	if got := apiEndpoint("https://api.github.com" + target); got != target {
		t.Fatal(got)
	}
	for _, raw := range []string{
		"http://api.github.com" + target, "https://api.github.com.evil.invalid" + target,
		"https://gh-proxy.org/https://api.github.com" + target, "https://user@api.github.com" + target,
		"https://api.github.com/repos/other/repo/releases/latest",
		"https://api.github.com/repos/keleus/maa-mygo/releases/../issues",
		"https://api.github.com/repos/keleus/maa-mygo/releases/%2e%2e/issues",
		"https://api.github.com/repos/keleus/maa-mygo/releases/{owner}",
		"https://github.com" + target, "https://nightly.link" + target,
	} {
		if apiEndpoint(raw) != "" {
			t.Errorf("untrusted endpoint %q", raw)
		}
	}
}

func TestCLIReadOnlyAndNonInteractive(t *testing.T) {
	const endpoint = "/repos/MaaAssistantArknights/MaaAssistantArknights/actions/workflows/ci.yml/runs?branch=dev-v2&event=push"
	for _, mode := range []string{"ok", "signed-out", "denied", "overflow", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			exe := filepath.Join(t.TempDir(), "gh")
			script := `#!/bin/sh
set -eu
test "$GH_PROMPT_DISABLED" = 1
test "$GH_HOST" = github.com
test "$*" = 'api --hostname github.com --method GET --include --cache 2m ` + endpoint + `'
case "$FIXTURE" in
signed-out) echo "sensitive diagnostic" >&2; exit 4;;
denied) printf 'HTTP/2.0 403 Forbidden\nRetry-After: 120\n\n{}'; exit 1;;
overflow) printf 'HTTP/2.0 200 OK\n\n1234567890';;
*) printf 'HTTP/2.0 200 OK\nX-Ratelimit-Remaining: 49\r\n\r\n{"id":1}';;
esac
`
			if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("FIXTURE", mode)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "cancel" {
				cancel()
			}
			c := &cooldowns{until: map[string]LimitError{}}
			body, err := cliMetadata(ctx, exe, endpoint, 9, c)
			switch mode {
			case "ok":
				if string(body) != `{"id":1}` || err != nil {
					t.Fatal(string(body), err)
				}
			case "signed-out":
				if body != nil || err != nil {
					t.Fatal(body, err)
				}
			case "denied":
				var e *LimitError
				if !errors.As(err, &e) || time.Until(e.Until) < time.Minute || c.check("api.github.com") == nil || c.check("github.com") != nil {
					t.Fatal(err)
				}
			case "overflow":
				if err == nil || body != nil {
					t.Fatal("overlong metadata")
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
		})
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestSharedCooldownStopsRepeatedAPIRequests(t *testing.T) {
	c := &cooldowns{until: map[string]LimitError{}}
	reset := time.Now().Add(10 * time.Minute).Unix()
	calls := 0
	base := transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		h := make(http.Header)
		h.Set("X-RateLimit-Remaining", "0")
		h.Set("X-RateLimit-Reset", fmt.Sprint(reset))
		return &http.Response{StatusCode: 403, Header: h, Body: http.NoBody}, nil
	})
	for range 2 {
		h := &http.Client{Transport: limitedTransport{base, c}}
		_, err := h.Get("https://api.github.com/repos/keleus/maa-mygo/releases/latest")
		var e *LimitError
		if !errors.As(err, &e) || e.Until.Unix() != reset || !strings.Contains(err.Error(), "403") {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("retried during cooldown", calls)
	}
}
