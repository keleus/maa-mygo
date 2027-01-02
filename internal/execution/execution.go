package execution

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/calendar"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/coreevents"
	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/shift"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/vision"
	"github.com/keleus/maa-mygo/internal/worker"
)

const (
	Verify     = "Verify"
	Connect    = "Connect"
	Run        = "Run"
	Queue      = "Queue"
	Scheduled  = "Scheduled"
	LaunchGame = "LaunchGame"
	CloseGame  = "CloseGame"
	Rest       = "Rest"
)

var validModes = map[string]bool{
	Verify: true, Connect: true, Run: true, Queue: true, Scheduled: true, LaunchGame: true, CloseGame: true, Rest: true,
}

type controller interface {
	coreevents.Core
	Connect() error
	Append(string, map[string]any) (int32, error)
	Start() error
	Stop() error
	BackToHome() error
	BorrowCachedFrame(string) ([]byte, error)
	Click(context.Context, int32, int32) error
}

type lineLogger struct {
	buf bytes.Buffer
	log func(string)
}

func (w *lineLogger) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			_, _ = w.buf.Write(p)
			break
		}
		_, _ = w.buf.Write(p[:i])
		line := strings.TrimSuffix(w.buf.String(), "\r")
		w.buf.Reset()
		if text, ok := strings.CutPrefix(line, "@maa "); ok && w.log != nil {
			w.log(text)
		}
		p = p[i+1:]
	}
	return n, nil
}

func (w *lineLogger) Flush() error { return nil }

type observer func(maacore.Event) error

// Log only operational fields, never the complete parameters (which may
// include account names, reporting IDs and local paths).
func taskSummary(task model.Task) string {
	spec, _ := catalog.Lookup(task.Kind)
	title := cmp.Or(spec.Title, task.Kind)
	switch task.Kind {
	case "Fight":
		stage, _ := task.Params["stage"].(string)
		title += " · " + cmp.Or(stage, "当前或上次关卡")
		if n := intParam(task.Params["times"]); n > 0 {
			title += fmt.Sprintf(" · 最多 %d 次", n)
		}
		if n := intParam(task.Params["series"]); n > 0 {
			title += fmt.Sprintf(" · %d 连战", n)
		}
	case "Copilot", "ParadoxCopilot", "SSSCopilot":
		for _, key := range []string{"copilot_list", "list"} {
			if list, ok := task.Params[key].([]any); ok {
				title += fmt.Sprintf(" · %d 份作业", len(list))
			}
		}
		if n := intParam(task.Params["loop_times"]); n > 0 {
			title += fmt.Sprintf(" · 循环 %d 次", n)
		}
		if task.Params["formation"] == true {
			title += " · 自动编队"
		}
	case "Recruit":
		if n := intParam(task.Params["times"]); n > 0 {
			title += fmt.Sprintf(" · 最多招募 %d 次", n)
		} else {
			title += " · 仅识别"
		}
	case "Infrast":
		if _, ok := task.Params["plan_index"]; ok {
			title += fmt.Sprintf(" · 排班方案编号 %d", intParam(task.Params["plan_index"]))
		}
	}
	return title
}

