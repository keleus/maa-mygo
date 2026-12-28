package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(req *http.Request, status int, payload any) *http.Response {
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return rawResponse(req, status, b, int64(len(b)), nil)
}

func rawResponse(req *http.Request, status int, body []byte, contentLength int64, headers map[string]string) *http.Response {
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode:    status,
		Status:        fmt.Sprintf("%d Test", status),
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: contentLength,
		Request:       req,
	}
}

func mustMarshalString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// withOnlineEnv clears MAA_MAC_TEST and MAA_MAC_SMOKE for the duration of a
// test that uses an injected in-memory RoundTripper, restoring the original
// environment on cleanup.
func withOnlineEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"MAA_MAC_TEST", "MAA_MAC_SMOKE"} {
		prev, existed := os.LookupEnv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if existed {
				_ = os.Setenv(key, prev)
			} else {
				_ = os.Unsetenv(key)
			}
		})
	}
}

func withDefaultTransport(t *testing.T, tr http.RoundTripper) {
	t.Helper()
	prev := defaultTransport
	defaultTransport = tr
	t.Cleanup(func() {
		defaultTransport = prev
	})
}

func TestValidateAPIURLAndNoRedirects(t *testing.T) {
	for _, good := range []string{
		"https://prts.maa.plus/copilot/get/42",
		"https://prts.maa.plus:443/set/get?id=14",
		"https://PRTS.MAA.PLUS/copilot/get/1",
	} {
		if err := validateAPIURL(good); err != nil {
			t.Fatalf("expected %q valid, got %v", good, err)
		}
	}
	for _, bad := range []string{
		"http://prts.maa.plus/copilot/get/42",
		"https://evil.example/copilot/get/42",
		"https://prts.maa.plus.evil.example/copilot/get/42",
		"https://zoot.plus/copilot/get/42",
		"https://user:pass@prts.maa.plus/copilot/get/42",
		"https://prts.maa.plus:8443/copilot/get/42",
		"file:///etc/passwd",
		"",
	} {
		if err := validateAPIURL(bad); err == nil {
			t.Fatalf("expected %q rejected", bad)
		}
	}

	withOnlineEnv(t)
	home := t.TempDir()
	var calls atomic.Int32
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return rawResponse(r, http.StatusFound, nil, 0, map[string]string{
				"Location": "https://evil.example/hijack",
			}), nil
		}),
	}
	_, err := client.FetchCopilot(context.Background(), home, 42, nil)
	if err == nil || !strings.Contains(err.Error(), "重定向") {
		t.Fatalf("expected redirect error, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected exactly 1 call before redirect block, got %d", calls.Load())
	}
	if _, statErr := os.Stat(filepath.Join(home, "copilot", "42.json")); !os.IsNotExist(statErr) {
		t.Fatalf("redirect failure must not write cache, statErr=%v", statErr)
	}
}

