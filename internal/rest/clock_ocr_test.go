package rest

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/vision"
)

type readLines func(context.Context, maacore.LineFrame, [][4]int) ([]maacore.OCRText, error)

func (f readLines) EvalOCRLines(ctx context.Context, frame maacore.LineFrame, boxes [][4]int) ([]maacore.OCRText, error) {
	return f(ctx, frame, boxes)
}

func TestFastClockCannotAuthorizeRotationDuringScan(t *testing.T) {
	layer := t.TempDir()
	stageSyntheticTemplates(t, layer, "")
	tmpls, err := loadTemplates([]string{layer}, "Official")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	detail := solidRGB(frameWidth, frameHeight, 30, 30, 30)
	for _, y := range []int{192, 332, 472, 457, 596} {
		detail.replace(solidRGB(2, 10, 232, 232, 232), 1110, y)
	}
	task := model.NewTask("Infrast")
	task.Params["smart_rest"] = true
	for _, revisit := range []bool{false, true} {
		device := makeOneRoomDevice(tmpls, false)
		device.frames[2], device.frames[3] = toBGR(detail), toBGR(detail)
		o := fastOps(start, false) // The full scan sees at least 15 minutes left.
		o.now = func() time.Time {
			if device.frameIdx == len(device.frames) {
				return start.Add(2 * time.Second) // operator list read after the short clock expires
			}
			return start
		}
		var calls int
		o.lines = readLines(func(_ context.Context, _ maacore.LineFrame, boxes [][4]int) ([]maacore.OCRText, error) {
			calls++
			words := make([]maacore.OCRText, len(boxes))
			for i, r := range boxes {
				words[i] = maacore.OCRText{Value: "00:00:01", Confidence: 1, Rect: r}
			}
			return words, nil
		})
		p, err := inspect(t.Context(), []string{layer}, "Official", task, 1, revisit, nil, device, nil, o)
		wantCalls, want := 2, start.Add(time.Second)
		if revisit {
			wantCalls, want = 0, start.Add(15*time.Minute)
		}
		if err != nil || p == nil || !p.At.Equal(want) || calls != wantCalls || device.rotateCalls != 0 {
			t.Fatalf("revisit=%t plan=%+v lines=%d rotations=%d err=%v", revisit, p, calls, device.rotateCalls, err)
		}
	}
}

func TestClockFastPathAndReadiness(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	for _, tc := range []string{"top", "bottom", "uncertain", "zero", "invalid", "missing", "NaN", "misplaced", "failed", "cancel", "full bar", "blank", "faint", "dim"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			frame := solidRGB(frameWidth, frameHeight, 30, 30, 30)
			bottom := tc != "top"
			for _, y := range []int{192, 332, 472, 457, 596} {
				if y == 596 && tc == "blank" {
					continue
				}
				level := byte(232)
				if y == 596 && tc == "faint" {
					level = 35
				}
				if y == 596 && tc == "dim" {
					level = 140
				}
				frame.replace(solidRGB(2, 10, level, level, level), 1110, y)
			}
			if tc == "full bar" {
				paintFullMoodBar(frame, 410)
			}
			var lines, full int
			cfg := ops{
				lines: readLines(func(_ context.Context, input maacore.LineFrame, boxes [][4]int) ([]maacore.OCRText, error) {
					lines++
					want := [][4]int{{400, 112, 480, 136}, {400, 472, 480, 136}}
					if !bottom {
						want = [][4]int{{400, 52, 480, 136}, {400, 292, 480, 136}, {400, 532, 480, 136}}
					}
					if !slices.Equal(boxes, want) || len(input.RGB) != frameWidth*frameHeight*3 || (input.PNG == nil) != (tc == "dim") {
						t.Fatal(boxes)
					}
					var items []maacore.OCRText
					for _, r := range boxes {
						items = append(items, maacore.OCRText{Value: "01:23:45", Confidence: .99, Rect: r})
					}
					switch tc {
					case "uncertain":
						items[1].Confidence = .98999
					case "zero":
						items[1].Value = "00:00:00"
					case "invalid":
						items[1].Value = "67:02:15"
					case "missing":
						items = items[:1]
					case "NaN":
						items[1].Confidence = math.NaN()
					case "misplaced":
						items[1].Rect = boxes[0]
					case "failed":
						return nil, errors.New("unsupported")
					case "cancel":
						cancel()
					}
					return items, nil
				}),
				recognize: func(_ context.Context, png []byte, lang string) ([]vision.Text, error) {
					full++
					if lang != "en-US" || len(png) == 0 {
						t.Fatal(lang)
					}
					return []vision.Text{{Value: "00:12:34", Confidence: .9, Y: 540}}, nil
				},
			}
			got, err := scanBeds(ctx, frame, bottom, now, cfg)
			switch tc {
			case "top", "bottom", "dim":
				if err != nil || lines != 1 || full != 0 || len(got) != map[bool]int{true: 2, false: 3}[bottom] {
					t.Fatal(got, err, lines, full)
				}
				for _, ts := range got {
					if ts.Sub(now) != 5025*time.Second {
						t.Fatal(got)
					}
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) || full != 0 {
					t.Fatal(err, full)
				}
			case "full bar":
				if err != nil || lines != 0 || full != 1 || len(got) != 2 || !got[0].Equal(now) || got[1].Sub(now) != 754*time.Second {
					t.Fatal(got, err, lines, full)
				}
			case "blank", "faint":
				if err == nil || lines != 0 || full != 1 {
					t.Fatal("unexpected shortcut", got, err, lines, full)
				}
			default:
				if err == nil || lines != 1 || full != 1 {
					t.Fatal("unverified bed", got, err, lines, full)
				}
			}
		})
	}
}