func runBatch(ctx context.Context, c controller, tasks []model.Task, batch coreevents.Batch, log func(string)) (err error) {
	if len(tasks) == 0 {
		return worker.ErrSkipped
	}
	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		id, err := c.Append(task.Kind, task.Params)
		if err != nil {
			return fmt.Errorf("%s · %w", task.Kind, err)
		}
		batch.Track(id)
		if log != nil {
			log("已加入 · " + taskSummary(task))
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	defer func() {
		if c.Running() {
			if stopErr := c.Stop(); stopErr != nil {
				err = errors.Join(err, stopErr)
			}
		}
	}()
	out := &lineLogger{log: log}
	for {
		done, pollErr := batch.Poll(ctx, c, out)
		if pollErr != nil {
			return pollErr
		}
		if done {
			return nil
		}
	}
}

// GuardDevice enforces the explicit fake-adb contract in automated modes.
// Normal production runs accept the profile's validated saved device.
func GuardDevice(home string, p model.Profile) error {
	if _, test := os.LookupEnv("MAA_MAC_TEST"); !test {
		if _, smoke := os.LookupEnv("MAA_MAC_SMOKE"); !smoke {
			return nil
		}
	}
	fake := filepath.Join(home, "fake-adb")
	adb, _ := p.Device["adb"].(string)
	touch, _ := p.Device["touch"].(string)
	address, _ := p.Device["address"].(string)
	info, err := os.Lstat(fake)
	if touch != "adb" || address != "fixture" || filepath.Clean(adb) != fake || err != nil ||
		!info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 {
		return errors.New("测试模式仅允许隔离目录中的模拟 ADB 设备")
	}
	return nil
}

func taskMode(mode string) bool { return mode == Run || mode == Queue || mode == Scheduled }

func hasAction(p model.Profile, action string) bool { return slices.Contains(p.AfterQueue, action) }

func enabled(tasks []model.Task) int {
	return len(slices.DeleteFunc(slices.Clone(tasks), func(t model.Task) bool { return !t.Enabled }))
}

// filterDue prevents a periodic UserDataUpdate from reconnecting after all of
// its products have already been synchronized for the current interval.
func filterDue(home string, p *model.Profile, now time.Time, log func(string)) {
	filtered := make([]model.Task, 0, len(p.Tasks))
	for _, task := range p.Tasks {
		if task.Kind != "UserDataUpdate" {
			filtered = append(filtered, task)
			continue
		}
		due := plan.UserDataTasks(home, *p, task, now)
		operators, depot := false, false
		for _, generated := range due {
			operators = operators || generated.Kind == "OperBox"
			depot = depot || generated.Kind == "Depot"
		}
		if !operators && !depot {
			if log != nil {
				log("本周期内数据已同步，跳过识别")
			}
			continue
		}
		task = task.Clone()
		task.Params["operators"], task.Params["depot"] = operators, depot
		filtered = append(filtered, task)
	}
	p.Tasks = filtered
}

func groupTasks(v plan.Verification) map[string][]model.Task {
	groups := make(map[string][]model.Task)
	for _, task := range v.Tasks {
		groups[task.ID] = append(groups[task.ID], task)
	}
	return groups
}

type queueRun struct {
	ctx          context.Context
	home         string
	profile      model.Profile
	mode         string
	core         controller
	groups       map[string][]model.Task
	results      *results
	daily        *daily.Collector
	log          func(string)
	batches      int
	missingEntry bool
	recruitLevel int
	device       bool
	lastDevice   string
	layers       []string
	emitRest     func(rest.Plan) error
	progress     func(worker.Progress)
	now          time.Time
}

func (q *queueRun) observe(extra observer) observer {
	return func(e maacore.Event) error {
		if e.Code == 20003 && e.Data["taskchain"] == "Fight" && e.Data["what"] == "AnnihilationEntryNotFound" {
			q.missingEntry = true
		}
		if e.Code == 20003 && e.Data["taskchain"] == "Recruit" && e.Data["what"] == "RecruitResult" {
			if level := intParam(eventDetails(e)["level"]); level >= 1 && level <= 6 {
				q.recruitLevel = max(q.recruitLevel, level)
			}
		}
		if err := q.daily.Observe(e); err != nil && q.log != nil {
			q.log("作战日报保存失败 · " + err.Error())
		}
		if err := q.results.Observe(e); err != nil {
			return err
		}
		if extra != nil {
			return extra(e)
		}
		return nil
	}
}

func (q *queueRun) batch(tasks []model.Task, sourceKind string, extra observer) error {
	batch := coreevents.Batch{Observe: q.observe(extra)}
	if len(tasks) == 1 && tasks[0].Kind == "Roguelike" {
		for _, source := range q.profile.Tasks {
			if source.ID == tasks[0].ID {
				batch.WatchRoguelike(q.core, source, q.profile.Device)
				break
			}
		}
	}
	if err := runBatch(q.ctx, q.core, tasks, batch, q.log); err != nil {
		return err
	}
	q.batches++
	if sourceKind != "VideoRecognition" {
		q.device = true
		q.lastDevice = sourceKind
	}
	return nil
}

func nativeTask(p model.Profile, task model.Task) model.Task {
	task = task.Clone()
	task.Params = plan.Params(task.Kind, task.Params, p.Device)
	return task
}

func intParam(v any) int {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	case int:
		return n
	case int64:
		return int(n)
	case uint64:
		return int(n)
	}
	return 0
}

