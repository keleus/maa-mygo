package push

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/worker"
)

func TestScheduledNoticeUsesOnlySubmittedStepsAndCurrentSettlements(t *testing.T) {
	p := model.BlankProfile("早班")
	p.Notify = true
	fight, base, recruit, mall := model.NewTask("Fight"), model.NewTask("Infrast"), model.NewTask("Recruit"), model.NewTask("Mall")
	p.Tasks = []model.Task{fight, model.DraftTask("Award"), base, recruit, mall}
	fight.Params["stage"] = "AP-5"
	p.Tasks[2].Name = "/private/my-plan"
	var received, sessions int
	runner := worker.Runner{
		OnProgress: func(worker.Progress) { received++ },
		OnSession:  func(daily.Session) { sessions++ },
	}
	run := Track(&runner, p, "Scheduled")
	updates := []worker.Progress{
		{ID: mall.ID, State: model.Skipped},
		{ID: mall.ID, State: model.Completed},
		{ID: p.Tasks[1].ID, State: model.Failed},
		{ID: "unrelated", State: model.Running},
		{ID: fight.ID, State: model.Running},
		{ID: fight.ID, State: model.Running, CopilotRow: 1},
		{ID: fight.ID, State: model.Completed, RecruitLevel: 6},
		{ID: base.ID, State: model.Running},
		{ID: base.ID, State: model.Running, ShiftNumber: 2},
		{ID: base.ID, State: model.Completed},
		{ID: recruit.ID, State: model.Running},
		{ID: recruit.ID, State: model.Completed, RecruitLevel: 5},
	}
	for _, u := range updates {
		runner.OnProgress(u)
	}
	if received != len(updates) {
		t.Fatal("desktop lost progress updates", received)
	}
	runner.OnSession(daily.Session{Stage: "1-7", Times: 6, Sanity: 36, MedicinesUsed: 1, Drops: map[string]uint32{"30012": 8}})
	runner.OnSession(daily.Session{Stage: "1-7", Times: 1, Sanity: 6, Drops: map[string]uint32{"30012": 2}})
	runner.OnSession(daily.Session{Stage: "CE-6", Times: 2, Sanity: 72, ExpiringMedicinesUsed: 1, Drops: map[string]uint32{"4001": 20000}})
	notice := run.notice(nil, 754*time.Second, map[string]string{"30012": "固源岩", "4001": "龙门币"})
	want := "早班 · 任务完成\n定时运行 · 用时 12 分 34 秒 · 完成 3/4 项 · 跳过 1 项（信用收支）\n" +
		"作战 9 场（1-7×7、CE-6×2） · 消耗理智 114 · 理智药 2（含临期 1）\n" +
		"掉落 龙门币×20000、固源岩×10\n公招识别最高 5★ · 基建换班完成（第 2 班）"
	if sessions != 3 || notice.event != EventSuccess || notice.Body() != want {
		t.Fatalf("notice = %s\n%s", notice.event, notice.Body())
	}
}

func TestInterruptedNoticesNeverCopyWorkerErrorsOrAliases(t *testing.T) {
	p := model.BlankProfile("日常")
	p.Notify = true
	p.Tasks = []model.Task{model.NewTask("StartUp"), model.NewTask("Infrast"), model.NewTask("Award")}
	p.Tasks[1].Name = "private@example.org"
	p.Tasks[1].Params["filename"] = "/Users/private/config"
	for _, tc := range []struct {
		err           error
		state         model.TaskState
		event, status string
	}{
		{errors.New("private 127.0.0.1:5555"), model.Failed, EventFailed, "任务失败"},
		{errors.New("/Users/private/file"), model.Running, EventFailed, "任务失败"},
		{fmt.Errorf("private: %w", context.Canceled), model.Stopped, EventStopped, "任务已停止"},
		{context.Canceled, model.Running, EventStopped, "任务已停止"},
	} {
		var runner worker.Runner
		run := Track(&runner, p, "Queue")
		runner.OnProgress(worker.Progress{ID: p.Tasks[0].ID, State: model.Completed})
		id := p.Tasks[1].ID
		runner.OnProgress(worker.Progress{ID: id, State: model.Running})
		runner.OnProgress(worker.Progress{ID: id, State: model.Running, ShiftNumber: 3})
		runner.OnProgress(worker.Progress{ID: id, State: tc.state})
		runner.OnSession(daily.Session{Stage: "/Users/private", Times: 2, Drops: map[string]uint32{"private": 2, "bad": 3}})
		n := run.notice(tc.err, time.Second, map[string]string{"bad": "private\nhttps://example.org"})
		want := "日常 · " + tc.status + " · 第 2/3 项 基建换班\n手动运行 · 用时 1 秒 · 完成 1/3 项 · 未执行 1 项\n作战 2 场\n掉落 2 种物品"
		if tc.event == EventFailed {
			want += "\n详情请查看运行记录"
		}
		if n.event != tc.event || n.Body() != want {
			t.Fatalf("%s %s", n.event, n.Body())
		}
	}
}

