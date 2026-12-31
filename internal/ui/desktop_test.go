package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

// The fake keeps all settings and worker requests in memory. No tests here
// dispatch to a device, contact release servers, or touch a real scheduler.
type fakeService struct {
	settings *model.Settings
	status   workbench.Status
	ready    bool
	requests chan string
	failure  error
}

func newService() *fakeService {
	return &fakeService{
		settings: model.Default(), ready: true, requests: make(chan string, 20),
		status: workbench.Status{Client: "MaaMyGO · v1.2", Lines: []string{"昨天 · 基建完成", "今天 · 已连接设备"}},
	}
}

func (b *fakeService) snapshot() workbench.Snapshot {
	settings := b.settings.Clone()
	snap := workbench.Snapshot{Settings: settings, Selected: settings.Selected, Dark: settings.Dark, CoreReady: b.ready, CoreLabel: "稳定版 · v6.23.5"}
	if !b.ready {
		snap.CoreLabel = ""
		snap.CoreError = "尚未安装核心"
	}
	for i, p := range settings.Profiles {
		q := workbench.Profile{ID: p.ID, Name: p.Name}
		for _, task := range p.Tasks {
			q.Tasks = append(q.Tasks, workbench.Task{ID: task.ID, Kind: task.Kind, Enabled: task.Enabled, Name: task.Name, Days: task.Days, Params: task.Clone().Params})
		}
		snap.Profiles = append(snap.Profiles, q)
		if i == settings.Selected && len(p.Tasks) > 0 {
			snap.TaskID = p.Tasks[0].ID
		}
	}
	for _, spec := range catalog.Specs() {
		snap.Kinds = append(snap.Kinds, workbench.Kind{ID: spec.Kind, Name: spec.Title, Description: spec.Hint, Defaults: model.DraftTask(spec.Kind).Params})
	}
	return snap
}

func (b *fakeService) actions() workbench.Actions {
	return workbench.Actions{
		NewID: model.NewID, Refresh: b.snapshot,
		Status: func() workbench.Status { return b.status },
		Save: func(v workbench.Snapshot) (workbench.Snapshot, error) {
			b.settings.Selected, b.settings.Dark = v.Selected, v.Dark
			for i, p := range v.Profiles {
				b.settings.Profiles[i].Tasks = nil
				for _, t := range p.Tasks {
					b.settings.Profiles[i].Tasks = append(b.settings.Profiles[i].Tasks, model.Task{
						ID: t.ID, Kind: t.Kind, Name: t.Name, Enabled: t.Enabled, Days: t.Days, Params: t.Params,
					})
				}
			}
			return b.snapshot(), nil
		},
		Configure: func(edit func(*model.Settings) error) (workbench.Snapshot, error) {
			if b.failure != nil {
				return workbench.Snapshot{}, b.failure
			}
			next := b.settings.Clone()
			if err := edit(next); err != nil {
				return workbench.Snapshot{}, err
			}
			if err := next.Validate(); err != nil {
				return workbench.Snapshot{}, err
			}
			b.settings = next
			return b.snapshot(), nil
		},
		Perform: func(ctx context.Context, action, arg string, log func(string)) error {
			log("操作进度")
			b.requests <- action + " " + arg
			return nil
		},
	}
}

func (b *fakeService) expect(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-b.requests:
		if got != want {
			t.Fatalf("request = %q, want %q", got, want)
		}
	default:
		t.Fatalf("missing %q", want)
	}
}

