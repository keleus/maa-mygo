// Package push sends external completion notices to Bark and Webhook endpoints.
// Only a short, locally constructed summary leaves the Mac. Worker output can
// contain device addresses, paths and IDs.
package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/model"
)

// Channel identifies a supported external push provider.
type Channel string

const (
	Bark    Channel = "bark"
	Webhook Channel = "webhook"
)

const (
	EventSuccess = "success"
	EventFailed  = "failed"
	EventStopped = "stopped"
	EventTest    = "test"
)

const (
	defaultConnectTimeout = 4 * time.Second
	defaultRequestTimeout = 8 * time.Second
	maxTargetLength       = 4096
	maxBarkResponseBytes  = 16 * 1024
)

var allChannels = []Channel{Bark, Webhook}

// Destination stores a channel's opt-in state and normalized target.
// Both a Bark key and a webhook URL can grant permission to send messages, so
// formatting Destination never reveals Target.
type Destination struct {
	Enabled bool   `json:"enabled"`
	Target  string `json:"target"`
}

func (d Destination) String() string {
	return fmt.Sprintf("Destination{Enabled:%t, Target:<redacted>}", d.Enabled)
}

func (d Destination) GoString() string {
	return d.String()
}

// Label returns the user-facing display name for the channel.
func (c Channel) Label() string {
	switch c {
	case Bark:
		return "Bark"
	case Webhook:
		return "Webhook"
	default:
		return ""
	}
}

func eventSummary(event string) (string, string, error) {
	switch event {
	case EventSuccess:
		return EventSuccess, "任务完成", nil
	case EventFailed:
		return EventFailed, "任务失败，请查看运行记录", nil
	case EventStopped:
		return EventStopped, "任务已停止", nil
	case EventTest:
		return EventTest, "这是一条测试通知", nil
	default:
		return "", "", errors.New("未知推送事件")
	}
}

// Normalize validates and normalizes a Bark device key / link or Webhook URL.
// Bark's sample link is /device_key/title/body; only the origin and key are
// retained, dropping any sample text, query parameters and fragments.
// Error messages never echo the input or credentials.
func (c Channel) Normalize(input string) (string, error) {
	u, err := c.normalizeURL(input)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (c Channel) normalizeURL(input string) (*url.URL, error) {
	label := c.Label()
	if label == "" {
		return nil, errors.New("未知推送渠道")
	}
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, fmt.Errorf("请先填写 %s 推送地址", label)
	}
	if len(input) > maxTargetLength || !utf8.ValidString(input) || hasForbiddenInputChars(input) {
		return nil, fmt.Errorf("%s 推送地址无效", label)
	}

	bareKey := c == Bark && !strings.Contains(input, "://")
	var u *url.URL
	if bareKey {
		u = &url.URL{Scheme: "https", Host: "api.day.app", Path: "/"}
	} else {
		if !strings.HasPrefix(input, "https://") && !strings.HasPrefix(input, "http://") {
			return nil, fmt.Errorf("请填写 %s 的 HTTPS 地址", label)
		}
		parsed, err := url.Parse(input)
		if err != nil || parsed.Opaque != "" {
			return nil, fmt.Errorf("%s 推送地址无效", label)
		}
		u = parsed
	}

	if u.User != nil {
		return nil, fmt.Errorf("%s 推送地址不能包含账号或密码", label)
	}
	if err := validateHost(u, label); err != nil {
		return nil, err
	}
	if u.Scheme != "https" && !isLoopback(u) {
		return nil, fmt.Errorf("%s 仅支持 HTTPS 或本机回环地址", label)
	}

	switch c {
	case Bark:
		var key string
		if bareKey {
			key = input
		} else {
			trimmed := strings.TrimLeft(u.EscapedPath(), "/")
			key, _, _ = strings.Cut(trimmed, "/")
		}
		if key == "" || key == "push" || !isValidBarkKey(key) {
			return nil, errors.New("请粘贴 Bark 设备密钥或包含密钥的推送链接")
		}
		u.Path = "/" + key
		u.RawPath = ""
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		u.RawFragment = ""
	case Webhook:
		if u.Fragment != "" || u.RawFragment != "" || strings.Contains(input, "#") {
			return nil, errors.New("Webhook 地址不能包含片段标识（#）")
		}
	}
	return u, nil
}

func hasForbiddenInputChars(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == '\\' || b < 0x20 || b == 0x7f {
			return true
		}
	}
	return false
}

