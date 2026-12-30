package vision

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/keleus/maa-mygo/internal/maacore"
)

type cachedBoard struct {
	read func() ([]maacore.OCRText, error)
}

func (b cachedBoard) EvalCachedOCR(context.Context) ([]maacore.OCRText, error) {
	return b.read()
}

func (cachedBoard) BorrowCachedFrame(string) ([]byte, error) {
	panic("cache-aware OCR should own the only frame read")
}

func TestCachedRecruitPreservesUncertainSlots(t *testing.T) {
	for _, client := range []string{"Official", "Bilibili", "txwy", "YoStarEN", "YoStarJP", "YoStarKR"} {
		labels, _ := lookupRecruitLabels(client)
		board := cachedBoard{read: func() ([]maacore.OCRText, error) {
			return []maacore.OCRText{
				{Value: labels.title, Rect: [4]int{85, 105, 60, 50}, Confidence: 1},
				{Value: labels.empty, Rect: [4]int{200, 350, 40, 30}, Confidence: .99},
				{Value: labels.done, Rect: [4]int{850, 350, 40, 30}, Confidence: .9},
				{Value: labels.empty, Rect: [4]int{850, 350, 40, 30}, Confidence: .9},
				{Value: labels.running, Rect: [4]int{200, 500, 40, 30}, Confidence: math.NaN()},
				{Value: labels.running, Rect: [4]int{850, 500, 40, 30}, Confidence: .99},
			}, nil
		}}
		if got := CachedRecruit(t.Context(), board, client); got != [4]string{"Empty", "", "", "Running"} {
			t.Fatalf("%s: %v", client, got)
		}
	}
}

func TestCachedRecruitUnsupportedCancelledAndFailed(t *testing.T) {
	var calls int
	board := cachedBoard{read: func() ([]maacore.OCRText, error) {
		calls++
		return nil, errors.New("unsupported OCR")
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if CachedRecruit(t.Context(), board, "unknown") != [4]string{} ||
		CachedRecruit(ctx, board, "Official") != [4]string{} || calls != 0 {
		t.Fatal("unexpected OCR call", calls)
	}
	if CachedRecruit(t.Context(), board, "Official") != [4]string{} || calls != 1 {
		t.Fatal("unexpected fallback", calls)
	}
}
