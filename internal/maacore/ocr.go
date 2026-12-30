package maacore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strconv"
)

type ocrFunc = func(string, uintptr, uintptr) uint8
type frameOCRFunc = func(uintptr, *byte, uint64, string, uintptr, uintptr) uint8

var errIncompleteLine = errors.New("单行文字识别结果不完整")

// LineFrame lends a tightly packed RGB canvas to the synchronous extension.
// Older cores request the PNG lazily. A nil PNG prohibits a speculative
// file-based pass. Neither representation is retained.
type LineFrame struct {
	RGB []byte
	PNG func() ([]byte, error)
}

// OCRText uses MaaCore's 1280x720 logical coordinates.
type OCRText struct {
	Value      string  `json:"text"`
	Confidence float64 `json:"score"`
	Rect       [4]int  `json:"rect"`
}

type ocrCase struct {
	ID     string `json:"id"`
	Path   string `json:"image,omitempty"`
	Format string `json:"format,omitempty"`
	ROI    [4]int `json:"roi"`
	Line   bool   `json:"without_det,omitempty"`
}

func frameCase() ocrCase {
	return ocrCase{ID: "frame", ROI: [4]int{0, 0, Width, Height}}
}

// EvalOCR reads a supplied PNG. The synchronous extension can reuse loaded
// models. Older cores and failed in-memory calls use AsstEvalOcr.
func (c *Core) EvalOCR(ctx context.Context, png []byte) ([]OCRText, error) {
	return c.evalOCR(ctx, []ocrCase{frameCase()}, func(bool) (string, []byte, error) {
		return "png", png, nil
	})
}

// EvalCachedOCR consumes the previous capture without taking a new screenshot.
func (c *Core) EvalCachedOCR(ctx context.Context) ([]OCRText, error) {
	return c.evalOCR(ctx, []ocrCase{frameCase()}, func(memory bool) (string, []byte, error) {
		format := "png"
		if memory {
			format = "bgr"
		}
		image, err := c.BorrowCachedFrame(format)
		return format, image, err
	})
}

// EvalOCRLines skips detection only for caller-supplied single-line regions.
// The caller must validate the decoded text before trusting any row.
func (c *Core) EvalOCRLines(ctx context.Context, frame LineFrame, regions [][4]int) ([]OCRText, error) {
	if len(regions) == 0 || len(regions) >= maxEvents {
		return nil, errors.New("识别区域数量无效")
	}
	cases := make([]ocrCase, len(regions))
	for i, r := range regions {
		if r[0] < 0 || r[1] < 0 || r[2] <= 0 || r[3] <= 0 || r[2] > Width || r[3] > Height || r[0] > Width-r[2] || r[1] > Height-r[3] {
			return nil, errors.New("文字识别区域越界")
		}
		cases[i] = ocrCase{ID: strconv.Itoa(i), ROI: r, Line: true}
	}
	return c.evalOCR(ctx, cases, func(memory bool) (string, []byte, error) {
		if memory && len(frame.RGB) == bgrLen {
			return "rgb", frame.RGB, nil
		}
		if frame.PNG == nil {
			return "", nil, errors.New("本页只允许在内存中试读倒计时")
		}
		png, err := frame.PNG()
		return "png", png, err
	})
}

type ocrSource func(memory bool) (format string, data []byte, err error)

func (c *Core) evalOCR(ctx context.Context, cases []ocrCase, source ocrSource) ([]OCRText, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.checkIdle(); err != nil {
		return nil, err
	}
	if c.api.frameOCR != nil {
		if fn, err := c.api.frameOCR(); err == nil {
			words, err := c.memoryOCR(ctx, fn, source, cases)
			// A valid blank observation needs a full scan, not another
			// speculative pass through the same single-line model.
			if err == nil || errors.Is(err, errIncompleteLine) || ctx.Err() != nil {
				return words, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fn, err := c.api.evalOCR()
	if err != nil {
		return nil, err
	}
	_, png, err := source(false)
	if err != nil {
		return nil, err
	}
	// The original ABI accepts paths only. Share one private PNG and one
	// model load across every row, and delete the image on every return.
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
	for i := range cases {
		cases[i].Path = f.Name()
	}
	request, err := json.Marshal(map[string]any{"resource_dir": c.resource, "global_client": c.device.client, "cases": cases})
	if err != nil {
		return nil, err
	}
	return c.callOCR(ctx, cases, func(callback, token uintptr) uint8 {
		return fn(string(request), callback, token)
	})
}

func (c *Core) memoryOCR(ctx context.Context, fn frameOCRFunc, source ocrSource, cases []ocrCase) ([]OCRText, error) {
	format, data, err := source(true)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("没有可识别的画面")
	}
	var results []OCRText
	for _, item := range cases {
		item.Format = format
		options, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		words, err := c.callOCR(ctx, []ocrCase{item}, func(callback, token uintptr) uint8 {
			return fn(c.handle, &data[0], uint64(len(data)), string(options), callback, token)
		})
		runtime.KeepAlive(data)
		if err != nil {
			return nil, err
		}
		results = append(results, words...)
	}
	return results, nil
}

// Both ABIs are synchronous. Keep this call's events separate from task
// callbacks. Reject duplicate, missing or out-of-order records.
func (c *Core) callOCR(ctx context.Context, cases []ocrCase, invoke func(uintptr, uintptr) uint8) ([]OCRText, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q, token := registerInbox()
	defer sinks.Delete(token)
	ok := invoke(c.api.callback, token)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ok == 0 || q.overflowed() {
		return nil, errors.New("核心离线 OCR 执行失败")
	}
	var words []OCRText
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
		if e.code != 20003 || json.Unmarshal(e.data, &item) != nil || item.What != "OcrEvalItem" {
			continue
		}
		d := item.Details
		if len(cases) == 0 || d.ID != cases[0].ID || !d.OK {
			return nil, errors.New("核心返回的 OCR 结果无效")
		}
		if cases[0].Line && (len(d.Results) != 1 || d.Results[0].Rect != cases[0].ROI) {
			return nil, errIncompleteLine
		}
		cases = cases[1:]
		words = append(words, d.Results...)
	}
	if len(cases) != 0 {
		return nil, errors.New("核心未返回有效 OCR 结果")
	}
	return words, nil
}