func (q *queueRun) runRecruit(source model.Task) error {
	if intParam(source.Params["times"]) <= 0 || intParam(source.Params["recruit_limit"]) <= 0 {
		return q.batch(q.groups[source.ID], source.Kind, nil)
	}
	if err := q.batch([]model.Task{nativeTask(q.profile, plan.RecruitBegin(source))}, source.Kind, nil); err != nil {
		return err
	}
	client, _ := q.profile.Device["client"].(string)
	states := vision.CachedRecruit(q.ctx, q.core, client)
	probes := plan.RecruitProbes(source)
	var native []model.Task
	for i := range probes {
		if states[i] == "" {
			native = append(native, nativeTask(q.profile, probes[i]))
		}
	}
	record := func(e maacore.Event) error {
		if e.Code == 20002 {
			details := eventDetails(e)
			name, _ := details["task"].(string)
			plan.RecordRecruitState(&states, name)
		}
		return nil
	}
	if len(native) != 0 {
		if err := q.batch(native, source.Kind, record); err != nil {
			return err
		}
	}
	next, summary, err := plan.RecruitTask(source, states)
	if err != nil {
		return err
	}
	if q.log != nil {
		q.log(fmt.Sprintf("公开招募 · 进行中 %d，已完成 %d，上限 %d，本次最多新开 %d 个", summary.Running, summary.Done, intParam(source.Params["recruit_limit"]), summary.Times))
		if summary.Unknown > 0 {
			q.log(fmt.Sprintf("有 %d 个招募位未识别，按占用名额处理", summary.Unknown))
		}
	}
	if next == nil {
		return nil
	}
	return q.batch([]model.Task{nativeTask(q.profile, *next)}, source.Kind, nil)
}

func (q *queueRun) runStock(source model.Task) error {
	if source.Params["update_depot"] != false {
		depot := model.NewTask("Depot")
		depot.ID = source.ID
		if err := q.batch([]model.Task{nativeTask(q.profile, depot)}, source.Kind, nil); err != nil {
			return err
		}
	}
	stock, err := plan.LoadInventory(q.home, q.profile.ID)
	if err != nil {
		return err
	}
	tasks, err := plan.StockTasks(source, stock)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		if q.log != nil {
			q.log("库存目标均已满足，跳过本次补货")
		}
		return nil
	}
	for _, initial := range tasks {
		stock, err = plan.LoadInventory(q.home, q.profile.ID)
		if err != nil {
			return err
		}
		// Recompute this absolute target immediately before its stage. Previous
		// stages may also have dropped the same material.
		drops, _ := initial.Params["drops"].(map[string]any)
		var id string
		for key := range drops {
			id = key
			break
		}
		recheck := source.Clone()
		recheck.Params["first_only"], recheck.Params["sort"] = false, false
		candidates, err := plan.StockTasks(recheck, stock)
		if err != nil {
			return err
		}
		var current *model.Task
		stage, _ := initial.Params["stage"].(string)
		for i := range candidates {
			candidateDrops, _ := candidates[i].Params["drops"].(map[string]any)
			if _, matches := candidateDrops[id]; matches && candidates[i].Params["stage"] == stage {
				current = &candidates[i]
				break
			}
		}
		if current == nil {
			if q.log != nil {
				q.log("材料已由前序关卡补齐，跳过本项 · " + id)
			}
			continue
		}
		if err := q.batch([]model.Task{nativeTask(q.profile, *current)}, source.Kind, nil); err != nil {
			return err
		}
	}
	return nil
}

func (q *queueRun) runFight(source model.Task) error {
	if source.Params["inventory_target"] != true {
		return q.batch(q.groups[source.ID], source.Kind, nil)
	}
	stock, err := plan.LoadInventory(q.home, q.profile.ID)
	if err != nil {
		return err
	}
	task, err := plan.InventoryFight(source, stock)
	if err != nil {
		return err
	}
	if task == nil {
		if q.log != nil {
			q.log("指定材料已达目标库存，跳过本次作战")
		}
		return nil
	}
	return q.batch([]model.Task{nativeTask(q.profile, *task)}, source.Kind, nil)
}

func (q *queueRun) runMall(source model.Task, now time.Time) error {
	state := plan.PrepareMall(q.home, q.profile, source, now)
	if state.Empty() {
		if q.log != nil {
			q.log("本区服今日信用任务已完成")
		}
		return nil
	}
	if err := q.batch([]model.Task{nativeTask(q.profile, state.Task)}, source.Kind, nil); err != nil {
		return err
	}
	client, _ := q.profile.Device["client"].(string)
	return q.results.write("Mall-"+client+".json", state.Complete())
}

