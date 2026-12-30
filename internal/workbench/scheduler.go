package workbench

import (
	"slices"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/calendar"
	"github.com/keleus/maa-mygo/internal/host"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/schedule"
	"github.com/keleus/maa-mygo/internal/store"
)

type maintenance map[string]time.Time

func (m maintenance) deferAction(name string) { delete(m, name) }

// Skip only the current cycle. A timer or a normal interval can make the
// checks due again. Unrelated checks with their own deadlines keep them.
func (m maintenance) stopped(name string, now time.Time) {
	if name == "check" {
		name = "auto-core"
	}
	m.started(name, now)
	for key, last := range m {
		if last.IsZero() {
			m[key] = now
		}
	}
}

func (m maintenance) started(name string, now time.Time) {
	switch name {
	case "install-coreml":
		m[name] = now
	case "setup":
		m["auto-core"], m["auto-resources"] = now, now
	case "install", "auto-core":
		m["auto-core"] = now
	case "resources", "auto-resources":
		m["auto-resources"] = now
	case "check-client", "auto-client":
		m["auto-client"] = now
	}
}

func (m maintenance) due(cfg *model.Settings, now time.Time, ready, compiling bool) string {
	if cfg.Onboarding != "complete" {
		return ""
	}
	next, _, ok := schedule.Next(cfg, now)
	lead := next.Add(-time.Duration(cfg.UpdateLeadMinutes) * time.Minute)
	var first string
	for _, check := range []struct {
		name    string
		enabled bool
	}{
		{"auto-core", ready && cfg.AutoCore}, {"auto-resources", ready && cfg.AutoResource}, {"auto-client", cfg.AutoClient},
	} {
		if !check.enabled {
			continue
		}
		last := m[check.name]
		if last.IsZero() || last.After(now) || now.Sub(last) >= time.Duration(cfg.UpdateHours)*time.Hour ||
			(ok && now.Before(next) && !now.Before(lead) && last.Before(lead)) {
			m[check.name] = time.Time{} // pending in this maintenance cycle
			// Keep preflight checks due even when a build spans the timer.
			// Runtime writers share its lock. Wait for the compiler's wake-up
			// without occupying the device queue or blocking client checks.
			if first == "" && (!compiling || check.name == "auto-client") {
				first = check.name
			}
		}
	}
	return first
}

func nextLabel(cfg *model.Settings, now time.Time) string {
	if at, name, ok := schedule.Next(cfg, now); ok {
		return at.Format("01-02 15:04") + " · " + name
	}
	return "暂无定时"
}

func (s *service) loop() {
	defer s.wg.Done()
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for s.ctx.Err() == nil {
		deadline := s.tick(time.Now())
		timer.Reset(time.Until(deadline))
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
		case <-s.wake:
		}
	}
}

func (s *service) claim(now time.Time) ([]model.Profile, *model.Settings, bool) {
	c := s.editor
	c.mu.Lock()
	// Claim, configure and save only replace settings with detached copies.
	// No nested data in this read-only snapshot is modified after publication.
	jobs, err := schedule.Claim(c.saved, now, c.file.Save)
	cfg := *c.saved
	c.mu.Unlock()
	if err != nil {
		s.journal.record("定时状态保存失败，本次未运行 · " + err.Error())
		jobs = nil
	}
	if minute := now.Truncate(time.Minute); !s.lastMinute.Equal(minute) {
		s.lastMinute = minute
		for _, p := range cfg.Profiles {
			if msg, ok := schedule.Reminder(p, now); ok {
				s.journal.record(msg)
				if p.Notify && !store.TestMode() {
					s.wg.Add(1)
					go func() { defer s.wg.Done(); _ = host.Notify(s.ctx, msg) }()
				}
			}
		}
	}
	return jobs, &cfg, err != nil
}

func applicable(home string, layers []string, p model.Profile, now time.Time) bool {
	if len(layers) == 0 {
		return false
	}
	preview := p.Clone()
	calendar.Apply(layers, &preview, now, nil)
	return slices.ContainsFunc(preview.Tasks, func(t model.Task) bool {
		return t.Enabled && (t.Kind != "UserDataUpdate" || len(plan.UserDataTasks(home, preview, t, now)) > 0)
	})
}

