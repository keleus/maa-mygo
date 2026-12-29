package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type recordedRequest struct {
	Method      string
	URL         string
	RequestURI  string
	ContentType string
	RawBody     string
	Payload     map[string]any
}

func makeResponse(req *http.Request, status int, body string, headers map[string]string) *http.Response {
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d Test", status),
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func decodeRecorded(t *testing.T, r *http.Request) recordedRequest {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal request payload %q: %v", string(raw), err)
	}
	return recordedRequest{
		Method:      r.Method,
		URL:         r.URL.String(),
		RequestURI:  r.URL.RequestURI(),
		ContentType: r.Header.Get("Content-Type"),
		RawBody:     string(raw),
		Payload:     payload,
	}
}

func setPushEnabled(t *testing.T, p *model.Profile, ch Channel, enabled bool) {
	t.Helper()
	entry, ok := p.Push[string(ch)].(map[string]any)
	if !ok {
		t.Fatalf("missing push entry for %s", ch)
	}
	entry["enabled"] = enabled
}

func TestBarkAcceptsKeysAndExampleLinksWithoutForwardingSampleData(t *testing.T) {
	got, err := Bark.Normalize(" dev_ICE-123 ")
	if err != nil || got != "https://api.day.app/dev_ICE-123" {
		t.Fatalf("Normalize bare key = (%q, %v)", got, err)
	}

	link := "https://bark.example.org:8443/dev_ICE-123/标题/测试?device_key=other&url=https://example.org#demo"
	got, err = Bark.Normalize(link)
	if err != nil || got != "https://bark.example.org:8443/dev_ICE-123" {
		t.Fatalf("Normalize link = (%q, %v)", got, err)
	}

	req, err := Bark.Prepare(link, "配置 / A", EventSuccess)
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	if req.url.String() != "https://bark.example.org:8443/push" {
		t.Fatalf("unexpected Bark URL: %s", req.url.String())
	}
	wantPayload := map[string]any{
		"device_key": "dev_ICE-123",
		"title":      "MaaMyGO",
		"group":      "MaaMyGO",
		"body":       "配置 / A · 任务完成",
	}
	if !reflect.DeepEqual(req.payload, wantPayload) {
		t.Fatalf("payload = %#v, want %#v", req.payload, wantPayload)
	}

	t.Setenv("MAA_MAC_TEST", "1")
	t.Setenv("MAA_MAC_SMOKE", "")
	var calls atomic.Int32
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, errors.New("should not be called")
		}),
	}
	err = client.Send(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "测试环境") {
		t.Fatalf("expected test environment block, got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("transport called %d times when blocked", calls.Load())
	}
}