func TestOnlineFetchValidationSizeLimitBudgetAndCancellation(t *testing.T) {
	withOnlineEnv(t)
	home := t.TempDir()
	docStr := mustMarshalString(t, ordinaryDoc(3))

	// 1. Envelope / payload rejections never write cache.
	badCases := []struct {
		name string
		resp func(*http.Request) *http.Response
		want string
	}{
		{
			name: "http 502",
			resp: func(r *http.Request) *http.Response { return rawResponse(r, 502, []byte("bad"), 3, nil) },
			want: "HTTP 502",
		},
		{
			name: "status_code 404",
			resp: func(r *http.Request) *http.Response {
				return jsonResponse(r, 200, map[string]any{"status_code": 404, "message": "not found"})
			},
			want: "not found",
		},
		{
			name: "mismatched id",
			resp: func(r *http.Request) *http.Response {
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data":        map[string]any{"id": 999, "content": docStr},
				})
			},
			want: "其他编号",
		},
		{
			name: "video submission",
			resp: func(r *http.Request) *http.Response {
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data":        map[string]any{"id": 7, "type": "VIDEO", "content": docStr},
				})
			},
			want: "视频投稿",
		},
		{
			name: "unavailable",
			resp: func(r *http.Request) *http.Response {
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data":        map[string]any{"id": 7, "available": false, "content": docStr},
				})
			},
			want: "不可用",
		},
		{
			name: "invalid copilot schema",
			resp: func(r *http.Request) *http.Response {
				return jsonResponse(r, 200, map[string]any{
					"status_code": 200,
					"data":        map[string]any{"id": 7, "content": `{"stage_name":"1-7"}`},
				})
			},
			want: "actions",
		},
		{
			name: "declared content-length over limit",
			resp: func(r *http.Request) *http.Response {
				return rawResponse(r, 200, []byte("{}"), 2048, nil)
			},
			want: "大小限制",
		},
		{
			name: "streaming body over limit",
			resp: func(r *http.Request) *http.Response {
				return rawResponse(r, 200, bytes.Repeat([]byte("a"), 1025), -1, nil)
			},
			want: "大小限制",
		},
	}

	for _, tc := range badCases {
		client := &Client{
			MaxBytes: 1024,
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.String() != "https://prts.maa.plus/copilot/get/7" {
					t.Fatalf("%s: unexpected request %s %s", tc.name, r.Method, r.URL.String())
				}
				return tc.resp(r), nil
			}),
		}
		_, err := client.FetchCopilot(context.Background(), home, 7, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
		if _, statErr := os.Stat(filepath.Join(home, "copilot", "7.json")); !os.IsNotExist(statErr) {
			t.Fatalf("%s: failed validation must not create cache", tc.name)
		}
	}

	// 2. Request budget limit enforced across Prepare.
	var budgetCalls atomic.Int32
	budgetClient := &Client{
		MaxRequests: 2,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			budgetCalls.Add(1)
			return jsonResponse(r, 200, map[string]any{
				"status_code": 200,
				"data":        map[string]any{"content": docStr},
			}), nil
		}),
	}
	p := model.BlankProfile("预算")
	task := model.NewTask("Copilot")
	task.Params = map[string]any{"copilot_list": []any{"maa://101", "maa://102", "maa://103"}}
	p.Tasks = []model.Task{task}
	err := budgetClient.Prepare(context.Background(), home, p, nil)
	if err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("expected request budget error, got %v", err)
	}
	if budgetCalls.Load() != 2 {
		t.Fatalf("expected 2 requests before budget stop, got %d", budgetCalls.Load())
	}

	// 3. Pre-cancelled context makes 0 requests.
	var cancelCalls atomic.Int32
	cancelClient := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			cancelCalls.Add(1)
			return nil, errors.New("should not run")
		}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cancelClient.FetchCopilot(ctx, home, 200, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if cancelCalls.Load() != 0 {
		t.Fatalf("expected 0 requests on canceled ctx, got %d", cancelCalls.Load())
	}

	// 4. Timeout honored on slow transport.
	timeoutClient := &Client{
		Timeout: 25 * time.Millisecond,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}),
	}
	if _, err := timeoutClient.FetchCopilot(context.Background(), home, 201, nil); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestPrepareSkipsDisabledUncheckedLocalAndResolvesOnlineSet(t *testing.T) {
	withOnlineEnv(t)
	home := t.TempDir()
	coreLayer := filepath.Join(home, "runtime", "v6.23.5")
	setupOverview(t, coreLayer)
	localFile := filepath.Join(home, "local_op.json")
	writeJSON(t, localFile, ordinaryDoc(1))
	writeJSON(t, filepath.Join(coreLayer, "resource", "copilot", "builtin_op.json"), ordinaryDoc(1))

	// Pre-populate corrupt cache for op 51 so Prepare repairs it.
	writeJSON(t, filepath.Join(home, "copilot", "51.json"), map[string]any{"broken": true})
	// Pre-populate valid cache for op 52 so Prepare reuses it without hitting network.
	writeJSON(t, filepath.Join(home, "copilot", "52.json"), ordinaryDoc(1))

	var requested []string
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet {
			t.Fatalf("only GET allowed, got %s", r.Method)
		}
		requested = append(requested, r.URL.RequestURI())
		switch r.URL.RequestURI() {
		case "/set/get?id=14":
			return jsonResponse(r, 200, map[string]any{
				"status_code": 200,
				"data": map[string]any{
					"id":          14,
					"name":        "活动集合",
					"description": "按序执行",
					"copilot_ids": []any{51, 52, 51},
				},
			}), nil
		case "/copilot/get/51":
			return jsonResponse(r, 200, map[string]any{
				"status_code": 200,
				"data": map[string]any{
					"id":        51,
					"type":      "PRTS",
					"available": true,
					"content":   mustMarshalString(t, ordinaryDoc(3)),
				},
			}), nil
		case "/copilot/get/53":
			return jsonResponse(r, 200, map[string]any{
				"status_code": 200,
				"data": map[string]any{
					"id":        53,
					"available": true,
					"content":   mustMarshalString(t, paradoxDoc("mem_12fce_1")),
				},
			}), nil
		default:
			t.Fatalf("unexpected remote fetch: %s", r.URL.String())
			return nil, nil
		}
	})
	withDefaultTransport(t, tr)

	p := model.BlankProfile("线上同步")

	// Disabled task with uncached code 999 must NEVER be fetched.
	disabledTask := model.NewTask("Copilot")
	disabledTask.Enabled = false
	disabledTask.Params = map[string]any{"filename": "maa://999"}

	// Non-copilot task must be ignored.
	fightTask := model.NewTask("Fight")

	// Enabled Copilot task with set, local file, builtin, and unchecked 888.
	copilotTask := model.NewTask("Copilot")
	copilotTask.Params = map[string]any{
		"copilot_list": []any{
			map[string]any{"filename": "maa://888", "checked": false},
			map[string]any{"filename": localFile, "checked": true},
			map[string]any{"filename": "builtin://builtin_op.json", "checked": true},
			map[string]any{"filename": "prts://s14", "checked": true},
			map[string]any{"filename": "https://zoot.plus/operation/51", "checked": true},
		},
		"formation": true,
	}

	// Enabled Paradox task with online share URL.
	paradoxTask := model.NewTask("ParadoxCopilot")
	paradoxTask.Params = map[string]any{"filename": "https://prts.plus/operation/53"}

	p.Tasks = []model.Task{disabledTask, fightTask, copilotTask, paradoxTask}

	var logs []string
	if err := Prepare(context.Background(), home, p, func(line string) { logs = append(logs, line) }); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}

	// Verify deduplication: s14 fetched once, 51 fetched once (repaired), 52 skipped (cached), 53 fetched once.
	wantReq := []string{"/set/get?id=14", "/copilot/get/51", "/copilot/get/53"}
	if !reflect.DeepEqual(requested, wantReq) {
		t.Fatalf("requests = %v, want %v", requested, wantReq)
	}
	if len(logs) == 0 {
		t.Fatal("expected progress log lines from Prepare")
	}

	// Verify no leftover temp files in home/copilot.
	entries, err := os.ReadDir(filepath.Join(home, "copilot"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".copilot-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}

	// Verify Resolve works offline immediately after Prepare!
	resolved, err := Resolve(home, []string{coreLayer}, p.ID, "Copilot", copilotTask.Params)
	if err != nil {
		t.Fatalf("Resolve after Prepare failed: %v", err)
	}
	items := resolved["copilot_list"].([]any)
	// local(1) + builtin(1) + s14(51x2 + 52x1 + 51x2 = 5) + 51(x2) = 9 items
	if len(items) != 9 {
		t.Fatalf("expected 9 resolved entries, got %d: %#v", len(items), items)
	}
	resolvedParadox, err := Resolve(home, []string{coreLayer}, p.ID, "ParadoxCopilot", paradoxTask.Params)
	if err != nil {
		t.Fatalf("Paradox Resolve after Prepare failed: %v", err)
	}
	if resolvedParadox["filename"] != filepath.Join(home, "copilot", "53.json") {
		t.Fatalf("unexpected Paradox resolved path: %#v", resolvedParadox)
	}
}

func TestRefreshAndOfflineFallback(t *testing.T) {
	withOnlineEnv(t)
	home := t.TempDir()
	oldDoc := ordinaryDoc(1)
	oldDoc["doc"] = map[string]any{"title": "旧缓存"}
	newDoc := ordinaryDoc(1)
	newDoc["doc"] = map[string]any{"title": "新版本"}
	writeJSON(t, filepath.Join(home, "copilot", "42.json"), oldDoc)
	writeJSON(t, filepath.Join(home, "copilot", "s14.json"), map[string]any{
		"name": "旧集合", "copilot_ids": []any{42},
	})

	// 1. Offline / upstream failure falls back to existing valid cache.
	var logs []string
	offlineClient := &Client{
		Refresh: true,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("network unreachable")
		}),
	}
	raw, err := offlineClient.FetchCopilot(context.Background(), home, 42, func(s string) { logs = append(logs, s) })
	if err != nil {
		t.Fatalf("expected offline fallback for op 42, got %v", err)
	}
	if !strings.Contains(string(raw), "旧缓存") {
		t.Fatalf("expected cached content, got %s", string(raw))
	}
	ids, note, err := offlineClient.FetchSet(context.Background(), home, 14, func(s string) { logs = append(logs, s) })
	if err != nil || !reflect.DeepEqual(ids, []uint32{42}) || note != "旧集合" {
		t.Fatalf("expected offline fallback for set 14, got ids=%v note=%q err=%v", ids, note, err)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "回退本地缓存") {
		t.Fatalf("expected fallback log, got %v", logs)
	}

	// 2. Context cancellation during refresh does NOT silently fall back.
	cancelClient := &Client{
		Refresh: true,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, context.Canceled
		}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cancelClient.FetchCopilot(ctx, home, 42, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled refresh must return context.Canceled, got %v", err)
	}

	// 3. Successful refresh atomically replaces cache with validated new content.
	refreshClient := &Client{
		Refresh: true,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return jsonResponse(r, 200, map[string]any{
				"status_code": 200,
				"data": map[string]any{
					"id":      42,
					"content": mustMarshalString(t, newDoc),
				},
			}), nil
		}),
	}
	raw, err = refreshClient.FetchCopilot(context.Background(), home, 42, nil)
	if err != nil || !strings.Contains(string(raw), "新版本") {
		t.Fatalf("expected refreshed content, got raw=%s err=%v", string(raw), err)
	}
	onDisk, err := os.ReadFile(filepath.Join(home, "copilot", "42.json"))
	if err != nil || !strings.Contains(string(onDisk), "新版本") {
		t.Fatalf("expected updated cache on disk, got %s err=%v", string(onDisk), err)
	}
}

