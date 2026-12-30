package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/workbench"
)

func TestMain(m *testing.M) { os.Exit(apptest.Run(m)) }

const (
	taskA = "b0bfe87f-f5d9-4c53-91b8-b21733ece301"
	taskB = "bb644366-e36b-4afc-aa34-eaa960f32d36"
	large = json.Number("9007199254740993")
)

func sample() workbench.Snapshot {
	return workbench.Snapshot{
		TaskID: taskA, CoreReady: true, CoreLabel: "内测版 Alpha · v6.23.5",
		Kinds: []workbench.Kind{
			{ID: "Fight", Name: "理智作战", Description: "关卡代理与掉落目标", Defaults: map[string]any{"stage": "1-7"}},
			{ID: "Recruit", Name: "公开招募", Description: "星级、标签与招募时间", Defaults: map[string]any{"times": json.Number("3")}},
		},
		Profiles: []workbench.Profile{
			{ID: "daily", Name: "日常", Tasks: []workbench.Task{
				{ID: taskA, Kind: "Fight", Name: "同名", Enabled: true, Days: [7]bool{true, false, true}, Params: map[string]any{
					"stage": "1-7", "times": json.Number("2"), "series": json.Number("0"), "medicine": json.Number("1"),
					"stone": json.Number("0"), "medicine_expire_days": json.Number("0"),
					"unknown": []any{map[string]any{"n": large}},
				}},
				{ID: taskB, Kind: "Fight", Name: "同名", Params: map[string]any{"stage": "CE-6"}},
			}},
			{ID: "blank", Name: "空配置"},
		},
	}
}

func mount(t *testing.T, initial workbench.Snapshot, actions workbench.Actions) (*desktop, *ui.Tester) {
	t.Helper()
	a := newDesktop(initial, actions)
	tt := ui.NewTester(a.view, 960, 620)
	t.Cleanup(func() {
		defer tt.Close()
		if r := tt.Untracked(); len(r) > 0 {
			t.Errorf("untracked signal reads: %v", r)
		}
		if r := tt.DisposedMemos(); len(r) > 0 {
			t.Errorf("disposed memo reused: %v", r)
		}
		if w := tt.OwnedWrites(); len(w) > 0 {
			t.Errorf("writes in views: %v", w)
		}
	})
	return a, tt
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v, %q", err, tt.Texts())
	}
}

func replace(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	click(t, tt, label)
	tt.Key(ui.Cmd, ui.KeyA)
	if text == "" {
		tt.Key(0, ui.KeyBackspace)
	} else {
		tt.Type(text)
	}
}

func find(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, found := tt.Find(label)
	if !found {
		t.Fatalf("missing %s in %q", label, tt.Texts())
	}
	return r
}

func waitForCheck(t *testing.T, a *desktop, tt *ui.Tester) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for a.busy() && time.Now().Before(deadline) {
		runtime.Gosched()
		tt.Frame()
	}
	if a.busy() {
		t.Fatal("verification did not finish")
	}
}

