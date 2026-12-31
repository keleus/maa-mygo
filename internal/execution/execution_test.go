package execution

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/coreevents"
	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
	"github.com/keleus/maa-mygo/internal/worker"
)

type appended struct {
	id     int32
	kind   string
	params map[string]any
}

type fakeCore struct {
	nextID        int32
	pending       []appended
	all           []appended
	events        []maacore.Event
	running       bool
	hang          bool
	failKind      string
	starts, stops int
	back          int
	extra         func(appended) []maacore.Event
}

func (c *fakeCore) Connect() error { return nil }

func (c *fakeCore) Append(kind string, params map[string]any) (int32, error) {
	c.nextID++
	row := appended{id: c.nextID, kind: kind, params: params}
	c.pending = append(c.pending, row)
	c.all = append(c.all, row)
	return row.id, nil
}

func (c *fakeCore) Start() error {
	c.starts++
	c.running = true
	if c.hang {
		c.pending = nil
		return nil
	}
	for _, task := range c.pending {
		data := map[string]any{"taskid": json.Number(strconv.FormatInt(int64(task.id), 10)), "taskchain": task.kind}
		c.events = append(c.events, maacore.Event{Code: 10001, Data: data})
		if c.extra != nil {
			c.events = append(c.events, c.extra(task)...)
		}
		code := int32(10002)
		if task.kind == c.failKind {
			code = 10000
		}
		c.events = append(c.events, maacore.Event{Code: code, Data: data})
	}
	c.events = append(c.events, maacore.Event{Code: 3, Data: map[string]any{}})
	c.pending = nil
	return nil
}

func (c *fakeCore) Next(ctx context.Context) (maacore.Event, error) {
	if len(c.events) == 0 {
		<-ctx.Done()
		return maacore.Event{}, ctx.Err()
	}
	e := c.events[0]
	c.events = c.events[1:]
	if e.Code == 3 {
		c.running = false
	}
	return e, nil
}

func (c *fakeCore) Stop() error                               { c.stops++; c.running = false; return nil }
func (c *fakeCore) Running() bool                             { return c.running }
func (c *fakeCore) BackToHome() error                         { c.back++; return nil }
func (c *fakeCore) BorrowCachedFrame(string) ([]byte, error)  { return nil, errors.New("no frame") }
func (c *fakeCore) Click(context.Context, int32, int32) error { return nil }

func executionProfile(kind string) model.Profile {
	p := model.BlankProfile("执行")
	p.ID = "00000000-0000-4000-8000-000000000002"
	p.Tasks = []model.Task{model.NewTask(kind)}
	return p
}

type recruitCore struct {
	fakeCore
	frame []byte
}

func (c *recruitCore) BorrowCachedFrame(format string) ([]byte, error) {
	if c.running || format != "png" {
		return nil, errors.New("expected cached PNG after RecruitBegin")
	}
	return c.frame, nil
}

func (c *recruitCore) EvalOCR(_ context.Context, frame []byte) ([]maacore.OCRText, error) {
	if len(frame) == 0 || &frame[0] != &c.frame[0] {
		return nil, errors.New("expected borrowed frame")
	}
	return []maacore.OCRText{
		{Value: "公开招募", Confidence: 1, Rect: [4]int{130, 120, 60, 20}},
		{Value: "立即招募", Confidence: 1, Rect: [4]int{200, 350, 60, 20}},
		{Value: "开始招募", Confidence: 1, Rect: [4]int{800, 350, 60, 20}},
		{Value: "立即招募", Confidence: 1, Rect: [4]int{200, 550, 60, 20}},
		{Value: "办公室", Confidence: 1, Rect: [4]int{800, 550, 60, 20}},
	}, nil
}

func TestRecruitConsumesBorrowedFrame(t *testing.T) {
	p := executionProfile("Recruit")
	p.Device["client"] = "Official"
	p.Tasks[0].Params["times"], p.Tasks[0].Params["recruit_limit"] = 4, 2
	c := &recruitCore{frame: []byte("board")}
	err := executePrepared(t.Context(), t.TempDir(), nil, p, Queue, plan.Verification{}, c, time.Now(), nil, Events{})
	if err != nil || len(c.all) != 1 || c.all[0].kind != "Custom" {
		t.Fatalf("full board should need only RecruitBegin, got %v, %v", c.all, err)
	}
}