func TestCoreMLRequiresConfirmationAndSupportsOfficialSwitch(t *testing.T) {
	b := newService()
	b.settings.CoreChannel = "alpha"
	view := b.snapshot()
	view.AlphaReady, view.CoreMLActive = true, true
	view.CoreLabel = "内测版 #42 · 本机 Core ML"
	actions := b.actions()
	actions.Refresh = func() workbench.Snapshot { return view }
	a, tt := mount(t, view, actions)
	click(t, tt, "更新中心")
	a.live.Set(workbench.Status{Compiling: true, CompileMessage: "6/7 · 离线回放中"})
	tt.Frame()
	if !tt.HasText("6/7 · 离线回放中") || !tt.HasText("取消编译") || !tt.HasText("运行队列") || tt.HasExactText("停止") {
		t.Fatal("automatic builds need visible stages and cancellation")
	}
	a.live.Set(workbench.Status{Compiling: true, CompileDone: 42, CompileTotal: 280})
	tt.Frame()
	if !tt.HasText("编译与链接 · 42 / 280") {
		t.Fatal("missing live compile progress")
	}
	a.live.Set(workbench.Status{Busy: true, CompileResult: "Core ML 后台编译失败 · 回放未通过"})
	tt.Frame()
	if !tt.HasText("回放未通过") || tt.HasText("取消编译") || !tt.HasExactText("停止") {
		t.Fatal("build failure must remain visible during an unrelated task")
	}
	a.live.Set(b.status)
	tt.Frame()
	click(t, tt, "下载加速包")
	click(t, tt, "取消")
	if len(b.requests) != 0 {
		t.Fatal("unexpected download before confirmation")
	}
	click(t, tt, "自动下载加速包")
	click(t, tt, "下载加速包")
	click(t, tt, "下载并安装")
	waitForCheck(t, a, tt)
	b.expect(t, "install-coreml ")
	if !b.settings.AutoPrebuilt || b.settings.AutoCoreML {
		t.Fatal("prebuilt download selected the wrong automation")
	}
	click(t, tt, "在本机编译")
	click(t, tt, "取消")
	if len(b.requests) != 0 {
		t.Fatal("unexpected build before confirmation")
	}
	click(t, tt, "在本机编译")
	click(t, tt, "开始编译")
	waitForCheck(t, a, tt)
	b.expect(t, "build-coreml ")
	click(t, tt, "切回官方核心")
	waitForCheck(t, a, tt)
	b.expect(t, "use-official-core ")
}

func TestCoreMLControlsAcrossLayouts(t *testing.T) {
	b := newService()
	b.settings.CoreChannel = "alpha"
	view := b.snapshot()
	view.AlphaReady, view.CoreMLActive = true, true
	view.CoreLabel = "内测版 #19806 · v6.24.0-beta.1-4-g1b4a608889 · 本机 Core ML"
	actions := b.actions()
	stops, cancels := 0, 0
	actions.Stop = func() { stops++ }
	actions.CancelCompile = func() { cancels++ }
	a, tt := mount(t, view, actions)
	click(t, tt, "更新中心")
	tt.SetTitleBar(ui.TitleBar{Left: 80, Height: 66, Bottom: 40})
	for _, width := range []float32{1060, 900, 360} {
		tt.Resize(width, 600)
		checkWidth(t, tt, width)
		a.live.Set(workbench.Status{Compiling: true, CompileDone: 42, CompileTotal: 280})
		tt.Frame()
		checkWidth(t, tt, width)
		if !tt.HasText("编译与链接 · 42 / 280") || !tt.HasText("取消编译") {
			t.Errorf("missing automatic build progress or cancellation at %g", width)
		}
		a.live.Set(b.status)
		tt.Frame()
	}
	click(t, tt, "在本机编译")
	checkWidth(t, tt, 360)
	click(t, tt, "取消")
	a.live.Set(workbench.Status{Busy: true, Compiling: true, CompileMessage: "6/7 · 离线回放中"})
	tt.Frame()
	click(t, tt, "取消编译")
	if stops != 0 || cancels != 1 || len(b.requests) != 0 {
		t.Fatal("expected only the running build to be cancelled")
	}
	click(t, tt, "停止")
	if stops != 1 || cancels != 1 {
		t.Fatal("stopping a task must not cancel the build")
	}
}