func dormRooms(e maacore.Event) int {
	if e.Code != 20003 {
		return 0
	}
	details := eventDetails(e)
	if details["facility"] != "Dorm" {
		return 0
	}
	value := details["index"]
	index, ok := 0, false
	switch n := value.(type) {
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			index, ok = int(parsed), true
		}
	case int:
		index, ok = n, true
	case int64:
		index, ok = int(n), true
	}
	if !ok {
		return 0
	}
	if index < 0 || index > 3 {
		return 0
	}
	return index + 1
}

type restDevice struct{ q *queueRun }

func (d restDevice) Step(entries []string) error {
	task := model.NewTask("Custom")
	task.Params = map[string]any{"task_names": slices.Clone(entries)}
	return runBatch(d.q.ctx, d.q.core, []model.Task{nativeTask(d.q.profile, task)}, coreevents.Batch{Observe: d.q.observe(nil)}, d.q.log)
}

func (d restDevice) EvalOCR(ctx context.Context, png []byte) ([]maacore.OCRText, error) {
	ocr, ok := d.q.core.(vision.Evaluator)
	if !ok {
		return nil, errors.New("当前核心不支持单帧识别")
	}
	return ocr.EvalOCR(ctx, png)
}

func (d restDevice) EvalOCRLines(ctx context.Context, frame maacore.LineFrame, regions [][4]int) ([]maacore.OCRText, error) {
	ocr, ok := d.q.core.(vision.LineEvaluator)
	if !ok {
		return nil, errors.New("当前核心不支持单行文字识别")
	}
	return ocr.EvalOCRLines(ctx, frame, regions)
}

func (d restDevice) BorrowBGR() ([]byte, error) { return d.q.core.BorrowCachedFrame("bgr") }

func (d restDevice) Click(x, y int32) error { return d.q.core.Click(d.q.ctx, x, y) }

func (d restDevice) Rotate(task model.Task) (int, error) {
	rooms := 0
	observe := func(e maacore.Event) error {
		rooms = max(rooms, dormRooms(e))
		return nil
	}
	if err := d.q.batch([]model.Task{nativeTask(d.q.profile, task)}, "Infrast", observe); err != nil {
		return 0, err
	}
	return rooms, nil
}

func (q *queueRun) runInfrast(source model.Task) error {
	tasks := q.groups[source.ID]
	if len(tasks) == 0 {
		return nil
	}
	resolved := tasks[len(tasks)-1]
	if intParam(source.Params["mode"]) == 10000 && source.Params["plan_by_time"] == true {
		path, _ := resolved.Params["filename"].(string)
		index, err := shift.Select(path, q.now)
		if errors.Is(err, shift.ErrNoMatchingPlan) {
			if q.log != nil {
				spec, _ := catalog.Lookup(source.Kind)
				q.log(fmt.Sprintf("跳过 · %s · %s", cmp.Or(source.Name, spec.Title, source.Kind), err))
			}
			return nil
		}
		if err != nil {
			return err
		}
		resolved.Params["plan_index"] = index
	}
	cycle, err := plan.PrepareShiftCycle(q.home, q.profile.ID, source, resolved)
	if err != nil {
		return err
	}
	tasks[len(tasks)-1] = cycle.Task
	if intParam(source.Params["mode"]) == 10000 {
		number := intParam(cycle.Task.Params["plan_index"]) + 1
		if q.progress != nil {
			q.progress(worker.Progress{ID: source.ID, State: model.Running, ShiftNumber: number})
		}
		if q.log != nil {
			rule := "固定方案"
			if source.Params["plan_by_time"] == true {
				rule = "按时段 · 队列启动 " + q.now.Format("15:04")
			} else if cycle.Active {
				rule = "成功后轮换"
			}
			q.log(fmt.Sprintf("基建排班 · %s · 本次使用第 %d 班", rule, number))
		}
	}
	rooms := 0
	observe := func(e maacore.Event) error {
		rooms = max(rooms, dormRooms(e))
		return nil
	}
	if err := q.batch(tasks, source.Kind, observe); err != nil {
		return err
	}
	if cycle.Active {
		if err := q.results.write("Shifts.json", cycle.Complete()); err != nil {
			return err
		}
	}
	canInspect := rest.Enabled(source) && !slices.ContainsFunc(q.profile.Tasks, func(t model.Task) bool {
		return t.Enabled && t.Kind == "CloseDown"
	}) && (q.mode == Run || len(q.profile.AfterQueue) == 0)
	if !canInspect {
		if rest.Enabled(source) && q.log != nil {
			q.log("智能休息 · 队列设置了关闭或电源操作，跳过后续轮换")
		}
		return nil
	}
	client, _ := q.profile.Device["client"].(string)
	next, err := rest.Inspect(q.ctx, q.layers, client, source, rooms, false, nil, restDevice{q}, q.log)
	if err != nil {
		return err
	}
	if next != nil && q.emitRest != nil {
		return q.emitRest(*next)
	}
	return nil
}

