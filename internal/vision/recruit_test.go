package vision

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

func TestRecruitBoardAllClients(t *testing.T) {
	clients := []string{"Official", "Bilibili", "txwy", "YoStarEN", "YoStarJP", "YoStarKR"}
	for _, client := range clients {
		labels, ok := lookupRecruitLabels(client)
		if !ok {
			t.Fatalf("client %q should be supported", client)
		}

		// Title outside the header region must fail closed.
		got := classifyRecruit([]Text{
			{Value: labels.title, X: 680, Y: 138, Confidence: 1},
			{Value: labels.running, X: 300, Y: 370, Confidence: 1},
		}, labels)
		if got != ([4]string{}) {
			t.Fatalf("client %q without valid header: got %v, want empty", client, got)
		}

		got = classifyRecruit([]Text{
			{Value: labels.title, X: 120, Y: 138, Confidence: 1},
			{Value: labels.done, X: 920, Y: 590, Confidence: 1},
			{Value: labels.running, X: 300, Y: 370, Confidence: 1},
			{Value: labels.empty, X: 260, Y: 580, Confidence: 1},
			{Value: labels.running, X: 900, Y: 370, Confidence: 1},
		}, labels)
		want := [4]string{"Running", "Running", "Empty", "Done"}
		if got != want {
			t.Fatalf("client %q: got %v, want %v", client, got, want)
		}
	}

	if _, ok := lookupRecruitLabels("unsupported"); ok {
		t.Fatal("unsupported client should not have recruit labels")
	}
}