func TestRejectsInvalidAndInsecureDestinationsWithoutEchoingSecrets(t *testing.T) {
	invalids := []string{
		"",
		"   ",
		"http://bark.example.org/privateKey",
		"file:///privateKey",
		"ftp://host/privateKey",
		"https://name:privateKey@host/abc",
		"https://privateKey@host/abc",
		"https://host/\nprivateKey",
		"https://host\rprivateKey",
		"https://host\tprivateKey",
		"https://host\\privateKey",
		"https://[::not-an-ip]/privateKey",
		"https://host:99999/privateKey",
		"https://host:/privateKey",
		"https://a b/privateKey",
		"http://127.0.0.2/privateKey",
		"http://localhost.evil/privateKey",
		"https://example.org/" + strings.Repeat("a", maxTargetLength) + "privateKey",
	}
	for _, invalid := range invalids {
		for _, ch := range allChannels {
			_, err := ch.Normalize(invalid)
			if err == nil {
				t.Fatalf("%s unexpectedly accepted %q", ch, invalid)
			}
			if strings.Contains(err.Error(), "privateKey") {
				t.Fatalf("%s error leaked secret for %q: %s", ch, invalid, err)
			}
		}
	}

	for _, invalid := range []string{
		"https://api.day.app/",
		"https://host/push",
		"bad key",
		"key?url=evil",
		"https://host/dev%2Fkey",
	} {
		if _, err := Bark.Normalize(invalid); err == nil {
			t.Fatalf("Bark unexpectedly accepted %q", invalid)
		}
	}

	for _, invalid := range []string{
		"https://example.org/a#secret",
		"https://example.org/a#",
		"bareWebhookKey",
	} {
		_, err := Webhook.Normalize(invalid)
		if err == nil {
			t.Fatalf("Webhook unexpectedly accepted %q", invalid)
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "bareWebhookKey") {
			t.Fatalf("Webhook error leaked input: %s", err)
		}
	}

	for _, valid := range []string{
		"http://[::1]:8888/receive",
		"http://127.0.0.1:8080/events?token=local",
		"http://localhost:8080/hook",
		"https://example.org/webhook?token=hookSecret",
	} {
		if _, err := Webhook.Normalize(valid); err != nil {
			t.Fatalf("Webhook rejected valid %q: %v", valid, err)
		}
	}

	if _, err := Channel("unknown").Normalize("https://example.org/a"); err == nil {
		t.Fatal("unknown channel should fail")
	}
	if _, err := Webhook.Prepare("https://example.org/a", "配置", "invalid"); err == nil {
		t.Fatal("unknown event should fail")
	}
}

func TestSavedTargetsAreOptInPrivateAndClearedWithInput(t *testing.T) {
	s := model.Default()
	s.Profiles[0].Notify = true

	encoded, err := model.Encode(s)
	if err != nil {
		t.Fatalf("encode default: %v", err)
	}
	if bytes.Contains(encoded, []byte(`"push"`)) {
		t.Fatalf("empty push should be omitted: %s", encoded)
	}

	restored, err := model.Decode(encoded)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	p := &restored.Profiles[0]
	if !p.Notify || len(p.Push) != 0 {
		t.Fatalf("unexpected initial state: notify=%v push=%v", p.Notify, p.Push)
	}

	if err := SetTarget(p, Bark, "deviceSecret"); err != nil {
		t.Fatalf("SetTarget bark: %v", err)
	}
	if err := SetTarget(p, Webhook, "https://example.org/webhook?token=hookSecret"); err != nil {
		t.Fatalf("SetTarget webhook: %v", err)
	}
	for _, ch := range allChannels {
		d, ok := parseDestination(p.Push, ch)
		if !ok || d.Enabled {
			t.Fatalf("channel %s should start disabled, got (%v, %v)", ch, d, ok)
		}
		for _, formatted := range []string{fmt.Sprint(d), fmt.Sprintf("%+v", d), fmt.Sprintf("%#v", d)} {
			if strings.Contains(formatted, "Secret") {
				t.Fatalf("Destination formatting leaked secret: %s", formatted)
			}
		}
	}

	delivery, err := Bark.Prepare("deviceSecret", "测试", EventTest)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	for _, formatted := range []string{fmt.Sprint(delivery), fmt.Sprintf("%+v", delivery), fmt.Sprintf("%#v", delivery)} {
		if strings.Contains(formatted, "deviceSecret") {
			t.Fatalf("Delivery formatting leaked secret: %s", formatted)
		}
	}

	setPushEnabled(t, p, Bark, true)
	if err := SetTarget(p, Bark, "bad key"); err == nil {
		t.Fatal("expected bad key error")
	}
	if d, ok := parseDestination(p.Push, Bark); !ok || !d.Enabled || !strings.HasSuffix(d.Target, "/deviceSecret") {
		t.Fatalf("failed SetTarget mutated existing entry: (%v, %v)", d, ok)
	}

	if len(p.Duplicate("副本").Push) != 0 {
		t.Fatal("Duplicate kept push credentials")
	}
	withoutPush, err := json.Marshal(p.WithoutPush())
	if err != nil || bytes.Contains(withoutPush, []byte("Secret")) || bytes.Contains(withoutPush, []byte(`"push"`)) {
		t.Fatalf("WithoutPush leaked push: %s (%v)", withoutPush, err)
	}

	savedBytes, err := model.Encode(restored)
	if err != nil {
		t.Fatalf("encode with push: %v", err)
	}
	reloaded, err := model.Decode(savedBytes)
	if err != nil {
		t.Fatalf("decode with push: %v", err)
	}
	if !reflect.DeepEqual(reloaded.Profiles[0].Push, restored.Profiles[0].Push) {
		t.Fatalf("round-trip mismatch: %v vs %v", reloaded.Profiles[0].Push, restored.Profiles[0].Push)
	}
	if d, ok := parseDestination(reloaded.Profiles[0].Push, Bark); !ok || !strings.HasSuffix(d.Target, "/deviceSecret") {
		t.Fatalf("bark target lost after round-trip: (%v, %v)", d, ok)
	}

	if err := SetTarget(&reloaded.Profiles[0], Bark, "  "); err != nil {
		t.Fatalf("clear bark target: %v", err)
	}
	if _, ok := reloaded.Profiles[0].Push[string(Bark)]; ok {
		t.Fatal("bark should be removed after clearing")
	}
	if !reloaded.Profiles[0].Notify {
		t.Fatal("clearing bark affected notify")
	}
	if _, ok := reloaded.Profiles[0].Push[string(Webhook)]; !ok {
		t.Fatal("clearing bark removed webhook")
	}
}