func TestQueueSuccessRunsCloseGameOnlyAfterCompletion(t *testing.T) {
	p := executionProfile("Award")
	p.AfterQueue = model.Actions{"close_game"}
	verification := plan.Verification{Tasks: []model.Task{nativeTask(p, p.Tasks[0])}}
	core := &fakeCore{}
	var logs []string
	err := executePrepared(t.Context(), t.TempDir(), nil, p, Queue, verification, core, time.Now(), func(s string) { logs = append(logs, s) }, Events{})
	if err != nil || core.starts != 2 || len(core.all) != 2 || core.all[0].kind != "Award" || core.all[1].kind != "CloseDown" || core.stops != 0 {
		t.Fatalf("core=%+v err=%v logs=%v", core, err, logs)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "队列完成 · 关闭明日方舟") {
		t.Fatal(logs)
	}

	failed := &fakeCore{failKind: "Award"}
	err = executePrepared(t.Context(), t.TempDir(), nil, p, Queue, verification, failed, time.Now(), nil, Events{})
	if err == nil || len(failed.all) != 1 || failed.all[0].kind != "Award" {
		t.Fatal("failed queue ran completion action", failed.all, err)
	}
}

func TestCancellationStopsExactlyOnceAndCannotSucceed(t *testing.T) {
	core := &fakeCore{hang: true}
	task := nativeTask(executionProfile("Award"), model.NewTask("Award"))
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	err := runBatch(ctx, core, []model.Task{task}, coreevents.Batch{}, nil)
	if !errors.Is(err, context.Canceled) || core.stops != 1 || core.running {
		t.Fatalf("err=%v stops=%d running=%v", err, core.stops, core.running)
	}
}

func TestNoSubmittedDeviceTaskReturnsSkipped(t *testing.T) {
	p := executionProfile("Award")
	core := &fakeCore{}
	err := executePrepared(t.Context(), t.TempDir(), nil, p, Queue, plan.Verification{}, core, time.Now(), nil, Events{})
	if !errors.Is(err, worker.ErrSkipped) || core.starts != 0 || len(core.all) != 0 {
		t.Fatal(err, core)
	}
}

func TestResultSnapshotsAndInventoryDelta(t *testing.T) {
	home := t.TempDir()
	p := executionProfile("Fight")
	r := newResults(home, p)
	depot := maacore.Event{Code: 20003, Data: map[string]any{
		"taskchain": "Depot", "what": "DepotInfo",
		"details": map[string]any{"done": true, "data": `{"30012":5}`},
	}}
	if err := r.Observe(depot); err != nil {
		t.Fatal(err)
	}
	drops := maacore.Event{Code: 20003, Data: map[string]any{
		"taskchain": "Fight", "what": "StageDrops",
		"details": map[string]any{"drops": []any{map[string]any{"itemId": "30012", "quantity": json.Number("2")}}, "stats": []any{}},
	}}
	if err := r.Observe(drops); err != nil {
		t.Fatal(err)
	}
	stock, err := plan.LoadInventory(home, p.ID)
	if err != nil || stock["30012"] != json.Number("7") {
		t.Fatal(stock, err)
	}
	path := filepath.Join(home, "results", p.ID, "RecruitResult.json")
	if err := os.Symlink(filepath.Join(home, "outside"), path); err != nil {
		t.Fatal(err)
	}
	bad := maacore.Event{Code: 20003, Data: map[string]any{"what": "RecruitResult", "details": map[string]any{"ok": true}}}
	if err := r.Observe(bad); err == nil {
		t.Fatal("overwrote result symlink")
	}
}

func TestAutomatedModeRequiresExactFakeADB(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MAA_MAC_TEST", "1")
	p := executionProfile("Award")
	fake := filepath.Join(home, "fake-adb")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p.Device["touch"], p.Device["address"], p.Device["adb"] = "adb", "fixture", fake
	if err := GuardDevice(home, p); err != nil {
		t.Fatal(err)
	}
	p.Device["touch"] = "MacPlayTools"
	if err := GuardDevice(home, p); err == nil {
		t.Fatal("accepted a real-device path in test mode")
	}
}

