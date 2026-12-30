package ghrelease

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// GitHub's anonymous REST quota is shared by all updaters in the app.
// Remember server deadlines without sleeping on the task scheduler.
type cooldowns struct {
	mu    sync.Mutex
	until map[string]LimitError
}

var githubLimits = cooldowns{until: make(map[string]LimitError)}

type limitedTransport struct {
	base   http.RoundTripper
	limits *cooldowns
}

func RespectLimits(base http.RoundTripper) http.RoundTripper {
	return limitedTransport{base, &githubLimits}
}

type LimitError struct {
	Host   string
	Status int
	Until  time.Time
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("%s 请求暂停（HTTP %d），%s 后可重试", e.Host, e.Status, e.Until.Local().Format("15:04:05"))
}

func (t limitedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Hostname()
	if host != "api.github.com" && host != "github.com" {
		return t.base.RoundTrip(req)
	}
	if err := t.limits.check(host); err != nil {
		return nil, err
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if err := t.limits.observe(host, resp.StatusCode, resp.Header); err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

func (c *cooldowns) check(host string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.until[host]; time.Now().Before(e.Until) {
		return &e
	}
	return nil
}

func (c *cooldowns) observe(host string, status int, h http.Header) error {
	if status != 403 && status != 429 && !(status == 503 && h.Get("Retry-After") != "") {
		return nil
	}
	now := time.Now()
	until := now.Add(time.Minute)
	if v := h.Get("Retry-After"); v != "" {
		if seconds, err := strconv.ParseUint(v, 10, 32); err == nil {
			until = now.Add(time.Duration(seconds) * time.Second)
		} else if date, err := http.ParseTime(v); err == nil && date.After(now) {
			until = date
		}
	}
	if h.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(reset, 0).After(until) {
			until = time.Unix(reset, 0)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := LimitError{host, status, until}
	if until.After(c.until[host].Until) {
		c.until[host] = e
	}
	return &e
}