func validateHost(u *url.URL, label string) error {
	if u.Host == "" {
		return fmt.Errorf("%s 推送地址无效", label)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%s 推送地址无效", label)
	}
	if strings.HasPrefix(u.Host, "[") {
		end := strings.IndexByte(u.Host, ']')
		if end < 0 {
			return fmt.Errorf("%s 推送地址无效", label)
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return fmt.Errorf("%s 推送地址无效", label)
		}
		rest := u.Host[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") || !validPort(rest[1:]) {
				return fmt.Errorf("%s 推送地址无效", label)
			}
		}
	} else {
		if strings.ContainsAny(host, " #%/:<>?@[\\]^|") {
			return fmt.Errorf("%s 推送地址无效", label)
		}
		if colon := strings.IndexByte(u.Host, ':'); colon >= 0 {
			if !validPort(u.Host[colon+1:]) {
				return fmt.Errorf("%s 推送地址无效", label)
			}
		}
	}
	return nil
}

func validPort(p string) bool {
	if p == "" {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < '0' || p[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(p, 10, 16)
	return err == nil && n > 0
}

func isValidBarkKey(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		ok := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_'
		if !ok {
			return false
		}
	}
	return true
}

func isLoopback(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "127.0.0.1" || host == "localhost" {
		return true
	}
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(host)
		return err == nil && addr.Zone() == "" && addr == netip.MustParseAddr("::1")
	}
	return false
}

func testEnvBlocked() bool {
	return os.Getenv("MAA_MAC_TEST") != "" || os.Getenv("MAA_MAC_SMOKE") != ""
}

// SetTarget updates or clears a profile's push target for the given channel.
// Clearing with blank input removes the channel entry. New targets start
// disabled until explicitly opted in.
func SetTarget(p *model.Profile, ch Channel, input string) error {
	if p == nil {
		return errors.New("配置不存在")
	}
	if ch.Label() == "" {
		return errors.New("未知推送渠道")
	}
	if strings.TrimSpace(input) == "" {
		delete(p.Push, string(ch))
		return nil
	}
	target, err := ch.Normalize(input)
	if err != nil {
		return err
	}
	enabled := false
	if existing, ok := parseDestination(p.Push, ch); ok {
		enabled = existing.Enabled
	}
	if p.Push == nil {
		p.Push = map[string]any{}
	}
	p.Push[string(ch)] = map[string]any{
		"enabled": enabled,
		"target":  target,
	}
	return nil
}

// Delivery is a prepared push request with normalized target and short payload.
// Its string representations never reveal credentials or URLs.
type Delivery struct {
	channel Channel
	url     *url.URL
	payload map[string]any
}

func (d Delivery) String() string {
	return fmt.Sprintf("Delivery{Channel:%s}", d.channel)
}

func (d Delivery) GoString() string {
	return d.String()
}

// Prepare validates the target and builds a short summary payload for event.
func (c Channel) Prepare(target, profile, event string) (*Delivery, error) {
	u, err := c.normalizeURL(target)
	if err != nil {
		return nil, err
	}
	status, summary, err := eventSummary(event)
	if err != nil {
		return nil, err
	}
	body := fmt.Sprintf("%s · %s", profile, summary)
	var payload map[string]any
	switch c {
	case Bark:
		key := strings.TrimPrefix(u.Path, "/")
		u.Path = "/push"
		u.RawPath = ""
		payload = map[string]any{
			"device_key": key,
			"title":      "MaaMyGO",
			"body":       body,
			"group":      "MaaMyGO",
		}
	case Webhook:
		payload = map[string]any{
			"title":   "MaaMyGO",
			"body":    body,
			"profile": profile,
			"status":  status,
		}
	}
	return &Delivery{
		channel: c,
		url:     u,
		payload: payload,
	}, nil
}

// Send transmits the prepared delivery using the default client.
func (d *Delivery) Send(ctx context.Context) error {
	return defaultClient.Send(ctx, d)
}

// Client executes push deliveries with safe default timeouts and no-redirect
// policy. Tests may set Transport and Timeout to run fully offline.
type Client struct {
	Transport      http.RoundTripper
	ConnectTimeout time.Duration
	Timeout        time.Duration
}

var defaultClient Client

func (c *Client) connectTimeout() time.Duration {
	if c != nil && c.ConnectTimeout > 0 {
		return c.ConnectTimeout
	}
	return defaultConnectTimeout
}

func (c *Client) timeout() time.Duration {
	if c != nil && c.Timeout > 0 {
		return c.Timeout
	}
	return defaultRequestTimeout
}