func TestTestModeForbidsAllNetworking(t *testing.T) {
	home := t.TempDir()
	writeJSON(t, filepath.Join(home, "copilot", "42.json"), ordinaryDoc(1))
	writeJSON(t, filepath.Join(home, "copilot", "s14.json"), []any{42})

	for _, envVar := range []string{"MAA_MAC_TEST", "MAA_MAC_SMOKE"} {
		t.Run(envVar, func(t *testing.T) {
			withOnlineEnv(t)
			t.Setenv(envVar, "1")

			var calls atomic.Int32
			client := &Client{
				Refresh: true, // Even with Refresh=true, TestMode must never hit transport.
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					return nil, errors.New("network forbidden in test mode")
				}),
			}

			// Existing cache succeeds with 0 network calls.
			p := model.BlankProfile("测试隔离")
			okTask := model.NewTask("Copilot")
			okTask.Params = map[string]any{"filename": "maa://s14"}
			p.Tasks = []model.Task{okTask}
			if err := client.Prepare(context.Background(), home, p, nil); err != nil {
				t.Fatalf("cached Prepare in %s failed: %v", envVar, err)
			}

			// Missing cache fails offline with 0 network calls.
			missTask := model.NewTask("Copilot")
			missTask.Params = map[string]any{"filename": "maa://999"}
			p.Tasks = []model.Task{missTask}
			err := client.Prepare(context.Background(), home, p, nil)
			if err == nil || !strings.Contains(err.Error(), "测试模式") {
				t.Fatalf("expected test-mode error, got %v", err)
			}
			if calls.Load() != 0 {
				t.Fatalf("expected 0 network calls in %s, got %d", envVar, calls.Load())
			}
		})
	}
}