func TestRunLimitDistinguishesProfileDeadlineFromParentCancellation(t *testing.T) {
	var logs []string
	err := withRunLimit(t.Context(), 10*time.Millisecond, func(line string) { logs = append(logs, line) }, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err == nil || err.Error() != "已达到此配置的执行时限" || len(logs) != 1 || !strings.Contains(logs[0], "执行时限") {
		t.Fatalf("err=%v logs=%v", err, logs)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = withRunLimit(ctx, time.Hour, nil, func(ctx context.Context) error { return ctx.Err() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("parent cancellation became %v", err)
	}
}

func TestQueueReportsTimeoutAsStructuredFailure(t *testing.T) {
	p := executionProfile("Fight")
	c := &fakeCore{hang: true}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	var last worker.Progress
	err := executePrepared(ctx, t.TempDir(), nil, p, Queue, plan.Verification{Tasks: p.Tasks}, c, time.Now(), nil,
		Events{Progress: func(u worker.Progress) { last = u }})
	if !errors.Is(err, context.DeadlineExceeded) || last.State != model.Failed || !last.TimedOut {
		t.Fatalf("timeout got %v, %+v", err, last)
	}
}

func newQueueForTest(t *testing.T, home string, p model.Profile, mode string, core *fakeCore, groups map[string][]model.Task) *queueRun {
	t.Helper()
	return &queueRun{
		ctx: t.Context(), home: home, profile: p, mode: mode, core: core,
		groups: groups, results: newResults(home, p), daily: daily.NewCollector(home, p), now: time.Now(),
	}
}

func shiftSource(path string) model.Profile {
	p := executionProfile("Infrast")
	p.Tasks[0].Params["mode"] = 10000
	p.Tasks[0].Params["filename"] = "builtin://rotation.json"
	p.Tasks[0].Params["plan_index"] = 1
	p.Tasks[0].Params["cycle_plan"] = true
	p.Tasks[0].Params["plan_by_time"] = false
	return p
}

func resolvedShiftTask(p model.Profile, path string) model.Task {
	task := nativeTask(p, p.Tasks[0])
	task.Params["filename"] = path
	return task
}

func TestShiftStateAdvancesOnlyAfterSuccessfulCoreRun(t *testing.T) {
	makeCase := func(t *testing.T, fail bool) (string, model.Profile, *fakeCore, error) {
		t.Helper()
		home := t.TempDir()
		path := filepath.Join(home, "rotation.json")
		if err := os.WriteFile(path, []byte(`{"plans":[{},{},{}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		p := shiftSource(path)
		core := &fakeCore{}
		if fail {
			core.failKind = "Infrast"
		}
		groups := map[string][]model.Task{p.Tasks[0].ID: {resolvedShiftTask(p, path)}}
		q := newQueueForTest(t, home, p, Queue, core, groups)
		return home, p, core, q.runInfrast(p.Tasks[0])
	}

	home, p, core, err := makeCase(t, false)
	if err != nil || len(core.all) != 1 || intParam(core.all[0].params["plan_index"]) != 1 {
		t.Fatalf("successful shift: err=%v tasks=%+v", err, core.all)
	}
	data, err := os.ReadFile(filepath.Join(home, "results", p.ID, "Shifts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.Number
	if err := json.Unmarshal(data, &state); err != nil || state["builtin://rotation.json#1"] != "2" {
		t.Fatalf("state=%s err=%v", data, err)
	}

	home, p, core, err = makeCase(t, true)
	if err == nil || len(core.all) != 1 {
		t.Fatalf("failed shift: err=%v tasks=%+v", err, core.all)
	}
	if _, statErr := os.Stat(filepath.Join(home, "results", p.ID, "Shifts.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("failed shift advanced state: %v", statErr)
	}
}

func TestTimeSelectedShiftNeverAdvancesCycleState(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "rotation.json")
	data := `{"plans":[{"period":[["00:00","11:59"]]},{"period":[["12:00","24:00"]]}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	p := shiftSource(path)
	p.Tasks[0].Params["plan_by_time"] = true
	p.Tasks[0].Params["plan_index"] = 0
	core := &fakeCore{}
	groups := map[string][]model.Task{p.Tasks[0].ID: {resolvedShiftTask(p, path)}}
	q := newQueueForTest(t, home, p, Queue, core, groups)
	q.now = time.Date(2026, 12, 29, 13, 0, 0, 0, time.Local)
	var updates []worker.Progress
	var logs []string
	q.progress = func(v worker.Progress) { updates = append(updates, v) }
	q.log = func(line string) { logs = append(logs, line) }
	if err := q.runInfrast(p.Tasks[0]); err != nil || len(core.all) != 1 || intParam(core.all[0].params["plan_index"]) != 1 {
		t.Fatalf("err=%v tasks=%+v", err, core.all)
	}
	if _, err := os.Stat(filepath.Join(home, "results", p.ID, "Shifts.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("time-selected shift wrote cycle state: %v", err)
	}
	if !slices.Equal(updates, []worker.Progress{{ID: p.Tasks[0].ID, State: model.Running, ShiftNumber: 2}}) ||
		!strings.Contains(strings.Join(logs, "\n"), "队列启动 13:00 · 本次使用第 2 班") {
		t.Fatalf("did not publish actual plan: %+v %v", updates, logs)
	}
}

func TestShiftGapSkipsOnlyInfrast(t *testing.T) {
	now := time.Date(2026, 12, 29, 18, 30, 0, 0, time.Local)
	for _, mode := range []string{Queue, Scheduled} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "rotation.json")
			data := `{"plans":[{"period":[["08:00","12:00"]]},{"period":[["19:00","23:00"]]}]}`
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			p := shiftSource(path)
			p.Tasks[0].Name = "晚班"
			p.Tasks[0].Params["plan_by_time"] = true
			fight := model.NewTask("Fight")
			fight.Params["stage"] = "CE"
			p.Tasks = append(p.Tasks, fight)
			v := plan.Verification{Tasks: []model.Task{resolvedShiftTask(p, path), nativeTask(p, fight)}}
			core := &fakeCore{}
			var logs []string
			err := executePrepared(t.Context(), home, nil, p, mode, v, core, now, func(s string) { logs = append(logs, s) }, Events{})
			if err != nil || len(core.all) != 1 || core.all[0].kind != "Fight" || core.all[0].params["stage"] != "CE" {
				t.Fatalf("err=%v tasks=%+v logs=%v", err, core.all, logs)
			}
			if !strings.Contains(strings.Join(logs, "\n"), "跳过 · 晚班 · 当前时间不在排班表的任一时段内") {
				t.Fatalf("missing shift skip log: %v", logs)
			}
		})
	}
}

func TestShiftGapAloneSkipsCompletionButReadErrorFails(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "rotation.json")
	p := shiftSource(path)
	p.Tasks[0].Params["plan_by_time"] = true
	p.AfterQueue = model.Actions{"close_game"}
	v := plan.Verification{Tasks: []model.Task{resolvedShiftTask(p, path)}}
	core := &fakeCore{}
	now := time.Date(2026, 12, 29, 18, 30, 0, 0, time.Local)
	run := func() error {
		return executePrepared(t.Context(), home, nil, p, Scheduled, v, core, now, nil, Events{})
	}
	if err := run(); err == nil || errors.Is(err, worker.ErrSkipped) {
		t.Fatalf("missing shift file should fail: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"plans":[{"period":[["08:00","12:00"]]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(); !errors.Is(err, worker.ErrSkipped) || len(core.all) != 0 {
		t.Fatalf("err=%v tasks=%+v", err, core.all)
	}
}

func TestSmartRestInspectionIsSuppressedByQueueShutdown(t *testing.T) {
	for _, tc := range []struct {
		name       string
		completion bool
		closeTask  bool
	}{
		{name: "completion action", completion: true},
		{name: "explicit close task", closeTask: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			p := executionProfile("Infrast")
			p.Tasks[0].Params["facility"] = []any{"Dorm"}
			p.Tasks[0].Params["smart_rest"] = true
			if tc.completion {
				p.AfterQueue = model.Actions{"close_game"}
			}
			if tc.closeTask {
				p.Tasks = append(p.Tasks, model.NewTask("CloseDown"))
			}
			core := &fakeCore{}
			groups := map[string][]model.Task{p.Tasks[0].ID: {nativeTask(p, p.Tasks[0])}}
			var logs []string
			q := newQueueForTest(t, home, p, Queue, core, groups)
			q.log = func(line string) { logs = append(logs, line) }
			if err := q.runInfrast(p.Tasks[0]); err != nil || len(core.all) != 1 {
				t.Fatalf("err=%v tasks=%+v", err, core.all)
			}
			if !strings.Contains(strings.Join(logs, "\n"), "跳过后续轮换") {
				t.Fatalf("missing suppression log: %v", logs)
			}
		})
	}
}

func TestQueueLogUsesAliasesResolvedStageAndElapsedTime(t *testing.T) {
	p := executionProfile("Fight")
	p.Tasks[0].Name = "刷材料"
	p.Tasks[0].Params["penguin_id"] = "private"
	p.Tasks = append(p.Tasks, model.NewTask("Award"))
	fight := nativeTask(p, p.Tasks[0])
	fight.Params["stage"] = "1-7"
	fight.Params["times"] = json.Number("5")
	v := plan.Verification{Tasks: []model.Task{fight, nativeTask(p, p.Tasks[1])}}
	var logs []string
	err := executePrepared(t.Context(), t.TempDir(), nil, p, Scheduled, v, &fakeCore{failKind: "Award"}, time.Now(), func(s string) { logs = append(logs, s) }, Events{})
	got := strings.Join(logs, "\n")
	if err == nil || strings.Contains(got, "private") {
		t.Fatal("failure or privacy issue", err)
	}
	for _, want := range []string{"[1/2] 刷材料 · 开始", "已加入 · 理智作战 · 1-7 · 最多 5 次", "[1/2] 刷材料 · 结束 · 耗时", "[2/2] 领取奖励 · 失败 · 耗时"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q: %s", want, got)
		}
	}
}

func TestQueueProgressKeepsCompositeEntryAndReportsSkippedTasks(t *testing.T) {
	p := executionProfile("Award")
	original := p.Tasks[0]
	skipped := model.NewTask("Fight")
	disabled := model.DraftTask("Fight")
	failed := model.NewTask("Recruit")
	p.Tasks = append(p.Tasks, failed)
	var updates []worker.Progress
	events := Events{Progress: func(v worker.Progress) { updates = append(updates, v) }}
	events.filtered([]model.Task{skipped, disabled, original, failed}, p.Tasks)
	helper := model.NewTask("Custom")
	helper.ID = original.ID
	checks := plan.Verification{Tasks: []model.Task{helper, original, failed}}
	core := &fakeCore{failKind: "Recruit"}
	var lines []string
	err := executePrepared(t.Context(), t.TempDir(), nil, p, Queue, checks, core, time.Now(), func(line string) { lines = append(lines, line) }, events)
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "[2/3]") {
		t.Fatal("filtered queue renumbered nodes", lines)
	}
	want := []worker.Progress{
		{ID: skipped.ID, State: model.Skipped},
		{ID: original.ID, State: model.Running}, {ID: original.ID, State: model.Completed},
		{ID: failed.ID, State: model.Running}, {ID: failed.ID, State: model.Failed},
	}
	if err == nil || len(core.all) != 3 || !slices.Equal(updates, want) {
		t.Fatal(err, updates)
	}
}

func TestQueuePublishesOnlyFinalCombatAndBestRecruitmentLevel(t *testing.T) {
	p := executionProfile("Fight")
	p.Tasks = append(p.Tasks, model.NewTask("Recruit"), model.NewTask("Award"))
	core := &fakeCore{failKind: "Award", extra: func(a appended) []maacore.Event {
		event := func(what string, details map[string]any) maacore.Event {
			return maacore.Event{Code: 20003, Data: map[string]any{
				"taskid": json.Number(strconv.Itoa(int(a.id))), "taskchain": a.kind, "what": what, "details": details,
			}}
		}
		switch a.kind {
		case "Fight":
			drop := func(qty int) maacore.Event {
				return event("StageDrops", map[string]any{
					"stage": map[string]any{"stageCode": "1-7"},
					"stats": []any{map[string]any{"itemId": "30012", "quantity": qty}},
				})
			}
			return []maacore.Event{event("FightTimes", map[string]any{"series": 3, "sanity_cost": 18}), drop(4), drop(6)}
		case "Recruit":
			return []maacore.Event{
				event("RecruitResult", map[string]any{"level": json.Number("5"), "tags": []any{"private"}}),
				event("RecruitResult", map[string]any{"level": json.Number("4")}),
				event("RecruitResult", map[string]any{"level": json.Number("99")}),
			}
		default:
			return []maacore.Event{event("RecruitResult", map[string]any{"level": json.Number("6")})}
		}
	}}
	var sessions []daily.Session
	var updates []worker.Progress
	err := executePrepared(t.Context(), t.TempDir(), nil, p, Scheduled, plan.Verification{Tasks: p.Tasks}, core, time.Now(), nil, Events{
		Session:  func(s daily.Session) { sessions = append(sessions, s) },
		Progress: func(p worker.Progress) { updates = append(updates, p) },
	})
	if err == nil || len(sessions) != 1 || sessions[0].EndTime == nil || sessions[0].Times != 4 ||
		sessions[0].Sanity != 18 || sessions[0].Drops["30012"] != 6 {
		t.Fatalf("settlements lost or counted twice on failure: %+v, %v", sessions, err)
	}
	if len(updates) != 6 || updates[3] != (worker.Progress{ID: p.Tasks[1].ID, State: model.Completed, RecruitLevel: 5}) ||
		updates[5] != (worker.Progress{ID: p.Tasks[2].ID, State: model.Failed}) {
		t.Fatalf("incorrect recruitment progress: %+v", updates)
	}
}

func TestMissingAnnihilationEntryIsSkippedInPipeline(t *testing.T) {
	p := executionProfile("Fight")
	c := &fakeCore{extra: func(task appended) []maacore.Event {
		return []maacore.Event{{Code: 20003, Data: map[string]any{"what": "AnnihilationEntryNotFound", "taskchain": "Fight", "taskid": json.Number("1")}}}
	}}
	var last worker.Progress
	err := executePrepared(t.Context(), t.TempDir(), nil, p, Queue, plan.Verification{Tasks: p.Tasks}, c, time.Now(), nil, Events{Progress: func(p worker.Progress) { last = p }})
	if err != nil || last.State != model.Skipped {
		t.Fatal(err, last)
	}
}

func TestCopilotRowProgressAndSafeLogs(t *testing.T) {
	for _, kind := range []string{"Copilot", "ParadoxCopilot"} {
		p := executionProfile(kind)
		task := p.Tasks[0]
		core := &fakeCore{extra: func(a appended) []maacore.Event {
			var events []maacore.Event
			for _, id := range []json.Number{"0", "-1", "2"} {
				events = append(events, maacore.Event{Code: 20003, Data: map[string]any{
					"taskchain": kind, "what": "CopilotListLoadTaskFileSuccess",
					"details": map[string]any{"id": id, "stage_name": "1-7", "file_name": "/private/secret.json"},
				}})
			}
			return append(events, maacore.Event{Code: 20003, Data: map[string]any{
				"taskchain": kind, "what": "CopilotAction", "details": map[string]any{"action": "UseSkill", "target": "芬"},
			}})
		}}
		var progress []worker.Progress
		var lines []string
		err := executePrepared(t.Context(), t.TempDir(), nil, p, Run, plan.Verification{Tasks: p.Tasks}, core, time.Now(), func(line string) { lines = append(lines, line) }, Events{Progress: func(v worker.Progress) { progress = append(progress, v) }})
		want := []worker.Progress{{ID: task.ID, State: model.Running}, {ID: task.ID, State: model.Running, CopilotRow: 1}, {ID: task.ID, State: model.Running, CopilotRow: 3}, {ID: task.ID, State: model.Completed}}
		out := strings.Join(lines, "\n")
		if err != nil || !slices.Equal(progress, want) || !strings.Contains(out, "释放技能 · 芬") || strings.Contains(out, "secret") || len(core.all) != 1 {
			t.Fatal(kind, err, progress, out)
		}
	}
}

func TestInfrastOtherModesIgnoreSavedTableStrategy(t *testing.T) {
	for _, mode := range []int{0, 20000} {
		p := shiftSource("")
		task := &p.Tasks[0]
		task.Params["mode"], task.Params["plan_by_time"] = mode, true
		core := &fakeCore{}
		native := nativeTask(p, *task)
		q := newQueueForTest(t, t.TempDir(), p, Queue, core, map[string][]model.Task{task.ID: {native}})
		if err := q.runInfrast(*task); err != nil || len(core.all) != 1 || core.all[0].params["filename"] != nil || core.all[0].params["plan_index"] != nil {
			t.Fatalf("mode %d retained table side effects: %v %+v", mode, err, core.all)
		}
		if task.Params["plan_by_time"] != true || task.Params["filename"] == nil {
			t.Fatal("switching modes discarded the saved choice")
		}
	}
}