// Send executes a single delivery. Never forwards the URL, response text or
// underlying HTTP error to callers, including when a server echoes a secret.
func (c *Client) Send(ctx context.Context, d *Delivery) error {
	if d == nil || d.url == nil || d.channel.Label() == "" {
		return errors.New("无法初始化推送连接")
	}
	local := isLoopback(d.url)
	if testEnvBlocked() && !local {
		return errors.New("测试环境已拦截外部推送")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	bodyBytes, err := marshalJSONNoEscape(d.payload)
	if err != nil {
		return errors.New("无法初始化推送连接")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		return errors.New("无法初始化推送连接")
	}
	req.Header.Set("Content-Type", "application/json")

	timeout := c.timeout()
	var tr http.RoundTripper
	if c != nil && c.Transport != nil {
		tr = c.Transport
	} else {
		connectTimeout := c.connectTimeout()
		owned := &http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   connectTimeout,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          1,
			IdleConnTimeout:       10 * time.Second,
			TLSHandshakeTimeout:   connectTimeout,
			ExpectContinueTimeout: 1 * time.Second,
			ResponseHeaderTimeout: timeout,
		}
		if !local {
			owned.Proxy = http.ProxyFromEnvironment
		}
		defer owned.CloseIdleConnections()
		tr = owned
	}

	httpClient := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		if isTimeoutErr(err) {
			return errors.New("连接超时，请检查网络和推送地址")
		}
		return errors.New("无法发送，请检查网络和推送地址")
	}
	if resp.Body != nil {
		defer resp.Body.Close()
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("服务返回 HTTP %d", resp.StatusCode)
	}
	if d.channel == Bark {
		if resp.Body == nil {
			return errors.New("无法识别 Bark 响应，请检查服务地址")
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBarkResponseBytes))
		if err != nil {
			if isTimeoutErr(err) {
				return errors.New("连接超时，请检查网络和推送地址")
			}
			return errors.New("无法识别 Bark 响应，请检查服务地址")
		}
		var reply struct {
			Code *int32 `json:"code"`
		}
		if err := json.Unmarshal(raw, &reply); err != nil || reply.Code == nil {
			return errors.New("无法识别 Bark 响应，请检查服务地址")
		}
		if *reply.Code != 200 {
			return fmt.Errorf("Bark 返回错误码 %d，请检查设备密钥", *reply.Code)
		}
	}
	return nil
}

func marshalJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

func isTimeoutErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// Dispatch sends completion notices synchronously (delivering enabled channels
// in parallel internally). The job owns its original opt-ins; a changed,
// disabled or removed destination in current revokes that consent.
func Dispatch(ctx context.Context, run model.Profile, current *model.Settings, event string, log func(string)) {
	defaultClient.Dispatch(ctx, run, current, event, log)
}

// Dispatch is the Client-bound equivalent of package-level Dispatch.
func (c *Client) Dispatch(ctx context.Context, run model.Profile, current *model.Settings, event string, log func(string)) {
	if current == nil || run.ID == "" {
		return
	}
	var saved *model.Profile
	for i := range current.Profiles {
		if current.Profiles[i].ID == run.ID {
			saved = &current.Profiles[i]
			break
		}
	}
	if saved == nil {
		return
	}

	type pendingJob struct {
		channel Channel
		target  string
	}
	var jobs []pendingJob
	for _, ch := range allChannels {
		runDest, ok := parseDestination(run.Push, ch)
		if !ok || !runDest.Enabled {
			continue
		}
		savedDest, ok := parseDestination(saved.Push, ch)
		if !ok || savedDest != runDest {
			continue
		}
		jobs = append(jobs, pendingJob{channel: ch, target: runDest.Target})
	}
	if len(jobs) == 0 {
		return
	}

	var logMu sync.Mutex
	report := func(msg string) {
		if log == nil {
			return
		}
		logMu.Lock()
		defer logMu.Unlock()
		log(msg)
	}

	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Add(1)
		go func(job pendingJob) {
			defer wg.Done()
			label := fmt.Sprintf("%s 推送 · %s", job.channel.Label(), run.Name)
			delivery, err := job.channel.Prepare(job.target, run.Name, event)
			if err == nil {
				err = c.Send(ctx, delivery)
			}
			if err != nil {
				report(fmt.Sprintf("%s · 发送失败 · %s", label, err))
			}
		}(job)
	}
	wg.Wait()
}

func parseDestination(pushMap map[string]any, ch Channel) (Destination, bool) {
	if len(pushMap) == 0 {
		return Destination{}, false
	}
	raw, ok := pushMap[string(ch)]
	if !ok || raw == nil {
		return Destination{}, false
	}
	switch v := raw.(type) {
	case map[string]any:
		var d Destination
		for field, value := range v {
			switch field {
			case "enabled":
				b, ok := value.(bool)
				if !ok {
					return Destination{}, false
				}
				d.Enabled = b
			case "target":
				s, ok := value.(string)
				if !ok || !utf8.ValidString(s) {
					return Destination{}, false
				}
				d.Target = s
			default:
				return Destination{}, false
			}
		}
		return d, true
	case Destination:
		if !utf8.ValidString(v.Target) {
			return Destination{}, false
		}
		return v, true
	case *Destination:
		if v == nil || !utf8.ValidString(v.Target) {
			return Destination{}, false
		}
		return *v, true
	default:
		return Destination{}, false
	}
}