func TestProductionDeviceAndUpdates(t *testing.T) {
	b := newService()
	b.ready = false
	b.status.CanInstall = true
	a, tt := mount(t, b.snapshot(), b.actions())
	if !tt.HasText("安装核心并同步资源") || !tt.HasText("MaaMyGO") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "内测版 Alpha")
	if !tt.HasText("自动在本机编译") || tt.HasExactText("在本机编译") {
		t.Fatal("need installed Alpha before compiling")
	}
	click(t, tt, "自动在本机编译")
	click(t, tt, "按所选渠道自动更新 MaaCore")
	click(t, tt, "安装核心并同步资源")
	waitForCheck(t, a, tt)
	b.expect(t, "setup ")
	if b.settings.CoreChannel != "alpha" || !b.settings.AutoCore || !b.settings.AutoCoreML {
		t.Fatal("setup ignored saved channel or automatic updates")
	}
	click(t, tt, "安装并重启")
	click(t, tt, "取消")
	if len(b.requests) != 0 {
		t.Fatal("installation was not confirmed")
	}
	click(t, tt, "安装并重启")
	click(t, tt, "确认安装")
	waitForCheck(t, a, tt)
	b.expect(t, "install-client confirm")
	click(t, tt, "设备连接")
	replace(t, tt, "连接地址或设备序列号", "emulator-5554")
	replace(t, tt, "ADB 可执行文件", "/opt/adb")
	click(t, tt, "PlayCover")
	if !tt.HasText("系统屏幕捕捉") {
		t.Fatal(tt.Texts())
	}
	click(t, tt, "MaaTouch")
	click(t, tt, "日服")
	replace(t, tt, "AVD 名称", "Arknights_CN")
	click(t, tt, "在后台启动模拟器")
	click(t, tt, "检测 ADB")
	waitForCheck(t, a, tt)
	b.expect(t, "detect-adb ")
	d := b.settings.Profiles[0].Device
	if d["address"] != "emulator-5554" || d["adb"] != "/opt/adb" || d["client"] != "YoStarJP" || d["avd_name"] != "Arknights_CN" || d["launch_hidden"] != true {
		t.Fatal("device edits lost")
	}
}

func TestProductionTimerScopeAndConcurrentClaim(t *testing.T) {
	b := newService()
	p := &b.settings.Profiles[0]
	p.Timers[0].Enabled = true
	p.Timers[0].Once = true
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "定时计划")
	click(t, tt, "编辑第 1 个定时")
	replace(t, tt, "定时时间", "25:00")
	click(t, tt, "保存定时")
	if a.timerEdit.Peek() == nil || !tt.HasText("HH:MM") {
		t.Fatal("invalid time accepted", tt.Texts())
	}
	replace(t, tt, "定时时间", "10:30")
	click(t, tt, "工作日")
	click(t, tt, "只运行指定任务")
	click(t, tt, a.timerEdit.Peek().tasks[0].label)
	date := "2026-12-18"
	p.Timers[0].Enabled = false
	p.Timers[0].Last = &date
	click(t, tt, "保存定时")
	got := b.settings.Profiles[0].Timers[0]
	if got.Time != "10:30" || got.Enabled || got.Last == nil || *got.Last != date || got.Days[6] || got.TaskIDs == nil || len(*got.TaskIDs) != 4 {
		t.Fatalf("timer edit lost scope or clobbered an in-flight claim: %+v", got)
	}
	click(t, tt, "添加定时")
	click(t, tt, "保存定时")
	if len(b.settings.Profiles[0].Timers) != 2 || b.settings.Profiles[0].Timers[1].Enabled {
		t.Fatal("new timer missing or enabled implicitly")
	}
	click(t, tt, "删除第 2 个定时")
	click(t, tt, "取消")
	if len(b.settings.Profiles[0].Timers) != 2 {
		t.Fatal("delete was not confirmed")
	}
	click(t, tt, "删除第 2 个定时")
	click(t, tt, "确认删除")
	if len(b.settings.Profiles[0].Timers) != 1 {
		t.Fatal("timer not deleted")
	}
}