func (q *queueRun) runEntry(source model.Task, now time.Time) error {
	switch source.Kind {
	case "Recruit":
		return q.runRecruit(source)
	case "Stock":
		return q.runStock(source)
	case "Fight":
		return q.runFight(source)
	case "Mall":
		return q.runMall(source, now)
	case "Infrast":
		return q.runInfrast(source)
	}
	tasks := q.groups[source.ID]
	if len(tasks) == 0 {
		return nil
	}
	var observe observer
	if q.progress != nil && (source.Kind == "Copilot" || source.Kind == "ParadoxCopilot") {
		observe = func(e maacore.Event) error {
			if e.Code == 20003 && e.Data["what"] == "CopilotListLoadTaskFileSuccess" {
				if row := coreevents.CopilotRow(eventDetails(e)); row > 0 {
					q.progress(worker.Progress{ID: source.ID, State: model.Running, CopilotRow: row})
				}
			}
			return nil
		}
	}
	return q.batch(tasks, source.Kind, observe)
}

func (q *queueRun) finish() error {
	if q.device && (q.mode == Queue || q.mode == Scheduled) && hasAction(q.profile, "close_game") && q.lastDevice != "CloseDown" {
		if q.log != nil {
			q.log("队列完成 · 关闭明日方舟")
		}
		closeTask := nativeTask(q.profile, model.NewTask("CloseDown"))
		if err := q.batch([]model.Task{closeTask}, "CloseDown", nil); err != nil {
			return fmt.Errorf("队列已完成，关闭明日方舟失败 · %w", err)
		}
	}
	if q.device && q.profile.BackHome && q.lastDevice != "CloseDown" && !hasAction(q.profile, "close_emulator") {
		if err := q.core.BackToHome(); err != nil && q.log != nil {
			q.log("返回主页未成功 · " + err.Error())
		}
	}
	if q.batches == 0 || (q.mode == Queue || q.mode == Scheduled) && !q.device {
		if q.log != nil && (q.mode == Queue || q.mode == Scheduled) {
			q.log("未执行设备任务，跳过完成后动作")
		}
		return worker.ErrSkipped
	}
	return nil
}

// Events separates live source-task progress from plans that are only
// committed after a successful worker exit.
type Events struct {
	Rest      func(rest.Plan) error
	Progress  func(worker.Progress)
	Session   func(daily.Session)
	positions map[string]int // queue positions before day and interval filtering
}

func (e Events) update(id string, state model.TaskState) {
	if e.Progress != nil {
		e.Progress(worker.Progress{ID: id, State: state})
	}
}

func (e *Events) filtered(before, after []model.Task) {
	e.positions = make(map[string]int, len(before))
	kept := make(map[string]bool, len(after))
	for _, t := range after {
		kept[t.ID] = true
	}
	for _, t := range before {
		if t.Enabled {
			e.positions[t.ID] = len(e.positions) + 1
			if !kept[t.ID] {
				e.update(t.ID, model.Skipped)
			}
		}
	}
}

