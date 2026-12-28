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

func CoreText(ctx context.Context, core Evaluator, png []byte) ([]Text, error) {
	if core == nil {
		return nil, errors.New("当前核心不支持单帧识别")
	}
	observations, err := core.EvalOCR(ctx, png)
	if err != nil {
		return nil, err
	}
	words := make([]Text, 0, len(observations))
	for _, o := range observations {
		r := o.Rect
		if r[0] < 0 || r[1] < 0 || r[2] <= 0 || r[3] <= 0 || r[2] > 1280 || r[3] > 720 || r[0] > 1280-r[2] || r[1] > 720-r[3] || o.Confidence > 1 {
			continue
		}
		words = append(words, Text{o.Value, float64(r[0]) + float64(r[2])/2, float64(r[1]) + float64(r[3])/2, o.Confidence})
	}
	return words, nil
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