func TestDispatchRespectsRunSnapshotAndRevocation(t *testing.T) {
	s := model.Default()
	p := &s.Profiles[0]
	if err := SetTarget(p, Bark, "http://127.0.0.1:18080/deviceSecret"); err != nil {
		t.Fatalf("SetTarget: %v", err)
	}
	disabled := p.Clone()

	setPushEnabled(t, p, Bark, true)
	run := p.Clone()

	var calls atomic.Int32
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return makeResponse(r, 200, `{"code":200}`, nil), nil
		}),
	}
	assertSilent := func(name string, runProfile model.Profile, current *model.Settings) {
		t.Helper()
		client.Dispatch(context.Background(), runProfile, current, EventSuccess, func(msg string) {
			t.Fatalf("%s: unexpected log: %s", name, msg)
		})
		if calls.Load() != 0 {
			t.Fatalf("%s: expected 0 transport calls, got %d", name, calls.Load())
		}
	}

	// Disabled when the run was snapshotted, even though enabled in current.
	assertSilent("disabled-at-start", disabled, s)

	// Disabled in current after run started.
	setPushEnabled(t, &s.Profiles[0], Bark, false)
	assertSilent("disabled-later", run, s)

	// Re-enabled with a different target in current.
	setPushEnabled(t, &s.Profiles[0], Bark, true)
	if err := SetTarget(&s.Profiles[0], Bark, "http://127.0.0.1:18080/newDevice"); err != nil {
		t.Fatalf("SetTarget newDevice: %v", err)
	}
	assertSilent("target-changed", run, s)

	// Channel removed in current.
	if err := SetTarget(&s.Profiles[0], Bark, ""); err != nil {
		t.Fatalf("clear target: %v", err)
	}
	assertSilent("channel-removed", run, s)

	// Profile no longer exists in current.
	assertSilent("profile-deleted", run, model.Default())

	// Nil settings.
	assertSilent("nil-settings", run, nil)
}