func executePrepared(ctx context.Context, home string, layers []string, p model.Profile, mode string, v plan.Verification, c controller, now time.Time, log func(string), events Events) (err error) {
	collector := daily.NewCollector(home, p)
	collector.OnSession = events.Session
	q := &queueRun{ctx: ctx, home: home, profile: p, mode: mode, core: c, groups: groupTasks(v), results: newResults(home, p), daily: collector, log: log, layers: layers, emitRest: events.Rest, progress: events.Progress, now: now}
	defer func() {
		if closeErr := collector.Close(); closeErr != nil && log != nil {
			log("作战日报保存失败 · " + closeErr.Error())
		}
	}()
	total, position := len(events.positions), 0
	if total == 0 {
		total = enabled(p.Tasks)
	}
	for _, source := range p.Tasks {
		if !source.Enabled {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		position = cmp.Or(events.positions[source.ID], position+1)
		q.missingEntry = false
		q.recruitLevel = 0
		events.update(source.ID, model.Running)
		spec, _ := catalog.Lookup(source.Kind)
		label := fmt.Sprintf("[%d/%d] %s", position, total, cmp.Or(source.Name, spec.Title, source.Kind))
		if log != nil {
			log(label + " · 开始")
		}
		started, before := time.Now(), q.batches
		err := q.runEntry(source, now)
		update := worker.Progress{ID: source.ID, State: model.Completed, RecruitLevel: q.recruitLevel}
		result := "结束"
		switch {
		case errors.Is(err, context.Canceled):
			update.State, result = model.Stopped, "已停止"
		case errors.Is(err, context.DeadlineExceeded):
			update.State, update.TimedOut, result = model.Failed, true, "超时"
		case errors.Is(err, worker.ErrSkipped), err == nil && (q.batches == before || source.Kind == "Fight" && q.missingEntry):
			update.State, result = model.Skipped, "已跳过"
		case err != nil:
			update.State, result = model.Failed, "失败"
		}
		if events.Progress != nil {
			events.Progress(update)
		}
		if log != nil {
			log(label + " · " + result + " · 耗时 " + time.Since(started).Round(time.Millisecond).String())
		}
		if err != nil && !errors.Is(err, worker.ErrSkipped) {
			return err
		}
	}
	return q.finish()
}

func withCore(cfg maacore.Config, use func(*maacore.Core) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	core, err := maacore.Open(cfg)
	if err != nil {
		return err
	}
	defer core.Close()
	return use(core)
}

func withRunLimit(ctx context.Context, limit time.Duration, log func(string), run func(context.Context) error) error {
	runCtx := ctx
	cancel := func() {}
	if limit > 0 {
		runCtx, cancel = context.WithTimeout(ctx, limit)
	}
	defer cancel()
	err := run(runCtx)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		if log != nil {
			log("已达到此配置的执行时限，正在停止任务")
		}
		return errors.New("已达到此配置的执行时限")
	}
	return err
}

// Execute owns a native handle for one short-lived worker operation.
func Execute(ctx context.Context, home string, rt store.Runtime, p model.Profile, mode string, log func(string)) error {
	return ExecuteWithEvents(ctx, home, rt, p, mode, log, Events{})
}

