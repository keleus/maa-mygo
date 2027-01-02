package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/keleus/maa-mygo/internal/client"
	"github.com/keleus/maa-mygo/internal/copilot"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/host"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/update"
	"github.com/keleus/maa-mygo/internal/worker"
)

// A service belongs to the process, not to a window. Device operations stay
// serialized. A separate build may run alongside them using immutable inputs.
type service struct {
	editor  *controller
	runner  worker.Runner
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}
	changes chan struct{}
	wg      sync.WaitGroup
	journal history
	catalog indexes
	viewers *viewerManager
	// I/O and user callbacks run without mu. Scheduler ticks run on one goroutine.
	mu               sync.Mutex
	active           *operation
	prebuiltTarget   string
	waiting          []model.Profile
	revisits         []*rest.Revisit
	closing, editing bool
	foreground       int
	status           Status
	maintenance      maintenance
	lastMinute       time.Time
	release          client.Release
	prepared         *client.Prepared
	autoBlocked      bool
	update           func(context.Context, string, string, string, update.Options, func(string)) error
	performRun       func(context.Context, model.Profile, string, *rest.Revisit, func(string)) error
	performHost      func(context.Context, string, map[string]any) error
}

type operation struct {
	started                       time.Time
	name                          string
	automatic, preempted, stopped bool
	ctx                           context.Context
	cancel                        context.CancelFunc
	done                          chan struct{}
}

func newService(home string, file *store.SettingsFile, settings *model.Settings, runner worker.Runner) *service {
	ctx, cancel := context.WithCancel(context.Background())
	c := &controller{home: home, file: file, saved: settings.Clone()}
	s := &service{editor: c, runner: runner, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), maintenance: make(maintenance), viewers: newViewerManager(), update: update.RunWithOptions, performHost: host.Perform}
	c.verify = func(ctx context.Context, rt store.Runtime, p model.Profile, log func(string)) error {
		if err := copilot.Prepare(ctx, home, p, log); err != nil {
			return err
		}
		return runner.Verify(ctx, rt, p, log)
	}
	s.changes = make(chan struct{}, 1)
	s.journal.notify = s.notify
	s.performRun = s.execute
	s.journal.load(home)
	s.status.Client = "MaaMyGO v" + client.Version
	s.status.Next = nextLabel(settings, time.Now())
	return s
}

func Start(home string, file *store.SettingsFile, settings *model.Settings, runner worker.Runner) (Snapshot, Actions, func()) {
	s := newService(home, file, settings, runner)
	view := s.editor.refresh()
	a := s.editor.actions()
	a.Save = func(v Snapshot) (Snapshot, error) {
		out, err := s.editor.save(v)
		if err == nil {
			s.signal()
		}
		return out, err
	}
	a.Configure = func(edit func(*model.Settings) error) (Snapshot, error) {
		out, err := s.editor.configure(edit)
		if err == nil {
			s.signal()
		}
		return out, err
	}
	a.Verify = func(ctx context.Context, draft Snapshot, id string, log func(string)) error {
		return s.manual(ctx, "verify", log, func(ctx context.Context, log func(string)) error { return s.editor.check(ctx, draft, id, log) })
	}
	a.RunOnce = s.runOnce
	a.Perform = s.perform
	if !store.TestMode() {
		a.RenameAVD = device.RenameAVD
		a.RunningAVDInfo = device.RunningAVDInfo
	}
	a.RunningAVDs = device.RunningAVDs
	a.StartAVD = s.startAVD
	a.ResolveAVD = s.resolveAVD
	a.CreateAVD = s.createAVD
	a.AVDApps = s.avdApps
	a.AVDShortcut = s.avdShortcut
	a.CloseAVD = s.closeAVD
	a.ViewAVD = s.viewAVD
	a.DefaultAVDMode = s.defaultAVDMode
	a.SetDefaultAVDMode = s.setDefaultAVDMode
	a.SetAVDMode = s.setAVDMode
	a.AVDInstanceIcon = s.avdInstanceIcon
	a.SetAVDInstanceIcon = s.setAVDInstanceIcon
	a.AVDLauncher = s.avdLauncher
	a.CheckAPK = s.checkAPK
	a.OpenViewer = s.openViewer
	a.HasAVDIcon = func(profileID string) bool { return device.HasProfileIcon(s.editor.home, profileID) }
	a.Stop = s.stop
	a.Status = s.snapshot
	a.Changes = s.changes
	a.Resume = s.signal
	a.TrimCaches = s.catalog.clear
	a.Editing = func(editing bool) {
		s.mu.Lock()
		changed := s.editing != editing
		s.editing = editing
		s.mu.Unlock()
		if changed {
			s.notify()
			if !editing {
				s.signal()
			}
		}
	}
	a.Results = s.results
	a.Stages = s.stages
	a.ItemNames = func() map[string]string { return s.catalog.stageCatalog(s.editor.home).ItemNames() }
	a.Builtins = s.builtins
	if !store.TestMode() {
		s.wg.Add(1)
		go s.loop()
	}
	return view, a, s.close
}

