package maacore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func TestEvalOCRIsPrivateAndSeparate(t *testing.T) {
	home := t.TempDir()
	q, cookie := registerInbox()
	defer sinks.Delete(cookie)
	a := &api{running: func(uintptr) uint8 { return 0 }}
	c := &Core{&instance{api: a, home: home, resource: home, device: device{client: "YoStarKR"}, handle: 1, inbox: q, token: cookie}}
	var path string
	a.evalOCR = func() (ocrFunc, error) {
		return func(request string, cb, token uintptr) uint8 {
			var req struct {
				Client string `json:"global_client"`
				Cases  []struct{ Image string }
			}
			if err := json.Unmarshal([]byte(request), &req); err != nil || req.Client != "YoStarKR" || len(req.Cases) != 1 || token == cookie {
				t.Fatal(request)
			}
			path = req.Cases[0].Image
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "pixels" {
				t.Fatal(err)
			}
			b := []byte(`{"what":"OcrEvalItem","details":{"id":"frame","ok":true,"results":[{"text":"开始招募","rect":[1,2,30,40],"score":0.99}]}}` + "\x00")
			receive(20003, &b[0], token)
			return 1
		}, nil
	}
	words, err := c.EvalOCR(t.Context(), []byte("pixels"))
	if err != nil || len(words) != 1 || words[0].Rect[2] != 30 || words[0].Value != "开始招募" || len(q.events) != 0 {
		t.Fatal(words, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("image retained")
	}
	a.evalOCR = func() (ocrFunc, error) { return nil, errors.New("missing") }
	if _, err := c.EvalOCR(t.Context(), nil); err == nil {
		t.Fatal("missing symbol")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.EvalOCR(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func sendOCRItem(token uintptr) {
	payload := []byte(`{"what":"OcrEvalItem","details":{"id":"frame","ok":true,"results":[{"text":"公开招募","rect":[80,100,50,60],"score":1}]}}` + "\x00")
	receive(20003, &payload[0], token)
}

func TestInMemoryOCRUsesBorrowedPixelsAndIsolatedCallback(t *testing.T) {
	c := fakeCore(t)
	c.home = t.TempDir()
	png := pngEnvelope(128)
	bgr := make([]byte, bgrLen)
	bgr[0] = 71
	c.api.getBGR = frameSource(bgr)
	c.api.callback = 9
	emit(c, 3, "{}")
	for _, format := range []string{"png", "bgr"} {
		c.api.frameOCR = func() (frameOCRFunc, error) {
			return func(handle uintptr, data *byte, size uint64, req string, callback, token uintptr) uint8 {
				var options struct {
					Format string
					ROI    [4]int
				}
				if json.Unmarshal([]byte(req), &options) != nil || options.Format != format ||
					options.ROI != [4]int{0, 0, Width, Height} || handle != c.handle || callback != 9 || token == c.token {
					t.Fatal(req, handle, callback, token)
				}
				if format == "png" && (data != &png[0] || size != uint64(len(png))) {
					t.Fatal("PNG was copied")
				}
				if format == "bgr" && (data != &c.frame[0] || *data != 71 || size != bgrLen) {
					t.Fatal("BGR was not borrowed")
				}
				sendOCRItem(token)
				return 1
			}, nil
		}
		var words []OCRText
		var err error
		if format == "bgr" {
			words, err = c.EvalCachedOCR(t.Context())
		} else {
			words, err = c.EvalOCR(t.Context(), png)
		}
		if err != nil || len(words) != 1 || words[0].Value != "公开招募" || len(c.inbox.events) != 1 {
			t.Fatal(words, err)
		}
	}
	if files, err := os.ReadDir(c.home); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestCachedOCRCompatibilityAndCancellation(t *testing.T) {
	c := fakeCore(t)
	c.home, c.resource = t.TempDir(), t.TempDir()
	c.api.getPNG = frameSource(pngEnvelope(128))
	c.api.getBGR = frameSource(make([]byte, bgrLen))
	var calls int
	c.api.evalOCR = func() (ocrFunc, error) {
		return func(_ string, _, token uintptr) uint8 {
			calls++
			sendOCRItem(token)
			return 1
		}, nil
	}
	for _, native := range []func() (frameOCRFunc, error){
		func() (frameOCRFunc, error) { return nil, errors.New("old core") },
		func() (frameOCRFunc, error) {
			return func(uintptr, *byte, uint64, string, uintptr, uintptr) uint8 { return 0 }, nil
		},
	} {
		c.api.frameOCR = native
		if words, err := c.EvalCachedOCR(t.Context()); err != nil || len(words) != 1 {
			t.Fatal(words, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.api.frameOCR = func() (frameOCRFunc, error) {
		return func(uintptr, *byte, uint64, string, uintptr, uintptr) uint8 {
			cancel()
			return 0
		}, nil
	}
	if _, err := c.EvalCachedOCR(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.api.running = func(uintptr) uint8 { return 1 }
	c.api.stop = func(uintptr) uint8 { return 1 }
	if _, err := c.EvalCachedOCR(t.Context()); err == nil || calls != 2 {
		t.Fatal("ran through cancellation or a busy queue", err, calls)
	}
}

func TestLineOCRBatchAndValidation(t *testing.T) {
	c := fakeCore(t)
	c.home = t.TempDir()
	regions := [][4]int{{400, 112, 480, 136}, {400, 472, 480, 136}}
	var path string
	var invalid string
	var calls int
	c.api.evalOCR = func() (ocrFunc, error) {
		return func(request string, cb, token uintptr) uint8 {
			calls++
			var req struct{ Cases []ocrCase }
			if err := json.Unmarshal([]byte(request), &req); err != nil || len(req.Cases) != 2 {
				t.Fatal(request)
			}
			path = req.Cases[0].Path
			for i, item := range req.Cases {
				if item.Path != path || !item.Line || item.ROI != regions[i] || item.Format != "" {
					t.Fatal(item)
				}
				if i == 1 {
					switch invalid {
					case "missing":
						return 1
					case "duplicate":
						item.ID = "0"
					case "misplaced":
						item.ROI = regions[0]
					}
				}
				b, _ := json.Marshal(map[string]any{"what": "OcrEvalItem", "details": map[string]any{
					"ok": true, "id": item.ID, "results": []OCRText{{Value: "00:08:26", Confidence: 1, Rect: item.ROI}},
				}})
				b = append(b, 0)
				receive(20003, &b[0], token)
			}
			return 1
		}, nil
	}
	frame := LineFrame{PNG: func() ([]byte, error) { return pngEnvelope(100), nil }}
	got, err := c.EvalOCRLines(t.Context(), frame, regions)
	if err != nil || len(got) != 2 || got[1].Rect != regions[1] || calls != 1 {
		t.Fatal(got, err, calls)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("retained shared PNG")
	}
	for _, invalid = range []string{"missing", "duplicate", "misplaced"} {
		if _, err := c.EvalOCRLines(t.Context(), frame, regions); err == nil {
			t.Fatal("accepted", invalid)
		}
	}
	for _, bad := range [][][4]int{nil, {{-1, 0, 2, 3}}, {{0, 0, 0, 5}}, {{1250, 0, 32, 60}}, {{0, 600, 1, 121}}, {{0, 0, int(^uint(0) >> 1), 1}}} {
		if _, err := c.EvalOCRLines(t.Context(), LineFrame{}, bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	if calls != 4 {
		t.Fatal("sent invalid request to core")
	}
	if _, err := c.EvalOCRLines(t.Context(), LineFrame{RGB: make([]byte, bgrLen)}, regions); err == nil || calls != 4 {
		t.Fatal("memory-only frame used the file API")
	}
}

func TestLineOCRUsesRGBWithoutEncodingAndDoesNotRetryBlanks(t *testing.T) {
	c := fakeCore(t)
	frame := LineFrame{
		RGB: make([]byte, bgrLen),
		PNG: func() ([]byte, error) { t.Fatal("unexpected PNG encoding"); return nil, nil },
	}
	c.api.evalOCR = func() (ocrFunc, error) { t.Fatal("retried a blank as a line"); return nil, nil }
	boxes := [][4]int{{400, 112, 480, 136}, {400, 472, 480, 136}}
	var calls int
	var blank bool
	c.api.frameOCR = func() (frameOCRFunc, error) {
		return func(handle uintptr, data *byte, size uint64, req string, callback, token uintptr) uint8 {
			var item ocrCase
			if json.Unmarshal([]byte(req), &item) != nil || !item.Line || item.Format != "rgb" ||
				item.ROI != boxes[calls] || size != bgrLen || data != &frame.RGB[0] {
				t.Fatal(req, size)
			}
			calls++
			words := []OCRText{}
			if !blank {
				words = append(words, OCRText{Value: "02:25:25", Confidence: 1, Rect: item.ROI})
			}
			payload, _ := json.Marshal(map[string]any{"what": "OcrEvalItem", "details": map[string]any{
				"id": item.ID, "ok": true, "results": words,
			}})
			receive(20003, &append(payload, 0)[0], token)
			return 1
		}, nil
	}
	if words, err := c.EvalOCRLines(t.Context(), frame, boxes); err != nil || len(words) != 2 || calls != 2 {
		t.Fatal(words, err, calls)
	}
	blank, calls = true, 0
	if _, err := c.EvalOCRLines(t.Context(), frame, boxes); !errors.Is(err, errIncompleteLine) || calls != 1 {
		t.Fatal(err, calls)
	}
}
