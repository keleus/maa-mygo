package push

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/results"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/worker"
)

// Notice is built once per queue, before delivery or host completion actions.
type Notice struct {
	event, body string
}

func (n Notice) Body() string { return n.body }

func (n Notice) Dispatch(ctx context.Context, run model.Profile, current *model.Settings, log func(string)) (sent, failed int) {
	return defaultClient.dispatch(ctx, run, current, n, log)
}

// Run observes only structured events from this worker. No task aliases,
// parameters, log lines, or error strings are used to compose a notification.
type Run struct {
	started         time.Time
	profile, source string
	steps           []step
	stages          map[string]uint64
	combat          daily.Totals
	recruit         int
	timedOut        bool
}

type step struct {
	id, kind string
	state    model.TaskState
	shift    int
}

// Track attaches to a per-job runner for a complete desktop or CLI queue.
// It returns nil if there are no subscribers. Execute drains all callbacks
// before returning, so Finish needs no additional synchronization.
func Track(runner *worker.Runner, p model.Profile, mode string) *Run {
	var source string
	switch mode {
	case "Scheduled":
		source = "定时运行"
	case "Run":
		source = "命令行运行"
	case "Queue":
		source = "手动运行"
	default:
		return nil
	}
	local := p.Notify && mode != "Run"
	if !local && !slices.ContainsFunc(allChannels, func(ch Channel) bool {
		return slices.ContainsFunc(Destinations(p, ch), func(d Destination) bool { return d.Enabled })
	}) {
		return nil
	}
	r := &Run{started: time.Now(), profile: profileLabel(p.Name), source: source, stages: make(map[string]uint64)}
	for _, task := range p.Tasks {
		if task.Enabled {
			r.steps = append(r.steps, step{id: task.ID, kind: task.Kind, state: model.Waiting})
		}
	}
	progress, session := runner.OnProgress, runner.OnSession
	runner.OnProgress = func(p worker.Progress) {
		if progress != nil {
			progress(p)
		}
		r.progress(p)
	}
	runner.OnSession = func(s daily.Session) {
		r.session(s)
		if session != nil {
			session(s)
		}
	}
	return r
}

// Keep the result and the failing step visible even with a long profile name.
// The Webhook's separate profile field retains the original value.
func profileLabel(name string) string {
	words := strings.FieldsFunc(name, func(c rune) bool {
		return unicode.IsSpace(c) || unicode.IsControl(c) || unicode.Is(unicode.Cf, c)
	})
	label := []rune(strings.Join(words, " "))
	if len(label) > 32 {
		return string(label[:31]) + "…"
	}
	return string(label)
}

func (r *Run) progress(p worker.Progress) {
	if p.CopilotRow != 0 {
		return
	}
	for i := range r.steps {
		s := &r.steps[i]
		if s.id != p.ID || s.state != model.Waiting && s.state != model.Running {
			continue
		}
		if p.ShiftNumber != 0 {
			if s.kind == "Infrast" && s.state == model.Running && p.State == model.Running && p.ShiftNumber > 0 && s.shift == 0 {
				s.shift = p.ShiftNumber
			}
			return
		}
		s.state = p.State
		if p.State == model.Failed && p.TimedOut {
			r.timedOut = true
		}
		if s.kind == "Recruit" && p.RecruitLevel >= 1 && p.RecruitLevel <= 6 {
			r.recruit = max(r.recruit, p.RecruitLevel)
		}
		return
	}
}

// Stage codes and resource-backed item names are the only variable game
// text in a notice. Never fall back to a callback's item ID or OCR text.
var (
	stageCode = regexp.MustCompile(`^[A-Z0-9]{1,6}(-[A-Z0-9]{1,4}){0,2}-[0-9]{1,3}$`)
	itemName  = regexp.MustCompile(`^[\p{L}\p{N} ·・（）()\-]{1,18}$`)
)

func (r *Run) session(s daily.Session) {
	r.combat.Add(s)
	if s.Times > 0 && stageCode.MatchString(s.Stage) {
		r.stages[s.Stage] += uint64(s.Times)
	}
}

// Finish uses the same resource layers as this run, only when drops need
// names. An unavailable index never prevents a completion notification.
func (r *Run) Finish(err error, home string, rt store.Runtime) Notice {
	elapsed := time.Since(r.started)
	var names map[string]string
	if len(r.combat.Drops) != 0 {
		if layers, e := rt.Layers(home); e == nil {
			names, _ = results.LoadItemIndex(layers)
		}
	}
	return r.notice(err, elapsed, names)
}

