package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/workbench"
)

var actionNames = map[string]string{
	"install-coreml": "安装 Core ML 加速包", "use-official-core": "切回官方核心",
	"copilot-add": "载入作业", "copilot-run": "自动战斗", "copilot-verify": "验证作业",
	"copilot-fetch": "补齐作业", "copilot-queue": "加入任务队列", "recognize": "单次识别",
	"import-roster": "导入干员名册", "video": "识别录像", "import-daily": "导入日报", "clear-history": "清空运行记录",
	"run-once": "临时运行", "run": "运行队列", "run-one": "运行单项", "run-from": "从此项运行",
	"avd-mode": "切换 AVD 显示模式", "avd-instance-icon": "设置 AVD 图标", "avd-launcher": "创建 AVD 快捷方式",
	"avd-start": "启动 AVD", "avd-apps": "读取 AVD 应用", "avd-shortcut": "创建应用快捷方式", "avd-close": "关闭 AVD",
	"resolve-avd": "选择 AVD", "setup-avd": "创建 AVD", "install-apk": "安装游戏 APK",
	"check-apk": "检查游戏 APK", "update-apk": "更新游戏 APK", "apk-settings": "打开游戏内更新设置",
	"avd-icon-extract": "从已安装游戏提取图标", "avd-icon-file": "设置 AVD 窗口图标", "avd-icon-clear": "恢复默认图标",
	"connect": "测试连接", "detect-adb": "检测 ADB", "launch-game": "启动游戏",
	"check": "检查核心与资源更新", "setup": "安装核心并同步资源", "install": "安装核心",
	"resources": "同步资源", "rollback": "回退核心", "check-client": "检查客户端更新",
	"download-client": "下载客户端", "install-client": "安装客户端",
	"import": "导入配置", "export": "导出配置", "daily": "统计运行情况", "test-push": "发送测试推送", "request-notifications": "申请通知权限",
}

func (a *desktop) verify(taskID string) {
	doc := a.doc.Peek()
	if a.queueBlocked() || !doc.base.CoreReady || a.actions.Verify == nil || a.composing != nil {
		return
	}
	draft, err := doc.snapshot(&taskID)
	if err != nil {
		a.fail(err)
		return
	}
	scope := "已启用的队列"
	if taskID != "" {
		q := doc.queue()
		q.selected.Set(taskID)
		draft.TaskID = taskID
		scope = q.current().title()
	}
	verify := a.actions.Verify
	a.start("verify", "正在离线验证 · "+scope, "离线验证通过 · "+scope,
		func(ctx context.Context, log func(string)) error { return verify(ctx, draft, taskID, log) })
}

func (a *desktop) perform(action, argument string) {
	if a.actions.Perform == nil || a.composing != nil || a.queueBlocked() {
		return
	}
	doc := a.doc.Peek()
	switch action {
	case "run", "run-one", "run-from":
		if !doc.base.CoreReady || doc.queue() == nil {
			return
		}
		if action != "run" {
			doc.queue().selected.Set(argument)
			if doc.queue().current() == nil {
				a.fail(errors.New("未找到任务"))
				return
			}
		}
	}
	if !a.savePending() {
		return
	}
	if action == "daily" {
		a.historyQuery.Set("")
		a.page.Set(historyPage)
	}
	perform := a.actions.Perform
	name := actionNames[action]
	success := name + "完成"
	a.start(action, "正在"+name+"…", success, func(ctx context.Context, log func(string)) error {
		return perform(ctx, action, argument, log)
	})
}

// One operation owns its context and progress callbacks. A queued log message
// cannot overwrite the result of a later operation or survive window disposal.
func (a *desktop) start(action, starting, success string, run func(context.Context, func(string)) error) {
	a.startThen(action, starting, success, run, nil)
}

func (a *desktop) startThen(action, starting, success string, run func(context.Context, func(string)) error, done func()) {
	ctx, cancel := context.WithCancel(context.Background())
	// A manual version check is read-only. Wait off the UI thread for it
	// to release the service slot before starting a replacement operation.
	previous := a.job.Peek()
	if previous != nil {
		previous.cancel()
	}
	job := &operation{action: action, cancel: cancel, done: make(chan struct{})}
	a.job.Set(job)
	a.syncTrayIcon()
	a.status.Set(message{text: starting})
	post, refresh := ui.Current().Post, a.actions.Refresh
	go func() {
		defer close(job.done)
		if previous != nil {
			<-previous.done
		}
		err := run(ctx, func(line string) {
			if line = strings.TrimSpace(line); line != "" && ctx.Err() == nil {
				post(func() {
					if a.job.Peek() == job && !a.stopping.Peek() {
						a.status.Set(message{text: line})
					}
				})
			}
		})
		var snapshot *workbench.Snapshot
		if action != "verify" && refresh != nil {
			current := refresh()
			snapshot = &current
		}
		post(func() {
			defer cancel()
			if a.job.Peek() != job {
				return
			}
			a.job.Set(nil)
			a.stopping.Set(false)
			if snapshot != nil && !a.editing() {
				a.doc.Set(load(*snapshot))
				a.syncTray()
			}
			if a.actions.Status != nil {
				a.live.Set(a.actions.Status())
			}
			a.syncTrayIcon()
			if action == "run-once" || action == "run" || action == "run-one" || action == "run-from" || action == "copilot-run" {
				a.followExecution(true)
			}
			name := actionNames[action]
			if action == "verify" {
				name = "验证"
			}
			switch {
			case errors.Is(err, workbench.ErrTemporaryStop):
				a.status.Set(message{text: "临时运行已到点停止"})
			case ctx.Err() != nil || errors.Is(err, context.Canceled):
				a.status.Set(message{text: "已取消" + name})
			case err != nil:
				a.fail(fmt.Errorf("%s失败 · %w", name, err))
			default:
				if action == "copilot-add" {
					a.jobSource.Set("")
				}
				if action == "copilot-queue" {
					a.page.Set(queuePage)
				}
				a.status.Set(message{text: success})
				if done != nil && !a.closeAfterStop && !a.quitting {
					done()
				}
			}
			a.afterStatus()
		})
	}()
}