func TestScheduledRunPostsToBothChannelsAfterSwitching(t *testing.T) {
	s := model.Default()
	p := &s.Profiles[0]
	p.Name = "早班 & 晚班"
	if err := SetTarget(p, Bark, "http://127.0.0.1:18081/testKey/旧内容?group=bad"); err != nil {
		t.Fatalf("SetTarget bark: %v", err)
	}
	if err := SetTarget(p, Webhook, "http://127.0.0.1:18082/events?token=local"); err != nil {
		t.Fatalf("SetTarget webhook: %v", err)
	}
	setPushEnabled(t, p, Bark, true)
	setPushEnabled(t, p, Webhook, true)
	if p.Notify {
		t.Fatal("default profile notify should be false")
	}

	run := p.Clone()
	s.Profiles = append(s.Profiles, model.BlankProfile("其他"))
	s.Selected = 1

	var mu sync.Mutex
	recorded := map[string]recordedRequest{}
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := decodeRecorded(t, r)
			mu.Lock()
			recorded[r.URL.Host] = rec
			mu.Unlock()
			switch r.URL.Host {
			case "127.0.0.1:18081":
				return makeResponse(r, 200, `{"code":200,"message":"success"}`, nil), nil
			case "127.0.0.1:18082":
				return makeResponse(r, 204, "", nil), nil
			default:
				t.Errorf("unexpected host: %s", r.URL.Host)
				return nil, errors.New("unexpected host")
			}
		}),
	}

	var logs []string
	sent, failed := client.Dispatch(context.Background(), run, s, EventStopped, func(msg string) {
		logs = append(logs, msg)
	})
	if sent != 2 || failed != 0 || strings.Count(strings.Join(logs, "\n"), "已发送") != 2 {
		t.Fatalf("unexpected delivery results: %v", logs)
	}

	if len(recorded) != 2 {
		t.Fatalf("expected 2 deliveries, got %d", len(recorded))
	}

	barkReq := recorded["127.0.0.1:18081"]
	if barkReq.Method != http.MethodPost || barkReq.RequestURI != "/push" {
		t.Fatalf("unexpected Bark request: %s %s", barkReq.Method, barkReq.RequestURI)
	}
	if !strings.Contains(strings.ToLower(barkReq.ContentType), "application/json") {
		t.Fatalf("unexpected Bark content-type: %q", barkReq.ContentType)
	}
	if strings.Contains(barkReq.RawBody, `\u0026`) {
		t.Fatalf("expected unescaped '&' in Bark JSON: %s", barkReq.RawBody)
	}
	wantBark := map[string]any{
		"device_key": "testKey",
		"title":      "MaaMyGO",
		"group":      "MaaMyGO",
		"body":       "早班 & 晚班 · 任务已停止",
	}
	if !reflect.DeepEqual(barkReq.Payload, wantBark) {
		t.Fatalf("Bark payload = %#v, want %#v", barkReq.Payload, wantBark)
	}

	hookReq := recorded["127.0.0.1:18082"]
	if hookReq.Method != http.MethodPost || hookReq.RequestURI != "/events?token=local" {
		t.Fatalf("unexpected Webhook request: %s %s", hookReq.Method, hookReq.RequestURI)
	}
	wantHook := map[string]any{
		"title":   "MaaMyGO",
		"profile": "早班 & 晚班",
		"status":  "stopped",
		"body":    "早班 & 晚班 · 任务已停止",
	}
	if !reflect.DeepEqual(hookReq.Payload, wantHook) {
		t.Fatalf("Webhook payload = %#v, want %#v", hookReq.Payload, wantHook)
	}
}