func TestReorderAndVerifyByUUID(t *testing.T) {
	initial := sample()
	var saved workbench.Snapshot
	verified := make(chan workbench.Snapshot, 1)
	a, tt := mount(t, initial, workbench.Actions{
		Save: func(d workbench.Snapshot) (workbench.Snapshot, error) { saved = d; return d, nil },
		Verify: func(ctx context.Context, d workbench.Snapshot, id string, log func(string)) error {
			if id != taskA {
				return fmt.Errorf("wrong task ID %q", id)
			}
			log("已追加任务")
			d.Profiles[0].Tasks[1].Params["unknown"].([]any)[0].(map[string]any)["n"] = nil
			verified <- d
			return nil
		},
	})
	first, second := find(t, tt, "第 1 项 · 同名"), find(t, tt, "第 2 项 · 同名")
	dest := ui.Point{X: first.Center().X, Y: first.Y + 5}
	tt.Press(second.Center(), 0)
	tt.MoveTo(dest)
	tt.Key(0, ui.KeyEscape)
	tt.Release(dest)
	if a.doc.Peek().changed() {
		t.Fatal("cancelled drag dirtied queue")
	}
	tt.Drag(second.Center(), ui.Point{X: dest.X, Y: -16})
	if a.doc.Peek().changed() {
		t.Fatal("dropping outside the window changed the queue")
	}
	tt.Drag(second.Center(), dest)
	q := a.doc.Peek().queue()
	if q.tasks.Peek()[0].task.ID != taskB || tt.Checked("启用第 1 项") || !tt.Checked("启用第 2 项") {
		t.Fatalf("state did not follow UUID after drag: %q", tt.Texts())
	}
	click(t, tt, "第 2 项 · 同名")
	replace(t, tt, "作战次数", "3")
	click(t, tt, "第 1 项 · 同名")
	if err := tt.RightClick("第 2 项 · 同名"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tt.Menu(), []string{"只验证此项"}) {
		t.Fatalf("menu %q", tt.Menu())
	}
	if err := tt.ChooseMenuItem("只验证此项"); err != nil {
		t.Fatal(err)
	}
	waitForCheck(t, a, tt)
	if !tt.HasText("离线验证通过") || len(verified) != 1 {
		t.Fatalf("verification: %q", tt.Texts())
	}
	if draft := <-verified; draft.TaskID != taskA || draft.Profiles[0].Tasks[1].Params["times"] != json.Number("3") {
		t.Fatal("verification ignored unsaved edits")
	}
	click(t, tt, "保存")
	if saved.TaskID != taskA || saved.Profiles[0].Tasks[0].Enabled || saved.Profiles[0].Tasks[0].ID != taskB {
		t.Fatalf("save lost order, enabled state, or selection: %+v", saved)
	}
	p := saved.Profiles[0].Tasks[1].Params
	if p["unknown"].([]any)[0].(map[string]any)["n"] != large || p["times"] != json.Number("3") {
		t.Fatalf("nested params shared with worker or lost precision: %v", p)
	}
	if initial.Profiles[0].Tasks[0].Params["times"] != json.Number("2") || a.doc.Peek().changed() {
		t.Fatal("original changed or saved draft is dirty")
	}
}

func TestComposeSaveErrorAndDiscard(t *testing.T) {
	calls := 0
	a, tt := mount(t, sample(), workbench.Actions{Save: func(d workbench.Snapshot) (workbench.Snapshot, error) {
		calls++
		return workbench.Snapshot{}, errors.New("磁盘空间不足")
	}})
	click(t, tt, "任务别名")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Compose("jijian", 6)
	tt.Key(ui.Cmd, ui.KeyS)
	if calls != 0 || a.doc.Peek().changed() {
		t.Fatal("IME preedit became a permanent edit")
	}
	tt.Type("基建")
	replace(t, tt, "作战次数", "0")
	click(t, tt, "保存")
	if calls != 0 || !tt.HasText("作战次数应大于 0") {
		t.Fatalf("bad count accepted: %q", tt.Texts())
	}
	replace(t, tt, "作战次数", "3")
	tt.Key(ui.Cmd, ui.KeyS)
	if calls != 1 || !tt.HasText("磁盘空间不足") || !tt.HasExactText("基建") || !a.doc.Peek().changed() {
		t.Fatalf("failed save lost draft or error: %q", tt.Texts())
	}
	click(t, tt, "放弃")
	click(t, tt, "继续编辑")
	if !a.doc.Peek().changed() {
		t.Fatal("cancelled discard lost changes")
	}
	click(t, tt, "放弃")
	click(t, tt, "放弃更改")
	if a.doc.Peek().changed() || tt.HasExactText("基建") {
		t.Fatal("discard did not restore original")
	}
}

func TestLayoutsAndChineseGlyphs(t *testing.T) {
	a, tt := mount(t, sample(), workbench.Actions{})
	light := tt.Image()
	click(t, tt, "切换到深色模式")
	if !a.doc.Peek().dark.Peek() || bytes.Equal(tt.Image().Pix, light.Pix) {
		t.Fatal("theme did not change")
	}
	for _, size := range [][2]float32{{960, 620}, {1160, 774}} {
		tt.Resize(size[0], size[1])
		for _, name := range []string{"添加任务", "只验证此项", "作战关卡", "源石上限", "切换配置", "验证队列"} {
			r := find(t, tt, name)
			if r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > size[0] || r.Y+r.H > size[1] {
				t.Errorf("%s outside %v: %v", name, size, r)
			}
		}
	}
	glyphs := func(str string) []byte {
		view := ui.NewTester(func() { ui.Text(str) }, 100, 42)
		defer view.Close()
		return view.Image().Pix
	}
	x, y, empty := glyphs("基建"), glyphs("招募"), glyphs("")
	if bytes.Equal(x, y) || bytes.Equal(x, empty) || bytes.Equal(y, empty) {
		t.Fatal("Chinese glyphs are blank or indistinguishable")
	}
}

