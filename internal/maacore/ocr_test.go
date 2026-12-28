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