func TestProductionProfilesAndSaveFailure(t *testing.T) {
	b := newService()
	b.settings.Profiles[0].Push["bark"] = map[string]any{"enabled": true, "target": "sample-target"}
	a, tt := mount(t, b.snapshot(), b.actions())
	replace(t, tt, "任务别名", "今日启动")
	click(t, tt, "设备连接")
	replace(t, tt, "启动后等待", "42")
	b.failure = errors.New("配置保存冲突")
	click(t, tt, "保存")
	if !tt.HasText("配置保存冲突") || !a.doc.Peek().changed() || b.settings.Profiles[0].Tasks[0].Name != "今日启动" {
		t.Fatal("partial save did not retain edits", tt.Texts())
	}
	b.failure = nil
	click(t, tt, "配置与偏好")
	click(t, tt, "复制配置")
	replace(t, tt, "配置名称", "日常托管")
	click(t, tt, "确认")
	if !tt.HasText("名称已存在") {
		t.Fatal("duplicate name accepted")
	}
	replace(t, tt, "配置名称", "夜间")
	click(t, tt, "确认")
	if b.settings.Selected != 1 || len(b.settings.Profiles) != 2 {
		t.Fatal("copy not selected", tt.Texts())
	}
	p := b.settings.Profiles[1]
	if len(p.Push) != 0 || p.Tasks[0].ID == b.settings.Profiles[0].Tasks[0].ID || p.Tasks[0].Name != "今日启动" || fmt.Sprint(p.Device["wait_seconds"]) != "42" {
		t.Fatal("copy lost edits or retained private fields")
	}
	click(t, tt, "重命名")
	replace(t, tt, "配置名称", "晚上")
	click(t, tt, "确认")
	if b.settings.Profiles[1].Name != "晚上" {
		t.Fatal("rename failed")
	}
	click(t, tt, "删除配置")
	click(t, tt, "确认删除")
	if len(b.settings.Profiles) != 1 || b.settings.Selected != 0 {
		t.Fatal("profile not deleted")
	}
	click(t, tt, "新建配置")
	click(t, tt, "确认")
	if len(b.settings.Profiles) != 2 || len(b.settings.Profiles[1].Tasks) != 0 {
		t.Fatal("new profile is not empty")
	}
}

func TestProductionRunHistoryAndStop(t *testing.T) {
	b := newService()
	actions := b.actions()
	perform := actions.Perform
	actions.Perform = func(ctx context.Context, action, arg string, log func(string)) error {
		if action != "daily" {
			b.status.Execution = &workbench.Execution{ID: model.NewID(), State: model.Completed, Lines: []string{"本次任务完成"}}
		}
		return perform(ctx, action, arg, log)
	}
	a, tt := mount(t, b.snapshot(), actions)
	id := b.settings.Profiles[0].Tasks[0].ID
	for _, test := range []struct{ label, action string }{{"只运行此项", "run-one " + id}, {"从此项运行", "run-from " + id}, {"运行队列", "run "}} {
		click(t, tt, "任务队列")
		click(t, tt, test.label)
		waitForCheck(t, a, tt)
		b.expect(t, test.action)
		if a.page.Peek() != executionPage || !tt.HasText("本次任务完成") || tt.HasText("基建完成") {
			t.Fatal("missing isolated execution", tt.Texts())
		}
	}
	click(t, tt, "运行记录")
	replace(t, tt, "搜索记录", "基建")
	if tt.HasText("已连接设备") {
		t.Fatal("filter did not hide unrelated lines")
	}
	click(t, tt, "运行统计")
	if err := tt.ChooseMenuItem("最近 7 天"); err != nil {
		t.Fatal(err)
	}
	waitForCheck(t, a, tt)
	b.expect(t, "daily 7")
	b.status.Busy = true
	b.status.Title = "定时运行"
	b.status.Lines = append(slices.Clone(b.status.Lines), "正在执行定时任务")
	a.statusChanged()
	tt.Advance(time.Second)
	if !tt.HasText("正在执行定时任务") || !a.busy() {
		t.Fatal("background task not shown", tt.Texts())
	}
	stopped := false
	a.actions.Stop = func() { stopped = true; b.status.Busy = false }
	click(t, tt, "停止")
	a.statusChanged()
	tt.Advance(time.Second)
	if !stopped || a.busy() {
		t.Fatal("did not stop background task")
	}
}