func (a *desktop) stop() {
	if !a.busy() || a.stopping.Peek() {
		return
	}
	a.stopping.Set(true)
	a.status.Set(message{text: "正在停止…"})
	job := a.job.Peek()
	// Let the service record explicit cancellation before cancelling the
	// parent context. Otherwise a check can finish and schedule a retry first.
	if a.actions.Stop != nil && (job == nil || job.action != "verify") {
		a.actions.Stop()
	}
	if job != nil {
		job.cancel()
	}
}

// listen belongs to the application, so automatic installs and restarts
// continue even after a clean resident window has released its renderer.
func (a *desktop) listen() {
	changes := a.actions.Changes
	if changes == nil {
		return
	}
	done := make(chan struct{})
	mygo.App.OnQuit(func() { close(done) })
	go func() {
		for {
			select {
			case <-done:
				return
			case _, ok := <-changes:
				if !ok {
					return
				}
				mygo.RunOnMain(a.statusChanged)
			}
		}
	}()
}

func (a *desktop) statusChanged() {
	if a.post != nil {
		a.post(func() { a.readStatus(); a.afterStatus() })
		return
	}
	a.readStatus()
	now := a.live.Peek()
	if a.quitting || a.busy() {
		return
	}
	if now.Restart {
		mygo.App.Quit()
		return
	}
	if !now.CanAutoInstall {
		a.autoRequested = false
	}
	if now.CanAutoInstall && !a.autoRequested && a.actions.Perform != nil {
		a.autoRequested = true
		go a.actions.Perform(context.Background(), "install-client", "auto", nil)
	}
}

func (a *desktop) readStatus() {
	if a.actions.Status == nil {
		return
	}
	before, now := a.live.Peek(), a.actions.Status()
	a.live.Set(now)
	if a.job.Peek() == nil && now.Completed != before.Completed && now.Busy {
		// An automatic follow-up may start before the idle frame is observed.
		a.stopping.Set(false)
	}
	a.syncTrayIcon()
	if a.job.Peek() == nil && !now.Busy && (before.Busy || before.Completed != now.Completed || before.Next != now.Next) {
		a.refreshing = true
	}
}

func (a *desktop) observeStatus(c *ui.Context, dirty *ui.Memo[bool]) {
	if a.actions.Status == nil && a.actions.Editing == nil {
		return
	}
	editing := false
	// IME and native overlays change during a frame. This hook does not
	// schedule frames and only publishes transitions.
	ui.AfterFrame(func() {
		next := a.composing != nil || a.modal() || dirty.Get() || c.FocusInOverlay() || c.PopoverMenuOpen()
		if editing != next {
			editing = next
			if a.actions.Editing != nil {
				a.actions.Editing(editing)
			}
			if !editing {
				c.Post(a.afterStatus)
			}
		}
	})
	// Cover updates between newDesktop and the first frame.
	c.Post(func() { a.readStatus(); a.afterStatus() })
}

func (a *desktop) afterStatus() {
	a.followExecution(false)
	status := a.live.Peek()
	if a.busy() {
		return
	}
	// Busy temporarily suppresses CanAutoInstall, even for the same offer.
	// Re-arm only after the service has cleared it while idle.
	if !status.CanAutoInstall {
		a.autoRequested = false
	}
	if a.stopping.Peek() {
		a.status.Set(message{text: "已停止"})
	}
	a.stopping.Set(false)
	if a.closeAfterStop {
		a.closeAfterStop = false
		a.finishClose()
		return
	}
	if a.editing() || ui.Current().FocusInOverlay() || ui.Current().PopoverMenuOpen() {
		return
	}
	if status.Restart && a.win != nil {
		mygo.App.Quit()
		return
	}
	if a.refreshing && a.actions.Refresh != nil {
		a.refreshing = false
		a.doc.Set(load(a.actions.Refresh()))
		a.syncTray()
	}
	if a.resident && a.win != nil && !a.quitting && a.tray != nil {
		// Let the current view callback unwind before detaching its context.
		w := a.win
		go mygo.RunOnMain(func() {
			if a.win == w && a.resident && !a.quitting && a.tray != nil && !a.busy() && !a.editing() {
				w.Close()
			}
		})
	}
	if status.CanAutoInstall && !a.autoRequested && a.actions.Perform != nil {
		a.autoRequested = true
		a.perform("install-client", "auto")
	}
}
