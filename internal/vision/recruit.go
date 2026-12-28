package vision

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"time"
	"unicode"
)

const recruitTimeout = time.Second

type recruitLabels struct {
	language string
	title    string
	running  string
	empty    string
	done     string
}

func lookupRecruitLabels(client string) (recruitLabels, bool) {
	switch client {
	case "Official", "Bilibili":
		return recruitLabels{
			language: "zh-Hans",
			title:    "公开招募",
			running:  "立即招募",
			empty:    "开始招募",
			done:     "聘用候选人",
		}, true
	case "txwy":
		return recruitLabels{
			language: "zh-Hant",
			title:    "公開招募",
			running:  "立即招募",
			empty:    "開始招募",
			done:     "聘用候選人",
		}, true
	case "YoStarEN":
		return recruitLabels{
			language: "en-US",
			title:    "recruit",
			running:  "expedite",
			empty:    "recruitnow",
			done:     "hire",
		}, true
	case "YoStarJP":
		return recruitLabels{
			language: "ja-JP",
			title:    "公開求人",
			running:  "緊急招集",
			empty:    "求人開始",
			done:     "候補者採用",
		}, true
	case "YoStarKR":
		return recruitLabels{
			language: "ko-KR",
			title:    "공개모집",
			running:  "즉시모집",
			empty:    "모집개시",
			done:     "채용하기",
		}, true
	default:
		return recruitLabels{}, false
	}
}

type slotState uint8

const (
	slotUnseen slotState = iota
	slotRunning
	slotEmpty
	slotDone
	slotLocked
	slotConflict
)

type recruitBoard struct {
	title bool
	slots [4]slotState
}

func normalizeRecruitText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (b *recruitBoard) observe(labels recruitLabels, t Text) {
	if !(t.Confidence >= 0.8) {
		return
	}
	text := normalizeRecruitText(t.Value)
	if t.X >= 50 && t.X < 280 && t.Y >= 100 && t.Y < 200 {
		if text == labels.title {
			b.title = true
		}
		return
	}
	if !(t.Y >= 300 && t.Y < 720) || !(t.X >= 0 && t.X < 1280) {
		return
	}

	var state slotState
	switch text {
	case labels.running:
		state = slotRunning
	case labels.empty:
		state = slotEmpty
	case labels.done:
		state = slotDone
	case "办公室", "辦公室", "office", "事務室", "사무실":
		state = slotLocked
	default:
		return
	}

	index := 0
	if t.X > 640 {
		index++
	}
	if t.Y > 444 {
		index += 2
	}
	switch b.slots[index] {
	case slotUnseen:
		b.slots[index] = state
	case state:
		// Consistent repeated observation keeps the slot state.
	default:
		b.slots[index] = slotConflict
	}
}

func (b recruitBoard) finish() [4]string {
	var out [4]string
	if !b.title {
		return out
	}
	for i, s := range b.slots {
		switch s {
		case slotRunning:
			out[i] = "Running"
		case slotEmpty:
			out[i] = "Empty"
		case slotDone:
			out[i] = "Done"
		case slotLocked:
			out[i] = "Locked"
		}
	}
	return out
}

func classifyRecruit(texts []Text, labels recruitLabels) [4]string {
	var board recruitBoard
	for _, t := range texts {
		board.observe(labels, t)
	}
	return board.finish()
}

// Vision can spend several seconds initializing a language on first use.
// Serialize recruit OCR with a non-blocking mutex so timed-out calls never
// pile up and late results never affect another board.
var (
	recruitMu        sync.Mutex
	recruitRecognize = recognizeSync
)

// Recruit reads the four recruit slot buttons from a 1280x720 screenshot.
// Each entry is "Running", "Empty", "Done", or "" when uncertain, unsupported,
// busy, or timed out after one second.
func Recruit(ctx context.Context, png []byte, client string) [4]string {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || len(png) == 0 {
		return [4]string{}
	}
	labels, ok := lookupRecruitLabels(client)
	if !ok {
		return [4]string{}
	}
	if !recruitMu.TryLock() {
		return [4]string{}
	}

	rctx, cancel := context.WithTimeout(ctx, recruitTimeout)
	defer cancel()

	data := bytes.Clone(png)
	recognize := recruitRecognize
	ch := make(chan [4]string, 1)
	go func() {
		defer recruitMu.Unlock()
		texts, err := recognize(rctx, data, labels.language)
		if err != nil {
			ch <- [4]string{}
			return
		}
		ch <- classifyRecruit(texts, labels)
	}()

	select {
	case slots := <-ch:
		if ctx.Err() != nil {
			return [4]string{}
		}
		return slots
	case <-rctx.Done():
		return [4]string{}
	}
}