func TestClientInstallWaitsForCleanIdleDesktop(t *testing.T) {
	b := newService()
	a, tt := mount(t, b.snapshot(), b.actions())
	replace(t, tt, "任务别名", "草稿")
	b.status.CanAutoInstall = true
	a.statusChanged()
	tt.Advance(time.Second)
	if len(b.requests) != 0 || a.autoRequested {
		t.Fatal("automatic install discarded draft")
	}
	click(t, tt, "放弃")
	tt.Advance(time.Second)
	if a.autoRequested {
		t.Fatal("automatic install ignored dialog")
	}
	click(t, tt, "放弃更改")
	tt.Advance(time.Second)
	waitForCheck(t, a, tt)
	b.expect(t, "install-client auto")
	tt.Advance(time.Second * 2)
	if len(b.requests) != 0 || a.busy() {
		t.Fatal("automatic install retried the same offer")
	}
}

func TestStagePickerAndRecognition(t *testing.T) {
	b := newService()
	actions := b.actions()
	actions.Stages = func(client, query string, openOnly bool) []workbench.Stage {
		if query == "货物" || openOnly {
			return []workbench.Stage{{Code: "CE-6", Name: "货物运送", Open: true}}
		}
		return []workbench.Stage{{Code: "1-7", Name: "暴君"}, {Code: "CE-6", Name: "货物运送", Open: true}}
	}
	actions.Results = func() ([]workbench.Result, error) {
		return []workbench.Result{{Name: "材料库存", Summary: "固源岩 × 12", Path: "/private/fake/Depot.json"}}, nil
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "第 2 项 · 理智作战")
	click(t, tt, "选关")
	click(t, tt, "仅显示开放关卡")
	if tt.HasExactText("暴君") {
		t.Fatal("closed stage included")
	}
	replace(t, tt, "搜索关卡", "货物")
	click(t, tt, "选择 CE-6")
	if !tt.HasExactText("CE-6") || a.doc.Peek().queue().current().stages.rows.Peek()[0].Peek() != "CE-6" {
		t.Fatal("stage selection not reflected in form")
	}
	click(t, tt, "识别结果")
	click(t, tt, "开始公招标签识别")
	waitForCheck(t, a, tt)
	b.expect(t, "recognize Recruit")
	if len(b.settings.Profiles[0].Tasks) != 7 || b.settings.Profiles[0].Tasks[1].Params["stage"] != "CE-6" {
		t.Fatal("recognition changed the queue or failed to save")
	}
	end := time.Now().Add(2 * time.Second)
	for !tt.HasExactText("材料库存") && time.Now().Before(end) {
		tt.Frame()
	}
	click(t, tt, "查看材料库存")
	if !tt.HasText("固源岩 × 12") || !tt.HasText("Depot.json") {
		t.Fatal("result details missing")
	}
	click(t, tt, "关闭")
}

