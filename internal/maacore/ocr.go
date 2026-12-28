package maacore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
)

type ocrFunc = func(string, uintptr, uintptr) uint8

// OCRText uses MaaCore's 1280x720 logical coordinates.
type OCRText struct {
	Value      string  `json:"text"`
	Confidence float64 `json:"score"`
	Rect       [4]int  `json:"rect"`
}

// EvalOCR runs the optional synchronous AsstEvalOcr ABI on one cached frame.
// It accepts a path only. Keep the transient image private to this worker and
// use a separate callback cookie to avoid draining any pending task events.
func (c *Core) EvalOCR(ctx context.Context, png []byte) ([]OCRText, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.checkIdle(); err != nil {
		return nil, err
	}
	fn, err := c.api.evalOCR()
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(c.home, ".ocr-*.png")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(png)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	request, err := json.Marshal(map[string]any{"resource_dir": c.resource, "global_client": c.device.client,
		"cases": []any{map[string]any{"image": f.Name(), "id": "frame", "roi": [4]int{0, 0, Width, Height}}}})
	if err != nil {
		return nil, err
	}
	q, token := registerInbox()
	defer sinks.Delete(token)
	ok := fn(string(request), c.api.callback, token)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ok == 0 || q.overflowed() {
		return nil, errors.New("核心离线 OCR 执行失败")
	}
	for len(q.events) > 0 {
		e := <-q.events
		var item struct {
			What    string
			Details struct {
				ID      string
				OK      bool
				Results []OCRText
			}
		}
		if e.code == 20003 && json.Unmarshal(e.data, &item) == nil && item.What == "OcrEvalItem" && item.Details.ID == "frame" && item.Details.OK {
			return item.Details.Results, nil
		}
	}
	return nil, errors.New("核心未返回有效 OCR 结果")
}