func TestNoticeWithoutActiveTaskAndWithoutOptIn(t *testing.T) {
	p := model.BlankProfile("日常")
	p.Tasks = []model.Task{model.NewTask("Award")}
	runner := worker.Runner{}
	if Track(&runner, p, "Queue") != nil || runner.OnProgress != nil || runner.OnSession != nil {
		t.Fatal("no notification enabled")
	}
	p.Notify = true
	if Track(&runner, p, "Verify") != nil {
		t.Fatal("verification must not send a notification")
	}
	if Track(&runner, p, "Run") != nil {
		t.Fatal("command line must not enable local notifications")
	}
	run := Track(&runner, p, "Queue")
	err := errors.New("private")
	if got := run.notice(err, 0, nil).Body(); !strings.Contains(got, "准备阶段") || strings.Contains(got, "领取奖励") {
		t.Fatal(got)
	}
	runner.OnProgress(worker.Progress{ID: p.Tasks[0].ID, State: model.Completed})
	if got := run.notice(err, 0, nil).Body(); !strings.Contains(got, "收尾阶段") || strings.Contains(got, "领取奖励") {
		t.Fatal(got)
	}
	if got := run.notice(nil, 0, nil).Body(); got != "日常 · 任务完成\n手动运行 · 用时不到 1 秒 · 完成 1/1 项" {
		t.Fatal(got)
	}
}

func TestNoticeTimeoutAndBoundedProfile(t *testing.T) {
	p := model.BlankProfile("晚班\n\x00" + strings.Repeat("名", 1000))
	p.Notify = true
	p.Tasks = []model.Task{model.NewTask("Fight")}
	var runner worker.Runner
	run := Track(&runner, p, "Scheduled")
	runner.OnProgress(worker.Progress{ID: p.Tasks[0].ID, State: model.Failed, TimedOut: true})
	runner.OnSession(daily.Session{Stage: "1-7", Times: 6, Sanity: 36})
	n := run.notice(errors.New("private"), time.Hour, nil)
	head, body, _ := strings.Cut(n.Body(), "\n")
	if n.event != EventFailed || !strings.HasSuffix(head, "… · 任务超时 · 第 1/1 项 理智作战") ||
		len([]rune(head)) > 60 || strings.ContainsAny(head, "\x00\r") || !strings.Contains(body, "1-7 作战 6 场 · 消耗理智 36") {
		t.Fatal(n.Body())
	}
}

func TestRunNoticeUsesBoundedLocalItemNames(t *testing.T) {
	home := t.TempDir()
	rt := store.Runtime{Core: "v1.0.0", Resource: "2"}
	core := filepath.Join(home, "runtime", rt.Core)
	layer := filepath.Join(home, "resources", rt.Resource)
	for _, dir := range []string{core, layer} {
		if err := os.MkdirAll(filepath.Join(dir, "resource"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		filepath.Join(core, "libMaaCore.dylib"):             "",
		filepath.Join(core, "resource", "item_index.json"):  `{"a":{"name":"旧名称"},"b":{"name":"糖"},"c":{"name":"赤金"},"d":{"name":"龙门币"},"e":{"name":"酮凝集"}}`,
		filepath.Join(layer, "resource", "item_index.json"): `{"a":{"name":"固源岩"}}`,
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := model.BlankProfile("晚班")
	p.Notify = true
	p.Tasks = []model.Task{model.NewTask("Fight")}
	var runner worker.Runner
	run := Track(&runner, p, "Queue")
	runner.OnProgress(worker.Progress{ID: p.Tasks[0].ID, State: model.Completed})
	runner.OnSession(daily.Session{Times: 1, Stage: "PR-A-2", Drops: map[string]uint32{"a": 5, "b": 4, "c": 3, "d": 2, "e": 1}})
	got := run.Finish(nil, home, rt).Body()
	if !strings.Contains(got, "PR-A-2") || !strings.Contains(got, "掉落 固源岩×5、糖×4、赤金×3、龙门币×2 等 5 种") {
		t.Fatal(got)
	}
	if got := run.Finish(nil, t.TempDir(), rt).Body(); !strings.Contains(got, "掉落 5 种物品") {
		t.Fatal(got)
	}
}

func TestRunNoticeDispatchRetainsChannelContracts(t *testing.T) {
	cfg := model.Default()
	p := &cfg.Profiles[0]
	p.Tasks = []model.Task{model.NewTask("Award")}
	SetDestinations(p, Bark, []Destination{{Enabled: true, Target: "http://127.0.0.1:1234/device"}})
	SetDestinations(p, Webhook, []Destination{{Enabled: true, Target: "http://127.0.0.1:2345/hook?token=secret"}})
	var runner worker.Runner
	run := Track(&runner, *p, "Run")
	runner.OnProgress(worker.Progress{ID: p.Tasks[0].ID, State: model.Completed})
	n := run.notice(nil, 2*time.Minute, nil)
	var mu sync.Mutex
	got := map[string]map[string]any{}
	previous := defaultClient
	t.Cleanup(func() { defaultClient = previous })
	defaultClient = Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := decodeRecorded(t, req)
		mu.Lock()
		got[req.URL.Path] = rec.Payload
		mu.Unlock()
		return makeResponse(req, 200, `{"code":200}`, nil), nil
	})}
	if sent, failed := n.Dispatch(t.Context(), *p, cfg, nil); sent != 2 || failed != 0 {
		t.Fatal(sent, failed)
	}
	for _, path := range []string{"/push", "/hook"} {
		if len(got[path]) != 4 || got[path]["body"] != n.Body() || !strings.Contains(n.Body(), "命令行运行") {
			t.Fatal(path, got[path])
		}
	}
	if got["/hook"]["status"] != EventSuccess || got["/hook"]["profile"] != p.Name || got["/push"]["device_key"] != "device" || got["/push"]["group"] != "MaaMyGO" {
		t.Fatal(got)
	}
	changed := cfg.Clone()
	changed.Profiles[0].Push = nil
	if sent, failed := n.Dispatch(t.Context(), *p, changed, nil); sent+failed != 0 {
		t.Fatal("delivery continued after opt-out", sent, failed)
	}
}