func TestCopilotActionsAndOptions(t *testing.T) {
	b := newService()
	b.settings.Profiles[0].Copilot = model.Book{Multi: true, Items: []model.Entry{
		{Filename: "maa://123", Title: "速刷", Stage: "1-7", Kind: "Normal", Checked: true},
		{Filename: "maa://234", Title: "周回", Stage: "2-5", Kind: "Normal", Checked: true},
	}}
	actions := b.actions()
	perform := actions.Perform
	actions.Perform = func(ctx context.Context, action, arg string, log func(string)) error {
		if action == "copilot-run" {
			b.status.Execution = &workbench.Execution{ID: model.NewID(), State: model.Completed, CopilotProfile: b.settings.Profiles[0].ID, Lines: []string{"作业步骤 · 部署 · 芬"}}
		}
		return perform(ctx, action, arg, log)
	}
	actions.Builtins = func(query string) []workbench.Result {
		return []workbench.Result{{Name: "示例作业", Path: "builtin://file.json"}}
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "自动战斗")
	click(t, tt, "第 1 份作业突袭")
	replace(t, tt, "第 1 份作业导航关卡", "EX-2")
	click(t, tt, "指定")
	replace(t, tt, "指定助战", "芬")
	click(t, tt, "下移第 1 份作业")
	book := b.settings.Profiles[0].Copilot
	if len(book.Items) != 2 || book.Items[1].Filename != "maa://123" || !book.Items[1].IsRaid || book.Items[1].NavNameOverride != "EX-2" || book.Options["support_unit_name"] != "芬" {
		t.Fatal("book lost changes while moving entry")
	}
	click(t, tt, "内置作业")
	click(t, tt, "载入 示例作业")
	waitForCheck(t, a, tt)
	b.expect(t, "copilot-add builtin://file.json")
	click(t, tt, "验证作业")
	waitForCheck(t, a, tt)
	b.expect(t, "copilot-verify ")
	click(t, tt, "加入队列")
	waitForCheck(t, a, tt)
	b.expect(t, "copilot-queue ")
	if a.page.Peek() != queuePage {
		t.Fatal("did not show appended task")
	}
	click(t, tt, "自动战斗")
	click(t, tt, "开始战斗")
	waitForCheck(t, a, tt)
	b.expect(t, "copilot-run ")
	if a.page.Peek() != executionPage || !tt.HasText("执行流程") || !tt.HasText("作业步骤 · 部署 · 芬") || !tt.HasText("开始战斗") {
		t.Fatal("direct battle did not open the execution page", tt.Texts())
	}
	click(t, tt, "返回自动战斗")
	if !tt.HasText("作业步骤 · 部署 · 芬") || tt.HasText("昨天 · 基建完成") {
		t.Fatal("battle page lost run log or mixed in history", tt.Texts())
	}
	click(t, tt, "查看流程")
	if a.page.Peek() != executionPage {
		t.Fatal("cannot reopen battle pipeline")
	}
}

func TestMaintenancePreemptionAndEditingSignal(t *testing.T) {
	b := newService()
	actions := b.actions()
	editing := false
	actions.Editing = func(v bool) { editing = v }
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "定时计划")
	click(t, tt, "添加定时")
	tt.Advance(time.Second)
	if !editing {
		t.Fatal("backend did not learn of modal editor")
	}
	click(t, tt, "取消")
	tt.Advance(time.Second)
	if editing {
		t.Fatal("backend did not clear clean editor")
	}
	click(t, tt, "任务队列")
	replace(t, tt, "任务别名", "测试队列")
	b.status.Busy = true
	b.status.Automatic = true
	a.statusChanged()
	tt.Advance(time.Second)
	if !editing || !tt.HasExactText("停止") {
		t.Fatal("automatic update not reported")
	}
	click(t, tt, "运行队列")
	b.status.Busy = false
	b.status.Automatic = false
	a.statusChanged()
	tt.Advance(time.Second)
	waitForCheck(t, a, tt)
	b.expect(t, "run ")
	if b.settings.Profiles[0].Tasks[0].Name != "测试队列" {
		t.Fatal("maintenance preemption ran a stale draft")
	}
}

