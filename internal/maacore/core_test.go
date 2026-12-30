package maacore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResourceOrder(t *testing.T) {
	home := t.TempDir()
	roots := []string{filepath.Join(home, "core"), filepath.Join(home, "resource"), filepath.Join(home, "ota")}
	var want, android []string
	for i, root := range roots {
		layers := []string{root}
		if i != 1 {
			layers = append(layers, filepath.Join(root, "resource", "global", "YoStarJP"))
		}
		for _, layer := range layers {
			ios := filepath.Join(layer, "resource", "platform_diff", "iOS")
			if err := os.MkdirAll(ios, 0700); err != nil {
				t.Fatal(err)
			}
			want = append(want, layer, ios)
			android = append(android, layer)
		}
	}
	for touch, expected := range map[string][]string{"adb": android, "MacPlayTools": want} {
		var got []string
		err := loadResources(roots, device{client: "YoStarJP", touch: touch}, func(path string) uint8 {
			got = append(got, path)
			return 1
		})
		if err != nil || !slices.Equal(got, expected) {
			t.Fatalf("%s: %v, %v", touch, got, err)
		}
	}
}

func TestInitializeOfflineAndCloseOnce(t *testing.T) {
	cfg := Config{Home: t.TempDir(), Version: "6.1", Layers: []string{t.TempDir()}}
	d, err := parseDevice(map[string]any{
		"client": "txwy", "touch": "MacPlayTools", "gpu": true, "pause": true, "lite": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	var token uintptr
	a := &api{
		version: func() string { return "v6.1" },
		setUserDir: func(dir string) uint8 {
			if dir != filepath.Join(cfg.Home, "core-data") {
				t.Fatal(dir)
			}
			calls = append(calls, "user")
			return 1
		},
		setStatic: func(k int32, s string) uint8 {
			calls = append(calls, fmt.Sprint(k, s))
			return 1
		},
		load: func(s string) uint8 { calls = append(calls, "load"); return 1 },
		create: func(callback, cookie uintptr) uintptr {
			token = cookie
			if _, ok := sinks.Load(cookie); !ok || cookie == 0 {
				t.Fatal("missing callback registration")
			}
			return 7
		},
		setInstance: func(h uintptr, k int32, s string) uint8 {
			calls = append(calls, fmt.Sprint(k, s))
			return 1
		},
		appendTask: func(h uintptr, kind string, args string) int32 {
			if h != 7 || kind != "Fight" || args != `{"id":9007199254740993}` {
				t.Fatalf("%d %s %s", h, kind, args)
			}
			return 1
		},
		running: func(uintptr) uint8 { return 0 },
		destroy: func(uintptr) {
			if _, ok := sinks.Load(token); !ok {
				t.Fatal("callback unregistered before destroy")
			}
			calls = append(calls, "destroy")
		},
	}
	core, err := initialize(cfg, d, a)
	if err != nil {
		t.Fatal(err)
	}
	alias := *core
	if _, err := core.Append("Fight", map[string]any{"id": json.Number("9007199254740993")}); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Append("Fight\x00Other", nil); err == nil {
		t.Fatal("embedded NUL accepted")
	}
	core.Close()
	alias.Close()
	if _, ok := sinks.Load(token); ok {
		t.Fatal("callback registration leaked")
	}
	if _, err := alias.Append("Fight", nil); !errors.Is(err, errClosed) {
		t.Fatal(err)
	}
	want := []string{"user", "2webgpu:0", "load", "2MacPlayTools", "31", "40", "6txwy", "destroy"}
	if !slices.Equal(calls, want) {
		t.Fatal(calls)
	}
	calls = nil
	a.setInstance = func(uintptr, int32, string) uint8 { return 0 }
	if _, err := initialize(cfg, d, a); err == nil || calls[len(calls)-1] != "destroy" {
		t.Fatalf("setup failure leaked handle: %v %v", calls, err)
	}
	calls = nil
	cfg.Version = "6.2"
	if _, err := initialize(cfg, d, a); err == nil || len(calls) != 0 {
		t.Fatal("version mismatch did not fail early")
	}
}

func TestOptionalBindingsAreLazy(t *testing.T) {
	calls := map[string]int{}
	a, err := bind(func(name string, _ any) error {
		calls[name]++
		if name == "AsstGetImageBgr" {
			return errors.New("symbol not found")
		}
		return nil
	}, 1)
	if err != nil || len(calls) != 13 {
		t.Fatalf("%v %v", calls, err)
	}
	for range 2 {
		if _, err := a.getBGR(); err == nil || !strings.Contains(err.Error(), "AsstGetImageBgr") {
			t.Fatal(err)
		}
	}
	if calls["AsstGetImageBgr"] != 1 {
		t.Fatal(calls)
	}
}

func fakeCore(t *testing.T) *Core {
	t.Helper()
	q, token := registerInbox()
	a := &api{running: func(uintptr) uint8 { return 0 }, destroy: func(uintptr) {}}
	c := &Core{&instance{api: a, handle: 1, token: token, inbox: q}}
	t.Cleanup(c.Close)
	return c
}

func emit(c *Core, code int32, data string) {
	buf := []byte(data + "\x00")
	receive(code, &buf[0], c.token)
	clear(buf)
}

func TestCallbackCopyOverflowAndLateDelivery(t *testing.T) {
	c := fakeCore(t)
	emit(c, 3, `{"n":9007199254740993}`)
	e, err := c.Next(t.Context())
	if err != nil || e.Code != 3 || e.Data["n"] != json.Number("9007199254740993") {
		t.Fatalf("%v %v", e, err)
	}
	emit(c, 3, "{} {}")
	if _, err := c.Next(t.Context()); err == nil {
		t.Fatal("accepted trailing callback data")
	}
	for range maxEvents + 1 {
		emit(c, 3, "{}")
	}
	if _, err := c.Next(t.Context()); !errors.Is(err, errOverflow) {
		t.Fatal("overflow silently reported success")
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 50 {
			emit(c, 1, "{}")
		}
	})
	c.Close()
	wg.Wait()
	fresh := fakeCore(t)
	emit(c, 3, "{}")
	if len(fresh.inbox.events) != 0 {
		t.Fatal("late callback reached a new session")
	}
}

func TestAsyncControlsRequireMatchingSuccess(t *testing.T) {
	c := fakeCore(t)
	calls, reads := 0, 0
	c.api.click = func() (clickFunc, error) {
		return func(_ uintptr, x, y int32, block uint8) int32 {
			calls++
			emit(c, 2, `{"what":"Connected"}`)
			emit(c, 4, `{"async_call_id":7,"what":"Click","details":{"ret":false}}`)
			emit(c, 4, `{"async_call_id":8,"what":"Click","details":{"ret":true}}`)
			return 8
		}, nil
	}
	for _, coord := range [][2]int32{{-1, 0}, {0, -1}, {Width, 0}, {0, Height}} {
		if err := c.Click(t.Context(), coord[0], coord[1]); err == nil {
			t.Fatal(coord)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Click(ctx, 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := c.Click(t.Context(), Width-1, Height-1); err != nil || calls != 1 {
		t.Fatalf("%d %v", calls, err)
	}
	if e, err := c.Next(t.Context()); err != nil || e.Code != 2 {
		t.Fatalf("unrelated callback lost: %v %v", e, err)
	}
	c.api.capture = func() (captureFunc, error) {
		return func(_ uintptr, block uint8) int32 {
			emit(c, 4, `{"async_call_id":1,"what":"Screencap","details":{"ret":false}}`)
			return 1
		}, nil
	}
	c.api.getBGR = func() (imageFunc, error) {
		return func(uintptr, *byte, uint64) uint64 { reads++; return ^uint64(0) }, nil
	}
	if _, err := c.Screenshot(t.Context(), "bgr"); err == nil || reads != 0 {
		t.Fatal("read stale frame")
	}
	if _, err := c.CachedFrame("bgr"); err == nil || reads != 1 {
		t.Fatal("invalid AsstSize accepted")
	}
	timeout, release := context.WithTimeout(t.Context(), time.Millisecond)
	defer release()
	if err := c.waitCall(timeout, 2, "Click"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestDeviceSettingsAndExplicitConnect(t *testing.T) {
	for _, invalid := range []map[string]any{
		{"client": "../Official"}, {"touch": "bogus"}, {"capture": "screen"}, {"gpu": "1"}, {"address": "fixture\x00"},
	} {
		if _, err := parseDevice(invalid); err == nil {
			t.Fatal("invalid device accepted", invalid)
		}
	}
	adb := filepath.Join(t.TempDir(), "fake-adb")
	if err := os.WriteFile(adb, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		touch string
		gzip  bool
		want  string
	}{
		{"adb", false, "CompatMac"}, {"maatouch", true, "Compatible"}, {"MacPlayTools", true, "MacBGR"},
	} {
		c := fakeCore(t)
		d, err := parseDevice(map[string]any{
			"touch": tc.touch, "gzip": tc.gzip, "capture": "MacBGR", "adb": adb, "address": "fixture",
		})
		if err != nil {
			t.Fatal(err)
		}
		c.device = d
		attempts := 0
		wantFile := adb
		if !d.play() && strings.ContainsAny(adb, " \t()[]*?\\{}") {
			wantFile = "'" + adb + "'"
		}
		c.api.connect = func(_ uintptr, file, address, config string) uint8 {
			attempts++
			if file != wantFile || address != "fixture" || config != tc.want {
				t.Fatal(file, address, config)
			}
			return 1
		}
		if err := c.Connect(); err != nil {
			t.Fatal(err)
		}
		for _, address := range []string{"", "-bad", "a;b", "a b"} {
			c.device.address = address
			if err := c.Connect(); err == nil {
				t.Fatal("invalid address accepted", address)
			}
		}
		if attempts != 1 {
			t.Fatal("unexpected connect calls", attempts)
		}
	}
}

func TestConnectQuotesADBOnlyInShellTemplates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Android Tools (arm64)", "fake-adb")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, touch := range []string{"adb", "maatouch", "minitouch", "MaaFwAdb", "MacPlayTools"} {
		c := fakeCore(t)
		c.device = device{adb: path, touch: touch, address: "fixture"}
		want := "'" + path + "'"
		if touch == "MaaFwAdb" || touch == "MacPlayTools" {
			want = path
		}
		c.api.connect = func(_ uintptr, got, _, _ string) uint8 {
			if got != want {
				t.Fatalf("%s: got %q, want %q", touch, got, want)
			}
			return 1
		}
		if err := c.Connect(); err != nil || c.device.adb != path {
			t.Fatal(touch, c.device.adb, err)
		}
	}
}

func TestStopStillWorksAfterEventOverflow(t *testing.T) {
	c := fakeCore(t)
	active := uint8(0)
	starts, stops := 0, 0
	c.api.start = func(uintptr) uint8 { starts++; active = 1; return 1 }
	c.api.stop = func(uintptr) uint8 { stops++; active = 0; return 1 }
	c.api.running = func(uintptr) uint8 { return active }
	c.api.backToHome = func(uintptr) uint8 { return 1 }
	c.api.setParams = func() (paramsFunc, error) {
		return func(_ uintptr, id int32, p string) uint8 {
			if id != 7 || p != `{"times":1}` {
				t.Fatal(id, p)
			}
			return 1
		}, nil
	}
	if err := c.BackToHome(); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil || !c.Running() {
		t.Fatal("start failed", err)
	}
	if err := c.Click(t.Context(), 1, 1); err == nil {
		t.Fatal("tap submitted while running")
	}
	if err := c.SetParams(7, map[string]any{"times": 1}); err != nil {
		t.Fatal(err)
	}
	c.inbox.fail()
	if err := c.Start(); !errors.Is(err, errOverflow) {
		t.Fatal("submitted work after overflow")
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if starts != 1 || stops != 1 || c.Running() {
		t.Fatal(starts, stops)
	}
}

func TestCloseDoesNotSubmitASecondStopWhileNativeIsSettling(t *testing.T) {
	c := fakeCore(t)
	active := uint8(0)
	stops, destroys := 0, 0
	c.api.start = func(uintptr) uint8 { active = 1; return 1 }
	c.api.running = func(uintptr) uint8 { return active }
	c.api.stop = func(uintptr) uint8 { stops++; return 1 }
	c.api.destroy = func(uintptr) { destroys++ }
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	// Some cores keep AsstRunning true briefly after accepting AsstStop.
	if !c.Running() {
		t.Fatal("fixture should still be settling")
	}
	c.Close()
	if stops != 1 || destroys != 1 {
		t.Fatalf("stop=%d destroy=%d", stops, destroys)
	}
}

func TestFrameValidation(t *testing.T) {
	c := fakeCore(t)
	var n uint64
	c.api.getBGR = func() (imageFunc, error) {
		return func(_ uintptr, first *byte, capacity uint64) uint64 {
			if capacity != bgrLen {
				t.Fatal(capacity)
			}
			*first = 12
			return n
		}, nil
	}
	for _, size := range []uint64{0, 1, bgrLen - 1, bgrLen + 1, ^uint64(0)} {
		n = size
		if _, err := c.CachedFrame("bgr"); err == nil {
			t.Fatal("accepted invalid frame", n)
		}
	}
	n = bgrLen
	if buf, err := c.CachedFrame("bgr"); err != nil || len(buf) != bgrLen || buf[0] != 12 {
		t.Fatal(len(buf), err)
	}
	c.api.getPNG = func() (imageFunc, error) {
		return func(uintptr, *byte, uint64) uint64 { return 4 }, nil
	}
	for _, format := range []string{"png", "jpeg"} {
		if _, err := c.CachedFrame(format); err == nil {
			t.Fatal(format)
		}
	}
}

func TestBorrowedAndOwnedFrames(t *testing.T) {
	c := fakeCore(t)
	alias := *c
	c.api.capture = func() (captureFunc, error) {
		return func(uintptr, uint8) int32 {
			emit(c, 4, `{"async_call_id":1,"what":"Screencap","details":{"ret":true}}`)
			return 1
		}, nil
	}
	png := pngEnvelope(256)
	bgr := make([]byte, bgrLen)
	bgr[0] = 7
	c.api.getPNG, c.api.getBGR = frameSource(png), frameSource(bgr)
	cached, err := c.CachedFrame("png")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := c.Screenshot(t.Context(), "bgr")
	if err != nil || c.frame != nil {
		t.Fatalf("owned read created scratch storage: %v", err)
	}

	first, err := c.BorrowCachedFrame("bgr")
	if err != nil || len(first) != bgrLen || len(c.frame) != bgrLen {
		t.Fatalf("first BGR read: %d, %v", len(first), err)
	}
	first[0] = 42
	large, err := alias.BorrowScreenshot(t.Context(), "png")
	if err != nil || !slices.Equal(large, png) || cap(large) != len(png) || len(c.frame) != pngCap {
		t.Fatalf("PNG growth: %d, %v", len(large), err)
	}
	start := &large[0]
	bgr[0] = 19
	next, err := c.BorrowCachedFrame("bgr")
	if err != nil || len(next) != bgrLen || cap(next) != bgrLen || &next[0] != start || next[0] != 19 {
		t.Fatalf("BGR reuse: %d, %v", len(next), err)
	}
	c.api.getPNG = frameSource(pngEnvelope(64))
	short, err := c.BorrowCachedFrame("png")
	if err != nil || len(short) != 64 || cap(short) != 64 || &short[0] != start {
		t.Fatalf("short PNG reuse: %d, %v", len(short), err)
	}
	c.api.getPNG = frameSource([]byte("bad"))
	if stale, err := c.BorrowCachedFrame("png"); err == nil || stale != nil {
		t.Fatal("invalid PNG exposed stale pixels")
	}
	c.api.running = func(uintptr) uint8 { return 1 }
	if stale, err := c.BorrowCachedFrame("bgr"); err == nil || stale != nil {
		t.Fatal("read during active task")
	}
	c.api.running = func(uintptr) uint8 { return 0 }
	alias.Close()
	if _, err := c.BorrowCachedFrame("png"); !errors.Is(err, errClosed) || c.frame != nil {
		t.Fatal("close did not release borrowed storage", err)
	}
	if !slices.Equal(cached, png) || len(fresh) != bgrLen || fresh[0] != 7 {
		t.Fatal("caller-owned frame overwritten")
	}
}