// ExecuteWithEvents publishes task progress and validated smart-rest plans.
func ExecuteWithEvents(ctx context.Context, home string, rt store.Runtime, p model.Profile, mode string, log func(string), events Events) error {
	if !validModes[mode] {
		return errors.New("未知执行模式")
	}
	if mode == Rest {
		return errors.New("智能休息回访请使用 Revisit")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p = p.WithoutPush()
	if err := p.Validate(); err != nil {
		return err
	}
	layers, err := rt.Layers(home)
	if err != nil {
		return err
	}
	now := time.Now()
	if mode == Connect || mode == LaunchGame || mode == CloseGame {
		if err := GuardDevice(home, p); err != nil {
			return err
		}
		prepareMode := mode
		if mode == CloseGame {
			// Never start an emulator to close a game after a timed stop.
			prepareMode = Connect
		}
		if err := device.Prepare(ctx, layers, &p, prepareMode, log); err != nil {
			return err
		}
		return withCore(maacore.Config{Home: home, Version: rt.Core, Layers: layers, Device: p.Device}, func(c *maacore.Core) error {
			if log != nil {
				log("已载入 " + rt.Label())
			}
			if err := c.ConnectWithLog(ctx, log); err != nil {
				return err
			}
			if mode == CloseGame {
				task := nativeTask(p, model.NewTask("CloseDown"))
				return runBatch(ctx, c, []model.Task{task}, coreevents.Batch{}, log)
			}
			if log != nil {
				if mode == LaunchGame {
					log("明日方舟已打开，未执行任务队列")
				} else {
					log("设备已连接")
				}
			}
			return nil
		})
	}
	if mode != Verify {
		submitted := p.Tasks
		calendar.Apply(layers, &p, now, log)
		filterDue(home, &p, now, log)
		events.filtered(submitted, p.Tasks)
		if enabled(p.Tasks) == 0 {
			if log != nil {
				log("今天没有符合计划的任务，未连接设备")
			}
			return worker.ErrSkipped
		}
		onlyVideo := enabled(p.Tasks) > 0 && !slices.ContainsFunc(p.Tasks, func(t model.Task) bool {
			return t.Enabled && t.Kind != "VideoRecognition"
		})
		if !onlyVideo {
			if err := GuardDevice(home, p); err != nil {
				return err
			}
			if err := device.Prepare(ctx, layers, &p, mode, log); err != nil {
				return err
			}
		}
	}
	checks, err := plan.BuildVerification(ctx, home, layers, p)
	if err != nil {
		return err
	}
	patch, err := checks.Overlay(home)
	if err != nil {
		return err
	}
	if patch != "" {
		defer os.RemoveAll(patch)
		layers = append(layers, patch)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return withCore(maacore.Config{Home: home, Version: rt.Core, Layers: layers, Device: p.Device}, func(c *maacore.Core) error {
		if log != nil {
			log("已载入 " + rt.Label())
		}
		if mode == Verify {
			if err := checks.Append(ctx, c, log); err != nil {
				return err
			}
			if log != nil {
				log("队列验证通过，未连接设备或执行任务")
			}
			return nil
		}
		needsConnection := slices.ContainsFunc(checks.Tasks, func(t model.Task) bool { return t.Kind != "VideoRecognition" })
		if needsConnection {
			if err := c.ConnectWithLog(ctx, log); err != nil {
				return err
			}
			if log != nil {
				log("设备已连接")
			}
		}
		return withRunLimit(ctx, time.Duration(p.RunLimitMinutes)*time.Minute, log, func(runCtx context.Context) error {
			return executePrepared(runCtx, home, layers, p, mode, checks, c, now, log, events)
		})
	})
}

// Revisit executes only the smart-rest inspection/rotation bound to the
// supplied one-task profile. It never runs completion actions or other tasks.
func Revisit(ctx context.Context, home string, rt store.Runtime, p model.Profile, rooms int, before *time.Time, log func(string), emitRest func(rest.Plan) error) error {
	if rooms < 1 || rooms > 4 {
		return errors.New("智能休息宿舍数量无效")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p = p.WithoutPush()
	if err := p.Validate(); err != nil {
		return err
	}
	var source *model.Task
	for i := range p.Tasks {
		if !p.Tasks[i].Enabled {
			continue
		}
		if source != nil || !rest.Enabled(p.Tasks[i]) {
			return errors.New("智能休息任务已失效")
		}
		source = &p.Tasks[i]
	}
	if source == nil {
		return errors.New("智能休息任务已失效")
	}
	layers, err := rt.Layers(home)
	if err != nil {
		return err
	}
	if err := GuardDevice(home, p); err != nil {
		return err
	}
	// A revisit reconnects an existing emulator but never launches an app.
	if err := device.Prepare(ctx, layers, &p, Connect, log); err != nil {
		return err
	}
	checks, err := plan.BuildVerification(ctx, home, layers, p)
	if err != nil {
		return err
	}
	patch, err := checks.Overlay(home)
	if err != nil {
		return err
	}
	if patch != "" {
		defer os.RemoveAll(patch)
		layers = append(layers, patch)
	}
	return withCore(maacore.Config{Home: home, Version: rt.Core, Layers: layers, Device: p.Device}, func(c *maacore.Core) error {
		if err := c.ConnectWithLog(ctx, log); err != nil {
			return err
		}
		return withRunLimit(ctx, time.Duration(p.RunLimitMinutes)*time.Minute, log, func(runCtx context.Context) error {
			collector := daily.NewCollector(home, p)
			q := &queueRun{ctx: runCtx, home: home, profile: p, mode: Rest, core: c, results: newResults(home, p), daily: collector, log: log, layers: layers, emitRest: emitRest, now: time.Now()}
			defer func() {
				if closeErr := collector.Close(); closeErr != nil && log != nil {
					log("作战日报保存失败 · " + closeErr.Error())
				}
			}()
			client, _ := p.Device["client"].(string)
			next, err := rest.Inspect(runCtx, layers, client, *source, rooms, true, before, restDevice{q}, log)
			if err != nil {
				return err
			}
			if p.BackHome {
				if backErr := c.BackToHome(); backErr != nil && log != nil {
					log("返回主页未成功 · " + backErr.Error())
				}
			}
			if next != nil && emitRest != nil {
				return emitRest(*next)
			}
			return nil
		})
	})
}

var _ io.Writer = (*lineLogger)(nil)