func TestReopenOnFakeDesktop(t *testing.T) {
	apptest.Reset()
	mygo.RunOnMain(func() {
		initial := sample()
		initial.TaskID = taskB
		a := newDesktop(initial, workbench.Actions{})
		for range 3 {
			win := a.open()
			if _, err := win.CapturePage(); err != nil {
				t.Error(err)
			}
			if a.doc.Peek().queue().current().task.ID != taskB {
				t.Error("selection lost on reopen")
			}
			win.Close()
			if !win.IsDestroyed() {
				t.Error("window did not close")
			}
		}
	})
	if len(apptest.Windows()) != 3 || len(apptest.Notifications()) != 0 || len(apptest.Dialogs()) != 0 {
		t.Fatal("unexpected fake desktop interactions")
	}
}

func TestCatalogEditorsAndJSON(t *testing.T) {
	actions := workbench.Actions{NewID: func() string { return "new" }}
	for _, spec := range catalog.Specs() {
		t.Run(spec.Kind, func(t *testing.T) {
			initial := sample()
			initial.Profiles[0].Tasks = []workbench.Task{{ID: taskA, Kind: spec.Kind, Params: map[string]any{"opaque": large}}}
			initial.Kinds = []workbench.Kind{{ID: spec.Kind, Name: spec.Title, Description: spec.Hint}}
			if spec.Kind == "Infrast" {
				params := initial.Profiles[0].Tasks[0].Params
				params["facility"] = []any{"Dorm", "Reception", "Training"}
				params["fiammetta_recovery_enabled"] = true
				params["mode"] = 0
			}
			a, tt := mount(t, initial, actions)
			if !tt.HasExactText(spec.Title) {
				t.Fatalf("missing title %s", spec.Title)
			}
			// Search includes all fields, including ones outside the active
			// theme. Infrastructure instead exposes named rooms and strategies.
			if len(parameterGroups[spec.Kind]) > 0 {
				click(t, tt, "搜索全部参数")
			}
			var sections []string
			equivalent := map[string]string{}
			if spec.Kind == "Infrast" {
				sections = append(sections, tt.Texts()...)
				for _, label := range []string{"设施", "宿舍与会客", "干员", "排班", "排班表"} {
					click(t, tt, label)
					sections = append(sections, tt.Texts()...)
				}
				click(t, tt, "智能排班")
				equivalent = map[string]string{"mode": "排班方式", "facility": "选择常用设施", "plan_by_time": "按时段", "cycle_plan": "成功后轮换"}
			}
			for _, f := range spec.Fields {
				if spec.Kind == "Fight" && !slices.Contains(fightKeys, f.Key) {
					continue
				}
				title := f.Title
				if name := equivalent[f.Key]; name != "" {
					title = name
				}
				if !tt.HasExactText(title) && !slices.Contains(sections, title) {
					t.Errorf("missing %s", f.Key)
				}
			}
			if spec.Kind == "Fight" {
				click(t, tt, "更多参数")
				for _, f := range spec.Fields {
					if !slices.Contains(fightKeys, f.Key) && !tt.HasExactText(f.Title) {
						t.Errorf("missing %s", f.Key)
					}
				}
			}
			click(t, tt, "编辑 JSON")
			if !tt.HasText(string(large)) {
				t.Errorf("unknown parameter missing in JSON: %q", tt.Texts())
			}
			click(t, tt, "返回表单")
			if tt.HasExactText("返回表单") || a.doc.Peek().changed() {
				t.Fatalf("viewing JSON changed draft: %q", tt.Texts())
			}
		})
	}
}

