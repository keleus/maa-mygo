package vision

import (
	"bytes"
	"context"
	"errors"
)

// ErrUnsupported is returned when Apple Vision is unavailable on the current
// target platform.
var ErrUnsupported = errors.New("vision: 仅支持 macOS arm64")

// Text represents one recognized text observation with its center projected
// onto a 1280x720 top-left-origin coordinate space.
type Text struct {
	Value      string
	X, Y       float64
	Confidence float64
}

// Recognize runs Apple Vision text recognition on an encoded image (such as
// PNG) using the requested BCP-47 language tag (for example "en-US", "zh-Hans",
// "zh-Hant", "ja-JP", or "ko-KR").
func Recognize(ctx context.Context, png []byte, language string) ([]Text, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !platformSupported {
		return nil, ErrUnsupported
	}
	if len(png) == 0 {
		return nil, errors.New("vision: 图片数据为空")
	}
	if ctx.Done() == nil {
		return recognizeSync(ctx, png, language)
	}

	// Clone the input slice before handing it to a background goroutine so a
	// caller reusing the buffer after context cancellation cannot race with
	// NSData construction.
	data := bytes.Clone(png)
	type result struct {
		texts []Text
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		texts, err := recognizeSync(ctx, data, language)
		ch <- result{texts: texts, err: err}
	}()

	select {
	case res := <-ch:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return res.texts, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
