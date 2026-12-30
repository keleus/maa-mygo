package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/vision"
)

// Device is the minimal bridge used by Inspect to observe dorms and trigger a
// dorm-only rotation on a revisit.
type Device interface {
	Step(entries []string) error
	// BorrowBGR lends mutable pixels until the next call. The scanner swaps
	// channels in place and copies any portraits needed across pages.
	BorrowBGR() ([]byte, error)
	Click(x, y int32) error
	Rotate(task model.Task) (int, error)
}

// Resources returns the private MaaCore task declarations required by Inspect.
func Resources() map[string]any {
	return map[string]any{
		"MaaMacRestVisible": map[string]any{"baseTask": "InfrastEnterOperList", "action": "DoNothing", "next": []string{}, "postDelay": 0},
		"MaaMacRestDetails": map[string]any{"baseTask": "InfrastStationedInfo", "next": []string{"MaaMacRestVisible"}},
		"MaaMacRestBack":    map[string]any{"baseTask": "ReturnButton", "next": []string{}, "onErrorNext": []string{}, "postDelay": 1200},
		"MaaMacRestMore":    map[string]any{"algorithm": "JustReturn", "action": "Swipe", "specificRect": []int{1010, 350, 2, 2}, "rectMove": []int{710, 350, 2, 2}, "specialParams": []int{600}, "postDelay": 900},
		"MaaMacRestBottom":  map[string]any{"algorithm": "JustReturn", "action": "Swipe", "specificRect": []int{1050, 558, 2, 2}, "rectMove": []int{1050, 220, 2, 2}, "specialParams": []int{500}, "postDelay": 1000},
	}
}

type ops struct {
	now       func() time.Time
	sleep     func(context.Context, time.Duration) error
	recognize recognizeFunc
	lines     vision.LineEvaluator
}

func defaultOps() ops {
	return ops{
		now: func() time.Time { return time.Now().UTC() },
		sleep: func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		},
		recognize: vision.Recognize,
	}
}

type overview struct {
	times   []time.Time
	waiting int
}

// Inspect scans dorm recovery clocks and waiting operators, returning the next
// rest Plan if one should be scheduled. When revisit is false, Inspect only
// reads frames and schedules. When revisit is true, it performs a conservative
// recheck first and only rotates dorms when a bed is actually ready and an
// operator is still waiting outside the timer safety window.
func Inspect(
	ctx context.Context,
	layers []string,
	client string,
	task model.Task,
	rooms int,
	revisit bool,
	before *time.Time,
	io Device,
	log func(string),
) (*Plan, error) {
	o := defaultOps()
	o.lines, _ = io.(vision.LineEvaluator)
	if core, ok := io.(vision.Evaluator); ok {
		o.recognize = func(ctx context.Context, png []byte, lang string) ([]vision.Text, error) {
			words, err := vision.CoreText(ctx, core, png)
			if err == nil || ctx.Err() != nil {
				return words, err
			}
			// Older cores have no single-frame OCR. A missing clock can never
			// signal readiness without an independent full morale bar.
			return vision.Recognize(ctx, png, lang)
		}
	}
	return inspect(ctx, layers, client, task, rooms, revisit, before, io, log, o)
}

func inspect(
	ctx context.Context,
	layers []string,
	client string,
	task model.Task,
	rooms int,
	revisit bool,
	before *time.Time,
	io Device,
	log func(string),
	o ops,
) (*Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if io == nil {
		return nil, errors.New("缺少宿舍检查设备接口")
	}
	if log == nil {
		log = func(string) {}
	}
	if revisit {
		return revisitDorm(ctx, layers, client, task, rooms, before, io, log, o)
	}
	return planRest(ctx, layers, client, task, rooms, false, io, log, o)
}

func planRest(
	ctx context.Context,
	layers []string,
	client string,
	task model.Task,
	dorms int,
	afterRevisit bool,
	io Device,
	log func(string),
	o ops,
) (*Plan, error) {
	// Rotation skips dorms and a shift table may omit the dorm step.
	// Only the initial inspection may discover rooms without a callback.
	var expected *int
	switch {
	case dorms == 0 && !afterRevisit && isAutoDiscoveryMode(task):
		expected = nil
	case dorms <= 0:
		log("智能休息 · 核心未确认进入宿舍，已跳过")
		return nil, nil
	default:
		n := dorms
		expected = &n
	}
	view, err := inspectOverview(ctx, layers, client, expected, io, log, o)
	if err != nil || view == nil {
		return nil, err
	}
	return scheduleOverview(*view, task, afterRevisit, o.now, log), nil
}