func TestRecruitUncertainAndConflictFallback(t *testing.T) {
	labels, ok := lookupRecruitLabels("YoStarEN")
	if !ok {
		t.Fatal("YoStarEN should be supported")
	}

	got := classifyRecruit([]Text{
		{Value: "RECRUIT", X: 130, Y: 130, Confidence: 1},
		// Slot 0: consistent repeated observations keep "Running".
		{Value: "Expedite", X: 300, Y: 370, Confidence: 0.8},
		{Value: " EXPEDITE ", X: 310, Y: 372, Confidence: 0.95},
		// Slot 1: low confidence and NaN must be ignored -> "".
		{Value: "Recruit Now", X: 900, Y: 370, Confidence: 0.5},
		{Value: "Recruit Now", X: 900, Y: 370, Confidence: 0.7999},
		{Value: "Recruit Now", X: 900, Y: 370, Confidence: math.NaN()},
		// Slot 2: conflicting observations -> "", even if another observation arrives later.
		{Value: "Hire", X: 300, Y: 600, Confidence: 1},
		{Value: "Recruit Now", X: 300, Y: 600, Confidence: 1},
		{Value: "Hire", X: 300, Y: 600, Confidence: 1},
		// Slot 3: valid "Empty".
		{Value: "Recruit Now", X: 920, Y: 590, Confidence: 1},
		// Above board y < 300 must be ignored.
		{Value: "Recruit Now", X: 300, Y: 210, Confidence: 1},
		// Out of bounds must be ignored.
		{Value: "Hire", X: -1, Y: 370, Confidence: 1},
		{Value: "Hire", X: 1280, Y: 370, Confidence: 1},
		{Value: "Hire", X: 900, Y: 720, Confidence: 1},
	}, labels)

	want := [4]string{"Running", "", "", "Empty"}
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestRecruitBoundaryCoordinates(t *testing.T) {
	labels, _ := lookupRecruitLabels("Official")
	got := classifyRecruit([]Text{
		{Value: "公 开 招 募", X: 50, Y: 100, Confidence: 0.8},
		// Exact split boundaries x==640 (left), y==444 (top) -> slot 0.
		{Value: "立即招募", X: 640, Y: 444, Confidence: 0.9},
		// x>640, y==444 -> slot 1.
		{Value: "开始招募", X: 640.1, Y: 444, Confidence: 0.9},
		// x==640, y>444 -> slot 2.
		{Value: "聘用候选人", X: 640, Y: 444.1, Confidence: 0.9},
		// x>640, y>444 -> slot 3.
		{Value: "立即招募", X: 640.1, Y: 444.1, Confidence: 0.9},
	}, labels)
	want := [4]string{"Running", "Empty", "Done", "Running"}
	if got != want {
		t.Fatalf("boundary mapping: got %v, want %v", got, want)
	}

	// Half-open title upper bounds (280, 200) are outside the header region.
	for _, pt := range [][2]float64{{49.9, 120}, {280, 120}, {120, 99.9}, {120, 200}} {
		got := classifyRecruit([]Text{
			{Value: "公开招募", X: pt[0], Y: pt[1], Confidence: 1},
			{Value: "立即招募", X: 300, Y: 370, Confidence: 1},
		}, labels)
		if got != ([4]string{}) {
			t.Fatalf("header at %v should be rejected, got %v", pt, got)
		}
	}
}

func TestRecruitTimeoutAndNonBlockingMutex(t *testing.T) {
	if recruitTimeout != time.Second {
		t.Fatalf("recruitTimeout = %v, want 1s", recruitTimeout)
	}

	orig := recruitRecognize
	t.Cleanup(func() { recruitRecognize = orig })

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	recruitRecognize = func(ctx context.Context, png []byte, language string) ([]Text, error) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
			return []Text{
				{Value: "RECRUIT", X: 120, Y: 130, Confidence: 1},
				{Value: "Expedite", X: 300, Y: 370, Confidence: 1},
			}, nil
		}
		return []Text{
			{Value: "RECRUIT", X: 120, Y: 130, Confidence: 1},
			{Value: "Hire", X: 300, Y: 370, Confidence: 1},
		}, nil
	}

	t0 := time.Now()
	got := Recruit(context.Background(), []byte("fake-png"), "YoStarEN")
	elapsed := time.Since(t0)
	if got != ([4]string{}) {
		t.Fatalf("timed-out Recruit got %v, want empty", got)
	}
	if elapsed < 900*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("Recruit timeout took %v, expected ~1s", elapsed)
	}
	<-started

	// Overlapping call while first recognition is still running must return
	// immediately without starting a second concurrent OCR call.
	t1 := time.Now()
	gotBusy := Recruit(context.Background(), []byte("fake-png"), "YoStarEN")
	if gotBusy != ([4]string{}) {
		t.Fatalf("busy Recruit got %v, want empty", gotBusy)
	}
	if time.Since(t1) > 100*time.Millisecond {
		t.Fatalf("busy Recruit blocked for %v", time.Since(t1))
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 OCR call while busy, got %d", calls.Load())
	}

	// Unblock first call and wait for the lock to be released cleanly.
	close(release)
	deadline := time.Now().Add(time.Second)
	for {
		gotAfter := Recruit(context.Background(), []byte("fake-png"), "YoStarEN")
		if gotAfter == ([4]string{"Done", "", "", ""}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Recruit after release did not recover, last got %v", gotAfter)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRecruitContextAndErrors(t *testing.T) {
	orig := recruitRecognize
	t.Cleanup(func() { recruitRecognize = orig })

	var calls atomic.Int32
	recruitRecognize = func(ctx context.Context, png []byte, language string) ([]Text, error) {
		calls.Add(1)
		return nil, errors.New("boom")
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := Recruit(canceled, []byte("fake"), "Official"); got != ([4]string{}) {
		t.Fatalf("canceled Recruit got %v, want empty", got)
	}
	if got := Recruit(context.Background(), nil, "Official"); got != ([4]string{}) {
		t.Fatalf("empty png Recruit got %v, want empty", got)
	}
	if got := Recruit(context.Background(), []byte("fake"), "UnknownClient"); got != ([4]string{}) {
		t.Fatalf("unknown client Recruit got %v, want empty", got)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 OCR calls for fast-rejected inputs, got %d", calls.Load())
	}

	// Nil context and error from recognize should fail closed cleanly.
	if got := Recruit(nil, []byte("fake"), "Official"); got != ([4]string{}) {
		t.Fatalf("error Recruit got %v, want empty", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 OCR call, got %d", calls.Load())
	}
}

func TestRecognizeContextAndEmptyValidation(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Recognize(canceled, []byte("fake"), "en-US"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Recognize err = %v, want context.Canceled", err)
	}

	_, err := Recognize(context.Background(), nil, "en-US")
	if err == nil {
		t.Fatal("Recognize with empty png should return an error")
	}
	if !platformSupported && !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported platform err = %v, want ErrUnsupported", err)
	}
}