func (r *Run) notice(err error, elapsed time.Duration, names map[string]string) Notice {
	event, status := EventSuccess, "任务完成"
	switch {
	case errors.Is(err, context.Canceled):
		event, status = EventStopped, "任务已停止"
	case err != nil && (r.timedOut || errors.Is(err, context.DeadlineExceeded)):
		event, status = EventFailed, "任务超时"
	case err != nil:
		event, status = EventFailed, "任务失败"
	}
	var done, skipped, pending, shift int
	var focus, skipName string
	for i, s := range r.steps {
		switch s.state {
		case model.Completed:
			done++
			if s.shift > 0 {
				shift = s.shift
			}
		case model.Skipped:
			skipped++
			spec, _ := catalog.Lookup(s.kind)
			skipName = spec.Title
		case model.Running, model.Failed, model.Stopped:
			spec, _ := catalog.Lookup(s.kind)
			focus = strings.TrimSpace(fmt.Sprintf("第 %d/%d 项 %s", i+1, len(r.steps), spec.Title))
		default:
			pending++
		}
	}
	title := r.profile + " · " + status
	if err != nil {
		switch {
		case focus != "":
			title += " · " + focus
		case pending+skipped == len(r.steps):
			title += " · 准备阶段"
		case pending == 0:
			title += " · 收尾阶段"
		}
	}
	duration := "用时不到 1 秒"
	if elapsed >= time.Second {
		duration = "用时 " + daily.FormatDuration(uint64(elapsed/time.Second))
	}
	parts := []string{r.source, duration}
	if len(r.steps) > 0 {
		parts = append(parts, fmt.Sprintf("完成 %d/%d 项", done, len(r.steps)))
	}
	if skipped > 0 {
		label := fmt.Sprintf("跳过 %d 项", skipped)
		if skipped == 1 && skipName != "" {
			label += "（" + skipName + "）"
		}
		parts = append(parts, label)
	}
	if pending > 0 && err != nil {
		parts = append(parts, fmt.Sprintf("未执行 %d 项", pending))
	}
	lines := []string{title, strings.Join(parts, " · ")}
	lines = append(lines, r.combatLines(names)...)
	var extra []string
	if r.recruit > 0 {
		extra = append(extra, fmt.Sprintf("公招识别最高 %d★", r.recruit))
	}
	if shift > 0 {
		extra = append(extra, fmt.Sprintf("基建换班完成（第 %d 班）", shift))
	}
	if len(extra) > 0 {
		lines = append(lines, strings.Join(extra, " · "))
	}
	if event == EventFailed {
		lines = append(lines, "详情请查看运行记录")
	}
	return Notice{event: event, body: strings.Join(lines, "\n")}
}

func (r *Run) combatLines(names map[string]string) []string {
	t := r.combat
	var lines, parts []string
	if t.Times > 0 {
		label := fmt.Sprintf("作战 %d 场", t.Times)
		if len(r.stages) == 1 {
			for stage, count := range r.stages {
				if count == t.Times {
					label = stage + " " + label
				} else {
					label += fmt.Sprintf("（其中 %s×%d）", stage, count)
				}
			}
		} else if len(r.stages) > 1 {
			label += "（" + daily.FormatCounts(r.stages, 3) + "）"
		}
		parts = append(parts, label)
	}
	if t.Sanity > 0 {
		parts = append(parts, fmt.Sprintf("消耗理智 %d", t.Sanity))
	}
	if used := daily.FormatSupplies(t); used != "" {
		parts = append(parts, used)
	}
	if len(parts) > 0 {
		lines = append(lines, strings.Join(parts, " · "))
	}
	if len(t.Drops) > 0 {
		drops := make(map[string]uint64)
		for id, count := range t.Drops {
			if name := names[id]; itemName.MatchString(name) {
				drops[name] += count
			}
		}
		if text := daily.FormatCounts(drops, 4); text != "" {
			lines = append(lines, "掉落 "+text)
		} else {
			lines = append(lines, fmt.Sprintf("掉落 %d 种物品", len(t.Drops)))
		}
	}
	return lines
}
