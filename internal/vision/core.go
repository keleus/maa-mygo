package vision

import (
	"context"
	"errors"

	"github.com/keleus/maa-mygo/internal/maacore"
)

type Evaluator interface {
	// The image may be a borrowed worker frame. Do not retain it after return.
	EvalOCR(context.Context, []byte) ([]maacore.OCRText, error)
}

type LineEvaluator interface {
	EvalOCRLines(context.Context, maacore.LineFrame, [][4]int) ([]maacore.OCRText, error)
}

// CoreLines requires exactly one correctly positioned result per supplied box.
func CoreLines(ctx context.Context, core LineEvaluator, frame maacore.LineFrame, boxes [][4]int) ([]Text, error) {
	read, err := core.EvalOCRLines(ctx, frame, boxes)
	if err != nil {
		return nil, err
	}
	if len(read) != len(boxes) {
		return nil, errors.New("单行文字识别数量不符")
	}
	for i := range read {
		if read[i].Rect != boxes[i] {
			return nil, errors.New("单行文字识别位置不符")
		}
	}
	return coreWords(read), nil
}

func CoreText(ctx context.Context, core Evaluator, png []byte) ([]Text, error) {
	if core == nil {
		return nil, errors.New("当前核心不支持单帧识别")
	}
	observations, err := core.EvalOCR(ctx, png)
	if err != nil {
		return nil, err
	}
	return coreWords(observations), nil
}

func coreWords(observations []maacore.OCRText) []Text {
	words := make([]Text, 0, len(observations))
	for _, o := range observations {
		r := o.Rect
		if r[0] < 0 || r[1] < 0 || r[2] <= 0 || r[3] <= 0 || r[2] > 1280 || r[3] > 720 ||
			r[0] > 1280-r[2] || r[1] > 720-r[3] || !(o.Confidence >= 0 && o.Confidence <= 1) {
			continue
		}
		words = append(words, Text{o.Value, float64(r[0]) + float64(r[2])/2, float64(r[1]) + float64(r[3])/2, o.Confidence})
	}
	return words
}

// CachedRecruit uses the core's in-memory path when available. Adapters
// implementing only the original Evaluator can still lend a cached PNG.
func CachedRecruit(ctx context.Context, source interface {
	BorrowCachedFrame(string) ([]byte, error)
}, client string) [4]string {
	labels, ok := lookupRecruitLabels(client)
	if !ok || ctx.Err() != nil || source == nil {
		return [4]string{}
	}
	if core, ok := source.(interface {
		EvalCachedOCR(context.Context) ([]maacore.OCRText, error)
	}); ok {
		observations, err := core.EvalCachedOCR(ctx)
		if err != nil || ctx.Err() != nil {
			return [4]string{}
		}
		return classifyRecruit(coreWords(observations), labels)
	}
	png, err := source.BorrowCachedFrame("png")
	if err != nil {
		return [4]string{}
	}
	ocr, _ := source.(Evaluator)
	return CoreRecruit(ctx, ocr, png, client)
}

// CoreRecruit returns only unambiguous slots. The caller submits MaaCore Custom
// tasks for missing entries, including when an older core has no AsstEvalOcr.
func CoreRecruit(ctx context.Context, core Evaluator, png []byte, client string) [4]string {
	labels, ok := lookupRecruitLabels(client)
	if !ok {
		return [4]string{}
	}
	words, err := CoreText(ctx, core, png)
	if err != nil {
		return [4]string{}
	}
	return classifyRecruit(words, labels)
}