func TestAntiSymlinkCacheProtection(t *testing.T) {
	withOnlineEnv(t)

	var calls atomic.Int32
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return jsonResponse(r, 200, map[string]any{
				"status_code": 200,
				"data": map[string]any{
					"id":      42,
					"content": mustMarshalString(t, ordinaryDoc(1)),
				},
			}), nil
		}),
	}

	// 1. Symlinked copilot directory rejected before any network call or write.
	home1 := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home1, "copilot")); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FetchCopilot(context.Background(), home1, 42, nil); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("expected symlink dir error, got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("symlinked dir should fail before network call, got %d calls", calls.Load())
	}
	if _, err := os.Stat(filepath.Join(outside, "42.json")); !os.IsNotExist(err) {
		t.Fatal("must never write through symlinked cache dir")
	}

	// 2. Symlinked target file inside real copilot dir rejected without modifying target.
	home2 := t.TempDir()
	victim := filepath.Join(outside, "victim.json")
	if err := os.WriteFile(victim, []byte(`{"sentinel":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home2, "copilot"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(home2, "copilot", "42.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FetchCopilot(context.Background(), home2, 42, nil); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("expected symlink target error, got %v", err)
	}
	gotVictim, _ := os.ReadFile(victim)
	if string(gotVictim) != `{"sentinel":true}` {
		t.Fatalf("victim file modified through symlink: %s", string(gotVictim))
	}

	// 3. Symlinked home/copilot/local rejected during Inspect local copy.
	home3 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home3, "copilot"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home3, "copilot", "local")); err != nil {
		t.Fatal(err)
	}
	localSrc := filepath.Join(home3, "src.json")
	writeJSON(t, localSrc, ordinaryDoc(1))
	if _, err := client.Inspect(context.Background(), home3, nil, localSrc); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("expected symlink local dir error, got %v", err)
	}
}

func TestSetValidationErrorsAndSSSSetRejectionInPrepare(t *testing.T) {
	withOnlineEnv(t)
	home := t.TempDir()

	// Bad set payloads never create s19.json.
	badSets := []struct {
		name string
		body any
		want string
	}{
		{
			name: "empty set",
			body: map[string]any{"status_code": 200, "data": map[string]any{"id": 19, "copilot_ids": []any{}}},
			want: "为空或超过",
		},
		{
			name: "zero id in set",
			body: map[string]any{"status_code": 200, "data": map[string]any{"id": 19, "copilot_ids": []any{0}}},
			want: "正整数",
		},
		{
			name: "mismatched set id",
			body: map[string]any{"status_code": 200, "data": map[string]any{"id": 99, "copilot_ids": []any{1}}},
			want: "其他编号",
		},
	}
	for _, tc := range badSets {
		client := &Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return jsonResponse(r, 200, tc.body), nil
			}),
		}
		if _, _, err := client.FetchSet(context.Background(), home, 19, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
		if _, err := os.Stat(filepath.Join(home, "copilot", "s19.json")); !os.IsNotExist(err) {
			t.Fatalf("%s: invalid set must not write cache", tc.name)
		}
	}

	// SSSCopilot set in Prepare fails before hitting network.
	var calls atomic.Int32
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, errors.New("should not fetch")
		}),
	}
	p := model.BlankProfile("保全集合拒绝")
	sssTask := model.NewTask("SSSCopilot")
	sssTask.Params = map[string]any{"filename": "maa://s19"}
	p.Tasks = []model.Task{sssTask}
	if err := client.Prepare(context.Background(), home, p, nil); err == nil || !strings.Contains(err.Error(), "保全派驻仅支持单个作业") {
		t.Fatalf("expected SSS set error, got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 requests for rejected SSS set, got %d", calls.Load())
	}
}