func TestBarkChecksApplicationStatusAndHTTPAndNeverFollowsRedirects(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		headers  map[string]string
		expected string
	}{
		{
			name:     "bark-app-error",
			status:   200,
			body:     `{"code":400,"message":"privateKey"}`,
			expected: "错误码 400",
		},
		{
			name:     "bark-invalid-json",
			status:   200,
			body:     "privateKey",
			expected: "无法识别",
		},
		{
			name:     "bark-missing-code",
			status:   200,
			body:     `{"message":"privateKey"}`,
			expected: "无法识别",
		},
		{
			name:     "redirect-307",
			status:   307,
			body:     `{"code":200}`,
			headers:  map[string]string{"Location": "http://127.0.0.1:19999/redirect?leak=privateKey"},
			expected: "HTTP 307",
		},
		{
			name:     "redirect-302-downgrade",
			status:   302,
			body:     "",
			headers:  map[string]string{"Location": "https://evil.example/steal"},
			expected: "HTTP 302",
		},
		{
			name:     "http-401",
			status:   401,
			body:     "privateKey",
			expected: "HTTP 401",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var rec recordedRequest
			client := &Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					rec = decodeRecorded(t, r)
					return makeResponse(r, tc.status, tc.body, tc.headers), nil
				}),
			}
			delivery, err := Bark.Prepare("http://127.0.0.1:18083/privateKey", "测试配置", EventTest)
			if err != nil {
				t.Fatalf("Prepare: %v", err)
			}
			err = client.Send(context.Background(), delivery)
			if err == nil {
				t.Fatalf("expected error containing %q", tc.expected)
			}
			if !strings.Contains(err.Error(), tc.expected) || strings.Contains(err.Error(), "privateKey") {
				t.Fatalf("unexpected error: %q", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected exactly 1 request (no redirects), got %d", calls.Load())
			}
			if rec.Payload["body"] != "测试配置 · 这是一条测试通知" {
				t.Fatalf("unexpected payload body: %v", rec.Payload["body"])
			}
		})
	}
}

func TestWebhookEventSummariesAndErrorRedaction(t *testing.T) {
	eventBodies := map[string]string{
		EventSuccess: "主号 · 任务完成",
		EventFailed:  "主号 · 任务失败，请查看运行记录",
		EventStopped: "主号 · 任务已停止",
		EventTest:    "主号 · 这是一条测试通知",
	}
	for ev, wantBody := range eventBodies {
		d, err := Webhook.Prepare("http://127.0.0.1:18084/hook?token=hookSecret", "主号", ev)
		if err != nil {
			t.Fatalf("Prepare(%s): %v", ev, err)
		}
		if d.payload["body"] != wantBody || d.payload["status"] != ev {
			t.Fatalf("Prepare(%s) payload = %#v", ev, d.payload)
		}
	}

	// Transport error containing secret must be redacted.
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("dial failed for %s", r.URL.String())
		}),
	}
	d, err := Webhook.Prepare("http://127.0.0.1:18084/hook?token=hookSecret", "主号", EventFailed)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	err = client.Send(context.Background(), d)
	if err == nil || !strings.Contains(err.Error(), "无法发送") || strings.Contains(err.Error(), "hookSecret") {
		t.Fatalf("unexpected transport error: %v", err)
	}

	// Redirect on Webhook must not be followed.
	var calls atomic.Int32
	redirectClient := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return makeResponse(r, 308, "hookSecret", map[string]string{"Location": "http://evil.example/hookSecret"}), nil
		}),
	}
	err = redirectClient.Send(context.Background(), d)
	if err == nil || !strings.Contains(err.Error(), "HTTP 308") || strings.Contains(err.Error(), "hookSecret") {
		t.Fatalf("unexpected redirect error: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("redirect was followed: calls=%d", calls.Load())
	}
}