// Never block a worker or acquire another lock while publishing a change.
func (s *service) notify() {
	select {
	case s.changes <- struct{}{}:
	default:
	}
}

func (s *service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *service) close() {
	s.mu.Lock()
	s.closing = true
	s.cancel()
	if s.active != nil {
		s.active.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	s.viewers.closeAll()
	s.prepared.Close()
}

func (s *service) openViewer(profileID string, control bool) error {
	cfg := s.editor.settings()
	p := cfg.Profiles[cfg.Selected]
	if profileID != "" {
		if idx := slices.IndexFunc(cfg.Profiles, func(item model.Profile) bool { return item.ID == profileID }); idx >= 0 {
			p = cfg.Profiles[idx]
		}
	}
	return s.viewers.open(s.editor.home, s.runner.Binary, p, control)
}

func (s *service) stop() {
	s.mu.Lock()
	if s.active != nil {
		s.active.stopped = true
		s.active.cancel()
	}
	s.mu.Unlock()
}

func (s *service) snapshot() Status {
	s.mu.Lock()
	status := s.status
	status.Busy = s.active != nil || len(s.waiting) > 0
	status.Automatic = s.active != nil && s.active.automatic
	status.CanAutoInstall = status.CanAutoInstall && !status.Busy && !s.editing && !s.status.Restart
	s.mu.Unlock()
	status.Lines, status.Execution = s.journal.snapshot()
	return status
}

var labels = map[string]string{
	"run-once": "临时运行", "run": "执行任务队列", "run-one": "单项运行", "run-from": "从此项运行", "scheduled": "定时运行", "rest": "智能休息",
	"avd-mode": "切换 AVD 显示模式", "avd-instance-icon": "设置 AVD 图标", "avd-launcher": "创建 AVD 快捷方式",
	"avd-start": "启动 AVD", "avd-apps": "读取 AVD 应用", "avd-shortcut": "创建应用快捷方式", "avd-close": "关闭 AVD",
	"resolve-avd": "选择 AVD", "setup-avd": "创建 AVD", "install-apk": "安装游戏 APK",
	"check-apk": "检查游戏 APK", "update-apk": "更新游戏 APK", "apk-settings": "打开游戏内更新设置",
	"avd-icon-extract": "从已安装游戏提取图标", "avd-icon-file": "设置 AVD 窗口图标", "avd-icon-clear": "恢复默认图标",
	"connect": "测试连接", "detect-adb": "检测 ADB", "launch-game": "启动游戏", "verify": "离线验证",
	"check": "检查核心版本", "setup": "安装核心并同步资源", "install": "安装核心", "resources": "同步资源", "rollback": "回退运行库",
	"install-coreml": "安装 Core ML 加速包", "use-official-core": "切回官方核心",
	"check-client": "检查客户端更新", "download-client": "下载客户端", "install-client": "安装客户端",
	"auto-core": "自动更新核心", "auto-resources": "自动同步资源", "auto-client": "自动检查客户端",
	"import": "导入配置", "export": "导出配置", "daily": "作战日报", "import-daily": "导入日报", "import-roster": "导入名册",
	"test-push": "测试推送", "request-notifications": "申请通知权限", "clear-history": "清空记录",
	"copilot-add": "载入作业", "copilot-queue": "加入队列", "copilot-verify": "验证作业", "copilot-run": "运行作业", "copilot-fetch": "补齐作业",
	"recognize": "识别", "video": "录像识别",
}

// beginLocked acquires the only execution slot. A caller must pair it with
// finish even on cancellation or an unsuccessful native process exit.
func (s *service) beginLocked(parent context.Context, name string, automatic bool) *operation {
	ctx, cancel := context.WithCancel(parent)
	op := &operation{started: time.Now(), name: name, automatic: automatic, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	s.active = op
	s.status.Title = labels[name]
	s.notify()
	s.wg.Add(1)
	return op
}

func resultTitle(title string, err error) string {
	switch {
	case errors.Is(err, ErrTemporaryStop):
		title += "已到点停止"
	case errors.Is(err, context.Canceled):
		title += "已取消"
	case errors.Is(err, worker.ErrSkipped):
		title += " · 今日无适用任务"
	case err != nil:
		title += "失败 · " + err.Error()
	default:
		title += "完成"
	}
	return title
}

func (s *service) finish(op *operation, err error) {
	title := resultTitle(labels[op.name], err)
	if op.name != "clear-history" {
		s.journal.finish(title, op.started)
		if queueAction(op.name) {
			s.journal.endRun(err)
		}
	}
	op.cancel()
	s.mu.Lock()
	if op.stopped && (op.automatic || op.name == "check" || op.name == "download-client") {
		// A download can span the start of a timer's preflight window. Count
		// an explicit Stop at completion even if due() erased its start time.
		s.maintenance.stopped(op.name, time.Now())
		if op.name == "download-client" {
			s.autoBlocked = true
		}
	} else if op.preempted {
		s.maintenance.deferAction(op.name)
	}
	s.status.Title = title
	s.active = nil
	s.status.Completed++
	s.notify()
	close(op.done)
	s.mu.Unlock()
	s.signal()
	s.wg.Done()
}

// A manual request can take priority over automatic maintenance. It waits for
// the previous updater to finish cleaning its stage before reading the active
// installation. A second manual run cannot interrupt an unrelated operation.
func (s *service) acquire(ctx context.Context, name string) (*operation, error) {
	s.mu.Lock()
	s.foreground++
	defer func() { s.foreground--; s.mu.Unlock() }()
	for {
		if s.closing || s.status.Restart {
			return nil, errors.New("客户端正在退出")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(s.waiting) != 0 {
			return nil, errors.New("定时任务正在排队，请稍后重试")
		}
		if s.active == nil {
			s.maintenance.started(name, time.Now())
			return s.beginLocked(ctx, name, false), nil
		}
		previous := s.active
		if !previous.automatic {
			return nil, errors.New("已有操作正在进行，请先停止或等待完成")
		}
		previous.preempted = true
		previous.cancel()
		s.mu.Unlock()
		select {
		case <-previous.done:
		case <-ctx.Done():
		}
		s.mu.Lock()
	}
}

func (s *service) manual(ctx context.Context, name string, report func(string), fn func(context.Context, func(string)) error) (err error) {
	op, err := s.acquire(ctx, name)
	if err != nil {
		return err
	}
	defer func() {
		s.finish(op, err)
		if errors.Is(err, worker.ErrSkipped) {
			err = nil
		}
	}()
	log := s.journal.logger(report)
	if name != "clear-history" && !queueAction(name) {
		s.journal.record("开始 · " + labels[name])
	}
	err = fn(op.ctx, log)
	if errors.Is(err, worker.ErrSkipped) {
		log("本次没有符合计划的任务，未触发完成后动作")
	}
	return err
}

func (s *service) updateRuntime(ctx context.Context, name string, cfg *model.Settings, log func(string)) error {
	return s.update(ctx, s.editor.home, name, cfg.CoreChannel, update.Options{}, log)
}

func (s *service) perform(ctx context.Context, name, arg string, log func(string)) error {
	if _, ok := labels[name]; !ok {
		return fmt.Errorf("不支持的操作 %q", name)
	}
	return s.manual(ctx, name, log, func(ctx context.Context, log func(string)) error {
		cfg := s.editor.settings()
		p := cfg.Profiles[cfg.Selected]
		switch name {
		case "run", "run-one", "run-from", "connect", "launch-game":
			mode := map[string]string{"run": "Queue", "run-one": "Run", "run-from": "Run", "connect": "Connect", "launch-game": "LaunchGame"}[name]
			if name == "run-one" || name == "run-from" {
				index := p.TaskIndex(arg)
				if index < 0 {
					return errors.New("任务已被删除")
				}
				p.Tasks = slices.Clone(p.Tasks[index:])
				if name == "run-one" {
					p.Tasks = p.Tasks[:1]
				}
				p.Tasks[0].Enabled = true
				p.Timers = nil
				p.AfterQueue = nil
			}
			if queueAction(name) {
				s.journal.beginRun(p, name)
			}
			return s.performRun(ctx, p, mode, nil, log)
		case "check", "setup", "install", "resources", "rollback", "install-coreml", "use-official-core":
			if store.TestMode() && name != "rollback" && name != "use-official-core" {
				return errors.New("测试模式禁止联网更新运行库")
			}
			if err := s.updateRuntime(ctx, name, cfg, log); err != nil {
				return err
			}
			if (name == "setup" || name == "install") && cfg.Onboarding != "complete" {
				_, err := s.editor.configure(func(next *model.Settings) error { next.Onboarding = "complete"; return nil })
				return err
			}
			return nil
		case "check-client", "download-client", "install-client":
			return s.clientAction(ctx, name, arg, log)
		case "clear-history":
			return s.journal.clear()
		default:
			return s.tool(ctx, cfg, p, name, arg, log)
		}
	})
}

func (s *service) viewAVD(t device.AVDTarget, control bool) error {
	// Reuse the matching profile's game icon, region and viewer when possible.
	cfg := s.editor.settings()
	if p := cfg.Profiles[cfg.Selected]; p.Device["avd_name"] == t.Name && p.Device["address"] == t.Address && p.Device["adb"] == t.ADB {
		return s.viewers.open(s.editor.home, s.runner.Binary, p, control)
	}
	p := model.BlankProfile(t.Name)
	p.ID = "avd-" + t.Name
	p.Device["avd_name"], p.Device["address"], p.Device["adb"] = t.Name, t.Address, t.ADB
	return s.viewers.open(s.editor.home, s.runner.Binary, p, control)
}