func TestJSONSwitchPreservesUnknownFieldsAndDrafts(t *testing.T) {
	var saved workbench.Snapshot
	a, tt := mount(t, sample(), workbench.Actions{Save: func(s workbench.Snapshot) (workbench.Snapshot, error) { saved = s; return s, nil }})
	replace(t, tt, "任务别名", "合成测试")
	replace(t, tt, "作战次数", "")
	click(t, tt, "编辑 JSON")
	if tt.HasText(`"times"`) {
		t.Fatal("clearing the limit did not remove it")
	}
	replace(t, tt, "JSON 参数", `{"times":2} {}`)
	click(t, tt, "返回表单")
	if !tt.HasText("单个有效的 JSON 对象") || !tt.HasExactText("返回表单") {
		t.Fatalf("malformed raw draft accepted: %q", tt.Texts())
	}
	click(t, tt, "第 2 项 · 同名")
	click(t, tt, "第 1 项 · 合成测试")
	if !tt.HasText(`{"times":2} {}`) {
		t.Fatal("invalid JSON lost on selection change")
	}
	replace(t, tt, "JSON 参数", `{"stage":"CE-6","extension":{"id":9007199254740993},"series":3}`)
	click(t, tt, "返回表单")
	if !tt.HasExactText("CE-6") || !a.doc.Peek().changed() {
		t.Fatalf("form missed JSON changes: %q", tt.Texts())
	}
	replace(t, tt, "作战次数", "3")
	click(t, tt, "保存")
	task := saved.Profiles[0].Tasks[0]
	if task.Name != "合成测试" || task.Params["times"] != json.Number("3") || task.Params["extension"].(map[string]any)["id"] != large {
		t.Fatalf("parameter loss after mode change: %#v", task)
	}
}