func TestTimeoutAndCancellationAreRedacted(t *testing.T) {
	client := &Client{
		Timeout: 30 * time.Millisecond,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, fmt.Errorf("slow %s: %w", r.URL.String(), r.Context().Err())
		}),
	}
	d, err := Webhook.Prepare("http://127.0.0.1:18085/hook?token=timeoutSecret", "配置", EventSuccess)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	err = client.Send(context.Background(), d)
	if err == nil || !strings.Contains(err.Error(), "连接超时") || strings.Contains(err.Error(), "timeoutSecret") {
		t.Fatalf("expected redacted timeout error, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = client.Send(ctx, d)
	if err == nil || !strings.Contains(err.Error(), "无法发送") || strings.Contains(err.Error(), "timeoutSecret") {
		t.Fatalf("expected redacted cancel error, got %v", err)
	}
}

func TestEnvGuardsBlockOutboundForTestAndSmoke(t *testing.T) {
	external, err := Bark.Prepare("https://bark.example.org/extSecret", "配置", EventSuccess)
	if err != nil {
		t.Fatalf("Prepare external: %v", err)
	}
	loopback, err := Bark.Prepare("http://127.0.0.1:18086/localSecret", "配置", EventSuccess)
	if err != nil {
		t.Fatalf("Prepare loopback: %v", err)
	}

	for _, tc := range []struct {
		name      string
		testEnv   string
		smokeEnv  string
		wantBlock bool
	}{
		{name: "test-env-blocks", testEnv: "1", smokeEnv: "", wantBlock: true},
		{name: "smoke-env-blocks", testEnv: "", smokeEnv: "1", wantBlock: true},
		{name: "both-block", testEnv: "1", smokeEnv: "1", wantBlock: true},
		{name: "both-empty-allows-fake-transport", testEnv: "", smokeEnv: "", wantBlock: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MAA_MAC_TEST", tc.testEnv)
			t.Setenv("MAA_MAC_SMOKE", tc.smokeEnv)

			var calls atomic.Int32
			client := &Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					return makeResponse(r, 200, `{"code":200}`, nil), nil
				}),
			}

			err := client.Send(context.Background(), external)
			if tc.wantBlock {
				if err == nil || !strings.Contains(err.Error(), "测试环境") || strings.Contains(err.Error(), "extSecret") {
					t.Fatalf("expected blocked external send, got %v", err)
				}
				if calls.Load() != 0 {
					t.Fatalf("blocked external send still hit transport %d times", calls.Load())
				}
			} else {
				if err != nil {
					t.Fatalf("expected fake transport delivery when guards unset, got %v", err)
				}
				if calls.Load() != 1 {
					t.Fatalf("expected 1 transport call, got %d", calls.Load())
				}
			}

			// Loopback stays usable for local mock tests even when guard env vars are set.
			if err := client.Send(context.Background(), loopback); err != nil {
				t.Fatalf("loopback delivery failed under %s: %v", tc.name, err)
			}
		})
	}
}

func TestDispatchRunsChannelsInParallelAndLogsSafely(t *testing.T) {
	s := model.Default()
	p := &s.Profiles[0]
	p.Name = "并行测试"
	if err := SetTarget(p, Bark, "http://127.0.0.1:18087/secretBark"); err != nil {
		t.Fatalf("SetTarget bark: %v", err)
	}
	if err := SetTarget(p, Webhook, "http://127.0.0.1:18088/hook?token=secretHook"); err != nil {
		t.Fatalf("SetTarget webhook: %v", err)
	}
	setPushEnabled(t, p, Bark, true)
	setPushEnabled(t, p, Webhook, true)

	// Barrier proves both channels are in flight concurrently before either completes.
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	client := &Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			entered <- struct{}{}
			<-release
			return makeResponse(r, 502, "secretBark secretHook", nil), nil
		}),
	}

	go func() {
		<-entered
		<-entered
		close(release)
	}()

	var logs []string
	client.Dispatch(context.Background(), p.Clone(), s, EventFailed, func(msg string) {
		logs = append(logs, msg)
	})

	if len(logs) != 2 {
		t.Fatalf("expected 2 failure logs, got %v", logs)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "Bark 推送 · 并行测试 · 发送失败 · 服务返回 HTTP 502") ||
		!strings.Contains(joined, "Webhook 推送 · 并行测试 · 发送失败 · 服务返回 HTTP 502") {
		t.Fatalf("unexpected log entries: %v", logs)
	}
	if strings.Contains(joined, "secretBark") || strings.Contains(joined, "secretHook") {
		t.Fatalf("logs leaked secrets: %v", logs)
	}

	// Package-level Dispatch under MAA_MAC_TEST blocks external outbound cleanly and tolerates nil log.
	t.Setenv("MAA_MAC_TEST", "1")
	ext := model.Default()
	if err := SetTarget(&ext.Profiles[0], Bark, "https://bark.example.org/topSecret"); err != nil {
		t.Fatalf("SetTarget ext: %v", err)
	}
	setPushEnabled(t, &ext.Profiles[0], Bark, true)
	var extLogs []string
	Dispatch(context.Background(), ext.Profiles[0].Clone(), ext, EventSuccess, func(msg string) {
		extLogs = append(extLogs, msg)
	})
	if len(extLogs) != 1 || !strings.Contains(extLogs[0], "测试环境") || strings.Contains(extLogs[0], "topSecret") {
		t.Fatalf("unexpected package Dispatch logs: %v", extLogs)
	}
	Dispatch(context.Background(), ext.Profiles[0].Clone(), ext, EventSuccess, nil)
}