func (s *service) enqueue(jobs []model.Profile, layers []string, now time.Time) {
	front := 0
	for _, p := range jobs {
		if p.ScheduledStart == "interrupt" && !applicable(s.editor.home, layers, p, now) {
			s.journal.record("今日无适用任务或运行库不可用，保留当前队列 · " + p.Name)
			continue
		}
		s.mu.Lock()
		active := s.active
		busy := len(s.waiting) > 0 || active != nil && !active.automatic
		if busy && p.ScheduledStart == "skip" {
			s.mu.Unlock()
			s.journal.record("已按忙时策略跳过 · " + p.Name)
			continue
		}
		if p.ScheduledStart == "interrupt" {
			s.waiting = slices.Insert(s.waiting, front, p)
			front++
			if active != nil && slices.Contains([]string{"run", "run-one", "run-from", "scheduled", "rest", "copilot-run"}, active.name) {
				active.cancel()
			}
		} else {
			s.waiting = append(s.waiting, p)
		}
		if active != nil && active.automatic {
			active.preempted = true
			active.cancel()
		}
		s.mu.Unlock()
	}
}

// Timers and reminder labels have minute resolution. A revisit or maintenance
// deadline may be earlier. Saves, worker completion and system resume wake us.
func (s *service) tick(now time.Time) (deadline time.Time) {
	deadline = now.Truncate(time.Minute).Add(time.Minute)
	earlier := func(at time.Time) {
		if at.After(now) && at.Before(deadline) {
			deadline = at
		}
	}
	s.catalog.expire(now)
	s.journal.expire(now)
	s.mu.Lock()
	completed := s.status.Completed
	skip := s.closing || s.status.Restart || s.active != nil && s.active.name == "install-client"
	s.mu.Unlock()
	if skip {
		return
	}
	jobs, cfg, retry := s.claim(now)
	if retry {
		earlier(now.Add(5 * time.Second))
	}
	var layers []string
	var firstBuild bool
	var prebuiltTarget string
	if cfg.Onboarding == "complete" && (cfg.AutoCore || cfg.AutoResource || cfg.AutoCoreML || cfg.AutoPrebuilt) ||
		slices.ContainsFunc(jobs, func(p model.Profile) bool { return p.ScheduledStart == "interrupt" }) {
		if state, err := store.ReadInstallation(s.editor.home); err == nil {
			layers, err = state.Active.Layers(s.editor.home)
			if err == nil && cfg.Onboarding == "complete" && cfg.AutoPrebuilt && state.Active.CIRun != nil &&
				(state.Active.Core == state.Active.OfficialCore() || strings.HasSuffix(state.Active.Core, store.LegacyCoreMLSuffix)) && (!cfg.AutoCore || cfg.CoreChannel == "alpha") {
				prebuiltTarget = state.Active.Core
			}
			firstBuild = err == nil && cfg.Onboarding == "complete" && cfg.AutoCoreML &&
				state.Active.CIRun != nil && !state.HasBuiltCoreML() &&
				(!cfg.AutoCore || cfg.CoreChannel == "alpha")
		}
	}
	s.enqueue(jobs, layers, now)
	s.mu.Lock()
	defer s.mu.Unlock()
	// A completion signals a fresh tick. Do not let the old timestamp
	// invalidate Stop or start maintenance against a stale installation.
	if s.closing || s.status.Restart || completed != s.status.Completed {
		return
	}
	if !cfg.AutoCoreML {
		s.initialCompileTried = false
	}
	prevNext, prevAuto := s.status.Next, s.status.CanAutoInstall
	defer func() {
		if prevNext != s.status.Next || prevAuto != s.status.CanAutoInstall {
			s.notify()
		}
	}()
	s.status.Next = nextLabel(cfg, now)
	due := s.maintenance.due(cfg, now, len(layers) > 0, s.build != nil)
	// A package can be published later than its official Alpha. Retry at
	// the configured interval, or immediately when a different Alpha arrives.
	if prebuiltTarget != s.prebuiltTarget {
		s.prebuiltTarget = prebuiltTarget
		delete(s.maintenance, "install-coreml")
	}
	if prebuiltTarget != "" && s.build == nil {
		last := s.maintenance["install-coreml"]
		retryAt := last.Add(time.Duration(cfg.UpdateHours) * time.Hour)
		if due == "" && (last.After(now) || !now.Before(retryAt)) {
			due = "install-coreml"
		}
		earlier(retryAt)
	}
	s.revisits = slices.DeleteFunc(s.revisits, func(r *rest.Revisit) bool {
		_, _, ok := r.Source(cfg, now)
		return !ok || !r.Plan.AvoidTimers(cfg, now)
	})
	slices.SortStableFunc(s.revisits, func(a, b *rest.Revisit) int { return a.Plan.At.Compare(b.Plan.At) })
	if len(s.revisits) > 0 {
		r := s.revisits[0]
		earlier(r.Plan.At)
		if at, _, ok := schedule.Next(cfg, now); !ok || r.Plan.At.Before(at) {
			s.status.Next = r.Plan.At.Local().Format("01-02 15:04") + " · 智能休息"
		}
	}
	auto := cfg.Onboarding == "complete" && cfg.AutoClient && cfg.AutoInstallClient && !s.autoBlocked
	s.status.CanAutoInstall = auto && s.build == nil && s.prepared != nil && len(s.revisits) == 0 && !imminent(cfg, now)
	if s.active != nil || s.foreground > 0 {
		return
	}
	if cfg.Onboarding == "complete" {
		for name, last := range s.maintenance {
			if name == "auto-core" && cfg.AutoCore || name == "auto-resources" && cfg.AutoResource || name == "auto-client" && cfg.AutoClient {
				earlier(last.Add(time.Duration(cfg.UpdateHours) * time.Hour))
			}
		}
	}
	var p model.Profile
	var visit *rest.Revisit
	name := due
	switch {
	case len(s.waiting) > 0:
		p, s.waiting = s.waiting[0], s.waiting[1:]
		name = "scheduled"
	case len(s.revisits) > 0 && !now.Before(s.revisits[0].Plan.At):
		visit, s.revisits = s.revisits[0], s.revisits[1:]
		var ok bool
		if p, ok = visit.Job(cfg, now); !ok {
			return
		}
		name = "rest"
	case firstBuild && !s.initialCompileTried && s.build == nil &&
		(name == "" || name == "auto-client"):
		// Wait for pending runtime updates, but never require them to succeed.
		_ = s.startCompileLocked(true)
		if name == "" {
			return
		}
	case name == "" && auto && s.prepared == nil && s.release.Downloadable() && !s.editing:
		name = "download-client"
	case name == "":
		return
	}
	op := s.beginLocked(s.ctx, name, name != "scheduled" && name != "rest")
	s.maintenance.started(name, now)
	go s.background(op, cfg, p, visit)
	return
}

func (s *service) background(op *operation, cfg *model.Settings, p model.Profile, visit *rest.Revisit) {
	var err error
	defer func() { s.finish(op, err) }()
	log := s.journal.jobLine
	if op.name == "scheduled" {
		s.journal.beginRun(p, op.name)
	} else {
		log("开始 · " + labels[op.name])
	}
	switch op.name {
	case "scheduled":
		err = s.performRun(op.ctx, p, "Scheduled", nil, log)
	case "rest":
		err = s.performRun(op.ctx, p, "Rest", visit, log)
	case "auto-client", "download-client":
		err = s.clientAction(op.ctx, op.name, "auto", log)
	default:
		err = s.updateRuntime(op.ctx, op.name, cfg, log)
	}
}

func imminent(cfg *model.Settings, now time.Time) bool {
	at, _, ok := schedule.Next(cfg, now)
	return ok && !at.After(now.Add(time.Minute))
}