func TestNoPowerActionWithoutConfirmation(t *testing.T) {
	b := newService()
	b.settings.Profiles[0].AfterQueue = model.Actions{"shutdown"}
	a, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "运行队列")
	click(t, tt, "取消")
	if len(b.requests) != 0 || a.busy() {
		t.Fatal("dismissed confirmation started a queue")
	}
	click(t, tt, "运行队列")
	click(t, tt, "确认运行")
	waitForCheck(t, a, tt)
	b.expect(t, "run ")
}

func TestAutoInstallWaitsForCompositionAndCleansUp(t *testing.T) {
	b := newService()
	editing := false
	actions := b.actions()
	actions.Editing = func(v bool) { editing = v }
	a := newDesktop(b.snapshot(), actions)
	tt := ui.NewTester(a.view, 960, 620)
	click(t, tt, "任务别名")
	tt.Compose("jijian", 6)
	b.status.CanAutoInstall = true
	a.statusChanged()
	tt.Advance(time.Second)
	if !editing || a.autoRequested || len(b.requests) > 0 {
		t.Error("IME did not postpone update")
	}
	tt.Close()
	if editing {
		t.Error("disposed window left the service in editing state")
	}
}

func TestAutomaticCoreRefreshAndClientAvailability(t *testing.T) {
	b := newService()
	b.ready = false
	b.status.Busy = true
	b.status.Automatic = true
	a, tt := mount(t, b.snapshot(), b.actions())
	if !tt.HasText("安装核心并同步资源") {
		t.Fatal("missing initial setup")
	}
	b.ready = true
	b.status.Busy = false
	b.status.Automatic = false
	b.status.CanDownload = true
	b.status.Client = "发现新版本 2.0"
	a.statusChanged()
	tt.Advance(time.Second)
	if tt.HasText("安装核心并同步资源") || !tt.HasText("发现新版本 2.0") || !tt.HasText("稳定版 · v6.23.5") {
		t.Fatal("stale update status", tt.Texts())
	}
	click(t, tt, "下载更新")
	waitForCheck(t, a, tt)
	b.expect(t, "download-client ")
	click(t, tt, "回退核心")
	click(t, tt, "取消")
	if a.busy() || len(b.requests) != 0 {
		t.Fatal("rollback without confirmation")
	}
	click(t, tt, "回退核心")
	click(t, tt, "确认回退")
	waitForCheck(t, a, tt)
	b.expect(t, "rollback ")
}

func TestCloseWhileRunningAndResidentHide(t *testing.T) {
	apptest.Reset()
	mygo.RunOnMain(func() {
		b := newService()
		b.status.Busy = true
		a := newDesktop(b.snapshot(), b.actions())
		defer a.setResident(false)
		win := a.open()
		defer win.Destroy()
		if _, err := win.CapturePage(); err != nil {
			t.Error(err)
		}
		win.Close()
		if win.IsDestroyed() || !a.confirmStop.Peek() || mygo.App.ActivationPolicy() != mygo.ActivationPolicyRegular {
			t.Error("active job closed without confirmation")
		}
		a.confirmStop.Set(false)
		// An inert handle exercises the resident path without creating a
		// status item, even on the fake desktop.
		a.tray = &mygo.Tray{}
		win.Close()
		if win.IsDestroyed() || a.confirmStop.Peek() || win.IsVisible() || mygo.App.ActivationPolicy() != mygo.ActivationPolicyAccessory {
			t.Error("resident close did not preserve the window")
		}
		a.quitting = true
		win.Close()
		if win.IsDestroyed() || !a.confirmStop.Peek() {
			t.Error("resident quit bypassed active task confirmation")
		}
	})
}