func TestBarkDevicesRoundTripAndDispatch(t *testing.T) {
	s := model.Default()
	const base = "http://127.0.0.1:18087/"
	devices := []Destination{
		{Enabled: false, Target: base + "secretOff"},
		{Enabled: true, Target: base + "secretA"},
		{Enabled: true, Target: base + "secretB"},
		{Enabled: true, Target: base + "secretA/example"},
		{Enabled: true, Target: base + "secretRemoved"},
		{Enabled: true, Target: base + "secretRevoked"},
	}
	SetDestinations(&s.Profiles[0], Bark, devices)
	raw, err := model.Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := model.Decode(raw)
	if err != nil || !reflect.DeepEqual(Destinations(cfg.Profiles[0], Bark), devices) {
		t.Fatal("Bark targets did not round-trip", err)
	}
	run := cfg.Profiles[0].Clone()
	extra := cfg.Profiles[0].Push["bark"].(map[string]any)["additional"].([]model.PushTarget)
	extra[0].Enabled = false
	if !Destinations(run, Bark)[1].Enabled {
		t.Fatal("snapshot shared device data")
	}
	for _, p := range []model.Profile{run.WithoutPush(), run.Duplicate("副本")} {
		b, err := json.Marshal(p)
		if err != nil || bytes.Contains(b, []byte("secret")) {
			t.Fatal("private devices leaked", err)
		}
	}
	SetDestinations(&cfg.Profiles[0], Bark, []Destination{devices[0], devices[2], devices[1], devices[3],
		{Enabled: false, Target: base + "secretRevoked"}, {Enabled: true, Target: base + "secretNew"}})
	var mu sync.Mutex
	seen := map[string]int{}
	client := Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec := decodeRecorded(t, r)
		key := rec.Payload["device_key"].(string)
		mu.Lock()
		seen[key]++
		mu.Unlock()
		if key == "secretB" {
			return makeResponse(r, 502, "secretB", nil), nil
		}
		return makeResponse(r, 200, `{"code":200}`, nil), nil
	})}
	var logs []string
	sent, failed := client.Dispatch(t.Context(), run, cfg, EventTest, func(line string) { logs = append(logs, line) })
	if sent != 1 || failed != 1 || !reflect.DeepEqual(seen, map[string]int{"secretA": 1, "secretB": 1}) {
		t.Fatal("duplicate, revoked, disabled or missing delivery")
	}
	got := strings.Join(logs, "\n")
	if len(logs) != 2 || !strings.Contains(got, "Bark 2 推送 · "+run.Name+" · 发送失败") || !strings.Contains(got, "Bark 3 推送 · "+run.Name+" · 已发送") || strings.Contains(got, "secret") || strings.Contains(got, "127.0.0.1") {
		t.Fatal("unsafe or ambiguous per-device log")
	}
}