func TestProfilesCopyAndEmptyQueue(t *testing.T) {
	initial := sample()
	initial.CoreReady = false
	initial.CoreError = "没有安装清单"
	call := 0
	a, tt := mount(t, initial, workbench.Actions{NewID: func() string { call++; return fmt.Sprint(call) }})
	if !tt.HasText("仍可编辑和保存") || !tt.HasText("请在更新中心安装核心与游戏资源") {
		t.Fatalf("missing core notice: %q", tt.Texts())
	}
	if err := tt.RightClick("第 1 项 · 同名"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("只验证此项"); err == nil {
		t.Fatal("verification allowed with no core")
	}
	tt.CloseMenu()
	replace(t, tt, "作战次数", "3")
	click(t, tt, "复制任务")
	q := a.doc.Peek().queue()
	if d := q.current(); d.task.ID != "1" || d.enabled.Peek() || d.task.Days != initial.Profiles[0].Tasks[0].Days || d.fields["times"].text() != "3" {
		t.Fatalf("copy ignored draft or weekly mask: %+v", d.task)
	}
	click(t, tt, "移除任务")
	click(t, tt, "取消")
	if len(q.tasks.Peek()) != 3 {
		t.Fatal("cancelling delete removed item")
	}
	click(t, tt, "移除任务")
	click(t, tt, "移除")
	if len(q.tasks.Peek()) != 2 || q.current().task.ID != taskB {
		t.Fatal("selection after deletion")
	}
	click(t, tt, "切换配置")
	if err := tt.ChooseMenuItem("空配置"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText("队列为空") {
		t.Fatalf("empty state missing: %q", tt.Texts())
	}
	click(t, tt, "添加公开招募")
	d := a.doc.Peek().queue().current()
	if d.task.Kind != "Recruit" || d.enabled.Peek() || slices.Contains(d.task.Days[:], false) {
		t.Fatal("new draft must be disabled with all weekdays selected")
	}
	replace(t, tt, "招募次数", "4")
	click(t, tt, "切换配置")
	if err := tt.ChooseMenuItem("日常"); err != nil {
		t.Fatal(err)
	}
	s, err := a.doc.Peek().snapshot(nil)
	if err != nil || s.TaskID != taskB || s.Profiles[0].Tasks[0].Params["times"] != json.Number("3") || s.Profiles[1].Tasks[0].Params["times"] != json.Number("4") {
		t.Fatalf("profile switch lost draft: %v, %#v", err, s)
	}
}

func TestCancelAndRejectLateResults(t *testing.T) {
	started := make(chan struct{})
	var previous func(string)
	calls := 0
	a, tt := mount(t, sample(), workbench.Actions{Verify: func(ctx context.Context, s workbench.Snapshot, id string, log func(string)) error {
		calls++
		if calls == 1 {
			if id != "" {
				return errors.New("expected a queue")
			}
			previous = log
			log("加载离线资源")
			close(started)
			<-ctx.Done()
			return nil // the UI must still treat a late success as cancelled
		}
		return errors.New("核心拒绝参数")
	}})
	click(t, tt, "验证队列")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("verification did not start")
	}
	tt.Frame()
	if !tt.HasText("加载离线资源") {
		t.Fatal("worker progress missing")
	}
	click(t, tt, "取消验证")
	waitForCheck(t, a, tt)
	if !tt.HasText("已取消验证") {
		t.Fatal("late success replaced cancellation")
	}
	click(t, tt, "只验证此项")
	waitForCheck(t, a, tt)
	previous("过去的结果")
	tt.Frame()
	if !tt.HasText("核心拒绝参数") || tt.HasText("过去的结果") {
		t.Fatalf("late status escaped its run: %q", tt.Texts())
	}
	click(t, tt, "详情")
	click(t, tt, "关闭")
}

func TestCloseKeepsUnsavedDraftOnFailure(t *testing.T) {
	apptest.Reset()
	mygo.RunOnMain(func() {
		a := newDesktop(sample(), workbench.Actions{Save: func(workbench.Snapshot) (workbench.Snapshot, error) {
			return workbench.Snapshot{}, errors.New("保存失败")
		}})
		win := a.open()
		defer win.Destroy()
		if _, err := win.CapturePage(); err != nil {
			t.Error(err)
		}
		a.doc.Peek().queue().current().name.Set("未保存")
		win.Close()
		if win.IsDestroyed() || !a.confirmClose.Peek() {
			t.Error("closed without asking")
		}
		a.confirmClose.Set(false)
		if a.save() || !a.doc.Peek().changed() {
			t.Error("failed close discarded draft")
		}
		a.discard()
		win.Close()
		if !win.IsDestroyed() {
			t.Error("discarded window did not close")
		}
	})
}

func TestWeekdayMaskAndMovement(t *testing.T) {
	a, tt := mount(t, sample(), workbench.Actions{})
	click(t, tt, "周计划")
	click(t, tt, "周三")
	if !tt.Checked("周一") || tt.Checked("周三") {
		t.Fatal("weekly checkbox did not follow selection")
	}
	if x, ok := tt.AccessNamed("周一"); !ok || !x.Disabled {
		t.Fatal("last selected weekday can be removed")
	}
	click(t, tt, "每天")
	tt.Key(0, ui.KeyEscape)
	click(t, tt, "下移任务")
	q := a.doc.Peek().queue()
	if q.tasks.Peek()[1].task.ID != taskA || q.current().task.ID != taskA {
		t.Fatal("arrow changed selected identity")
	}
	click(t, tt, "上移任务")
	draft, err := a.doc.Peek().snapshot(nil)
	if err != nil || draft.Profiles[0].Tasks[0].ID != taskA || slices.Contains(draft.Profiles[0].Tasks[0].Days[:], false) {
		t.Fatal("weekly mask lost on move")
	}
}

func TestSelectedRowRevealedAfterReconstruction(t *testing.T) {
	initial := sample()
	for i := 0; i < 48; i++ {
		initial.Profiles[0].Tasks = append(initial.Profiles[0].Tasks, workbench.Task{ID: fmt.Sprint(i), Kind: "Fight", Name: "同名"})
	}
	initial.TaskID = "47"
	_, tt := mount(t, initial, workbench.Actions{})
	row := find(t, tt, "第 50 项 · 同名")
	list := find(t, tt, "任务队列")
	if row.Y < list.Y || row.Y+row.H > list.Y+list.H+1 {
		t.Fatalf("selected item outside viewport: row=%v list=%v", row, list)
	}
}

func TestClosedViewCancelsVerification(t *testing.T) {
	exited := make(chan struct{})
	a := newDesktop(sample(), workbench.Actions{Verify: func(ctx context.Context, s workbench.Snapshot, id string, log func(string)) error {
		<-ctx.Done()
		close(exited)
		return ctx.Err()
	}})
	tt := ui.NewTester(a.view, 960, 620)
	click(t, tt, "只验证此项")
	tt.Close()
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("worker remained active after view disposal")
	}
	if a.busy() {
		t.Fatal("destroyed view retained worker state")
	}
}