func TestBarkDeviceEditor(t *testing.T) {
	b := newService()
	b.settings.Profiles[0].Push["bark"] = map[string]any{"enabled": true, "target": "oldKey"}
	a, tt := mount(t, b.snapshot(), b.actions())
	tt.Resize(1100, 1400)
	click(t, tt, "配置与偏好")
	click(t, tt, "添加 Bark 设备")
	replace(t, tt, "Bark 设备 2 推送地址", "otherKey")
	click(t, tt, "启用 Bark 设备 2")
	click(t, tt, "启用 Bark 设备 1")
	click(t, tt, "保存")
	target := b.settings.Profiles[0].Push["bark"].(map[string]any)
	extra, _ := target["additional"].([]model.PushTarget)
	if target["enabled"] != false || target["target"] != "oldKey" || len(extra) != 1 || !extra[0].Enabled || extra[0].Target != "otherKey" {
		t.Fatal("independent device settings not saved")
	}
	click(t, tt, "测试 Bark 设备 2")
	click(t, tt, "确认发送")
	waitForCheck(t, a, tt)
	b.expect(t, "test-push 2")
	click(t, tt, "发送测试推送")
	click(t, tt, "确认发送")
	waitForCheck(t, a, tt)
	b.expect(t, "test-push ")
	click(t, tt, "移除 Bark 设备 1")
	click(t, tt, "保存")
	target = b.settings.Profiles[0].Push["bark"].(map[string]any)
	if target["enabled"] != true || target["target"] != "otherKey" || target["additional"] != nil {
		t.Fatal("removed device still present or remaining device changed")
	}
}

func TestHistorySearchIncludesOlderLines(t *testing.T) {
	b := newService()
	b.status.Lines = []string{"早期记录"}
	for range 500 {
		b.status.Lines = append(b.status.Lines, "近期记录")
	}
	_, tt := mount(t, b.snapshot(), b.actions())
	click(t, tt, "运行记录")
	if tt.HasText("早期记录") {
		t.Fatal("expected a bounded live view")
	}
	replace(t, tt, "搜索记录", "早期")
	if !tt.HasText("早期记录") || tt.HasText("近期记录") {
		t.Fatal("search omitted older lines")
	}
}

func TestCoreCheckAllowsEditingAndYieldsToQueue(t *testing.T) {
	b := newService()
	actions := b.actions()
	started, finished := make(chan struct{}), make(chan struct{})
	perform := actions.Perform
	actions.Perform = func(ctx context.Context, action, arg string, log func(string)) error {
		if action == "check" {
			close(started)
			<-ctx.Done()
			close(finished)
			return ctx.Err()
		}
		select {
		case <-finished:
		default:
			t.Error("ran before the version check stopped")
		}
		return perform(ctx, action, arg, log)
	}
	a, tt := mount(t, b.snapshot(), actions)
	click(t, tt, "更新中心")
	click(t, tt, "检查更新")
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("check did not start")
	}
	click(t, tt, "按所选渠道自动更新 MaaCore")
	click(t, tt, "保存")
	if !b.settings.AutoCore || !tt.HasExactText("停止") {
		t.Fatal("version check locked settings or hid Stop")
	}
	click(t, tt, "任务队列")
	replace(t, tt, "任务别名", "新任务名")
	click(t, tt, "运行队列")
	waitForCheck(t, a, tt)
	b.expect(t, "run ")
	if b.settings.Profiles[0].Tasks[0].Name != "新任务名" {
		t.Fatal("queue lost edits")
	}
}

func TestAutomaticStopRemainsAvailableAcrossStatusChanges(t *testing.T) {
	b := newService()
	b.status.Busy, b.status.Automatic = true, true
	a, tt := mount(t, b.snapshot(), b.actions())
	stops := 0
	a.actions.Stop = func() { stops++ }
	click(t, tt, "更新中心")
	click(t, tt, "按所选渠道自动更新 MaaCore")
	click(t, tt, "保存")
	if !b.settings.AutoCore {
		t.Fatal("automatic maintenance blocked editing")
	}
	click(t, tt, "停止")
	b.status.Completed++
	b.status.Title = "定时运行"
	b.status.Automatic = false
	a.statusChanged()
	tt.Advance(time.Second)
	click(t, tt, "停止")
	if stops != 2 {
		t.Fatal("new operation inherited disabled stop button")
	}
}