func revisitDorm(
	ctx context.Context,
	layers []string,
	client string,
	task model.Task,
	rooms int,
	before *time.Time,
	io Device,
	log func(string),
	o ops,
) (*Plan, error) {
	if before != nil && !o.now().Before(*before) {
		log("智能休息 · 已进入定时安全区，跳过本次轮换")
		return nil, nil
	}
	expected := rooms
	// A positive countdown can expire while the remaining rooms and the
	// operator list are scanned. Only a full scan may authorize rotation.
	recheck := o
	recheck.lines = nil
	view, err := inspectOverview(ctx, layers, client, &expected, io, log, recheck)
	if err != nil || view == nil {
		return nil, err
	}
	now := o.now()
	if view.waiting == 0 || allAfter(view.times, now) {
		return scheduleOverview(*view, task, false, o.now, log), nil
	}
	if before != nil && !o.now().Before(*before) {
		log("智能休息 · 复核期间进入定时安全区，跳过本次轮换")
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dorm := task.Clone()
	dorm.Name = "智能休息 · 仅轮换宿舍"
	dorm.Params = map[string]any{
		"mode":                       0,
		"facility":                   []any{"Dorm"},
		"drones":                     "_NotUse",
		"dorm_notstationed_enabled":  true,
		"dorm_trust_enabled":         false,
		"fiammetta_recovery_enabled": false,
		"replenish":                  false,
	}
	rotated, err := io.Rotate(dorm)
	if err != nil {
		return nil, err
	}
	return planRest(ctx, layers, client, task, rotated, true, io, log, o)
}

func scheduleOverview(view overview, task model.Task, afterRevisit bool, nowFn func() time.Time, log func(string)) *Plan {
	plan, ok := BuildPlan(task.ID, view.waiting, view.times)
	if !ok {
		log("智能休息 · 未发现需要休息的空闲干员")
		return nil
	}
	// A completed round with enough ready slots but no progress should never
	// immediately enqueue an identical round.
	if afterRevisit {
		now := normalizeTime(nowFn())
		if !plan.At.After(now) {
			log("智能休息 · 仍有已恢复床位，停止重复安排")
			return nil
		}
		plan.LastRotation = &now
	}
	log(fmt.Sprintf(
		"智能休息 · 待休息 %d 人，初步预计 %s 恢复 %d 个床位",
		plan.Waiting,
		plan.At.In(time.Local).Format("01-02 15:04:05"),
		plan.Beds,
	))
	return plan
}

func inspectOverview(
	ctx context.Context,
	layers []string,
	client string,
	expected *int,
	io Device,
	log func(string),
	o ops,
) (*overview, error) {
	view, scanErr := scanDorm(ctx, layers, client, expected, io, log, o)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Restore a known navigation page even if the last card was empty.
	if err := io.Step([]string{"InfrastBegin"}); err != nil {
		return nil, fmt.Errorf("智能休息检查后无法返回基建: %w", err)
	}
	if scanErr != nil {
		log(fmt.Sprintf("智能休息 · 跳过本次安排 · %v", scanErr))
		return nil, nil
	}
	return &view, nil
}

func scanDorm(
	ctx context.Context,
	layers []string,
	client string,
	expected *int,
	io Device,
	log func(string),
	o ops,
) (overview, error) {
	tmpls, err := loadTemplates(layers, client)
	if err != nil {
		return overview{}, err
	}
	if err := step(ctx, io, "InfrastBegin"); err != nil {
		return overview{}, err
	}
	initialFrame, err := readFrame(ctx, io)
	if err != nil {
		return overview{}, err
	}
	initialRooms, err := tmpls.roomsList(initialFrame)
	if err != nil {
		return overview{}, err
	}
	count := len(initialRooms)
	if expected != nil && *expected != count {
		return overview{}, errors.New("宿舍数量与本次换班不符")
	}

	times := make([]time.Time, 0, count*5)
	for i := 0; i < count; i++ {
		frame, err := readFrame(ctx, io)
		if err != nil {
			return overview{}, err
		}
		rooms, err := tmpls.roomsList(frame)
		if err != nil {
			return overview{}, err
		}
		if len(rooms) != count {
			return overview{}, errors.New("宿舍布局发生变化")
		}
		log(fmt.Sprintf("智能休息 · 读取第 %d 间宿舍的预计恢复时间", i+1))
		if err := click(ctx, io, int32(rooms[i].x), int32(rooms[i].y)); err != nil {
			return overview{}, err
		}
		if err := o.sleep(ctx, 1800*time.Millisecond); err != nil {
			return overview{}, err
		}
		if err := step(ctx, io, "MaaMacRestVisible", "MaaMacRestDetails"); err != nil {
			return overview{}, err
		}
		topFrame, err := readFrame(ctx, io)
		if err != nil {
			return overview{}, err
		}
		topBeds, err := scanBeds(ctx, topFrame, false, o.now(), o)
		if err != nil {
			return overview{}, err
		}
		times = append(times, topBeds...)

		if err := step(ctx, io, "MaaMacRestBottom"); err != nil {
			return overview{}, err
		}
		bottomFrame, err := readFrame(ctx, io)
		if err != nil {
			return overview{}, err
		}
		bottomBeds, err := scanBeds(ctx, bottomFrame, true, o.now(), o)
		if err != nil {
			return overview{}, err
		}
		times = append(times, bottomBeds...)

		if i+1 < count {
			if err := step(ctx, io, "MaaMacRestBack"); err != nil {
				return overview{}, err
			}
		}
	}

	log("智能休息 · 检查未进驻干员心情")
	if err := step(ctx, io, "InfrastEnterOperList"); err != nil {
		return overview{}, err
	}
	if err := step(ctx, io, "InfrastOperListTabSkillUnClicked", "InfrastOperListTabWorkStatusUnClicked"); err != nil {
		return overview{}, err
	}
	if err := step(ctx, io, "InfrastOperListTabMoodDoubleClickWhenUnclicked"); err != nil {
		return overview{}, err
	}
	if err := step(ctx, io, "InfrastFilterMenuNotStationedSelected", "InfrastFilterMenuNotStationed"); err != nil {
		return overview{}, err
	}

	var cards []card
	for pageIdx := 0; pageIdx < 8; pageIdx++ {
		if err := step(ctx, io, "InfrastFilterMenuNotStationedSelected"); err != nil {
			return overview{}, err
		}
		pageFrame, err := readFrame(ctx, io)
		if err != nil {
			return overview{}, err
		}
		pageCards, err := tmpls.page(pageFrame)
		if err != nil {
			return overview{}, err
		}
		if err := extendCards(&cards, pageCards); err != nil {
			return overview{}, err
		}
		waiting := 0
		for _, c := range cards {
			if c.tired {
				waiting++
			}
		}
		if waiting >= len(times) || waiting < len(cards) {
			return overview{times: times, waiting: waiting}, nil
		}
		if err := step(ctx, io, "MaaMacRestMore"); err != nil {
			return overview{}, err
		}
	}
	return overview{}, errors.New("未进驻列表过长，无法确认待休息人数")
}

func step(ctx context.Context, io Device, entries ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return io.Step(entries)
}

func readFrame(ctx context.Context, io Device) (*rgbImage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bgr, err := io.BorrowBGR()
	if err != nil {
		return nil, err
	}
	return frameFromBGR(bgr)
}

func click(ctx context.Context, io Device, x, y int32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return io.Click(x, y)
}

func allAfter(times []time.Time, t time.Time) bool {
	for _, ts := range times {
		if !ts.After(t) {
			return false
		}
	}
	return true
}

func isAutoDiscoveryMode(task model.Task) bool {
	if task.Params == nil {
		return false
	}
	mode, ok := paramInt(task.Params["mode"])
	return ok && (mode == 10000 || mode == 20000)
}

func paramInt(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := strconv.ParseInt(string(n), 10, 64)
		return i, err == nil
	case int:
		return int64(n), true
	case int64:
		return n, true
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
	case float64:
		if n == math.Trunc(n) && n >= math.MinInt64 && n <= math.MaxInt64 {
			return int64(n), true
		}
	}
	return 0, false
}
