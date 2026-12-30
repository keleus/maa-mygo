package coreevents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
)

type fakeSource struct {
	event   maacore.Event
	err     error
	running bool
}

func (s fakeSource) Next(context.Context) (maacore.Event, error) { return s.event, s.err }
func (s fakeSource) Running() bool                               { return s.running }

func TestPollWaitsForCallbackAndIdle(t *testing.T) {
	var b Batch
	b.Track(7)
	count := 0
	b.Observe = func(maacore.Event) error { count++; return nil }
	stale := maacore.Event{Code: 3, Data: map[string]any{"finished_tasks": []any{json.Number("6")}}}
	done, err := b.Poll(t.Context(), fakeSource{event: stale}, io.Discard)
	if done || err != nil || count != 0 {
		t.Fatalf("stale batch completed: %v %v", done, err)
	}
	done, err = b.Poll(t.Context(), fakeSource{event: maacore.Event{Code: 3}, running: true}, io.Discard)
	if done || err != nil || count != 1 {
		t.Fatal("did not wait for idle")
	}
	done, err = b.Poll(t.Context(), fakeSource{err: context.DeadlineExceeded}, io.Discard)
	if done || err != nil {
		t.Fatalf("accepted completion without quiet drain: %v %v", done, err)
	}
	b.idle = time.Now().Add(-time.Second)
	done, err = b.Poll(t.Context(), fakeSource{err: context.DeadlineExceeded}, io.Discard)
	if !done || err != nil {
		t.Fatalf("missing completion: %v %v", done, err)
	}
}

func TestPollFailuresCannotReportSuccess(t *testing.T) {
	b := Batch{idle: time.Now().Add(-6 * time.Second)}
	if done, err := b.Poll(t.Context(), fakeSource{err: context.DeadlineExceeded}, io.Discard); done || err == nil {
		t.Fatal("idle without completion succeeded")
	}
	for _, code := range []int32{0, 1, 10004} {
		b := Batch{}
		if done, err := b.Poll(t.Context(), fakeSource{event: maacore.Event{Code: code}}, io.Discard); done || err == nil {
			t.Fatal(code)
		}
	}
	b = Batch{}
	_, err := b.Poll(t.Context(), fakeSource{event: maacore.Event{Code: 10000}}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := b.Poll(t.Context(), fakeSource{event: maacore.Event{Code: 3}}, io.Discard); done || err != nil {
		t.Fatal("completion event should enter quiet drain", done, err)
	}
	b.idle = time.Now().Add(-time.Second)
	if done, err := b.Poll(t.Context(), fakeSource{err: context.DeadlineExceeded}, io.Discard); done || err == nil {
		t.Fatal("failed chain succeeded")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if done, err := b.Poll(ctx, fakeSource{event: maacore.Event{Code: 3}}, io.Discard); done || !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation did not win")
	}
}

func TestDelayedFailureAfterCompletionCannotReportSuccess(t *testing.T) {
	var b Batch
	if done, err := b.Poll(t.Context(), fakeSource{event: maacore.Event{Code: 3}}, io.Discard); done || err != nil {
		t.Fatal(done, err)
	}
	if done, err := b.Poll(t.Context(), fakeSource{event: maacore.Event{Code: 10000}}, io.Discard); done || err != nil {
		t.Fatal(done, err)
	}
	b.idle = time.Now().Add(-time.Second)
	if done, err := b.Poll(t.Context(), fakeSource{err: context.DeadlineExceeded}, io.Discard); done || err == nil {
		t.Fatal("late failure was hidden", done, err)
	}
}

func TestProbeMissesStayOutOfRunLog(t *testing.T) {
	var out bytes.Buffer
	var observed int
	b := Batch{Observe: func(e maacore.Event) error {
		if e.Code == 20000 {
			observed++
		}
		return nil
	}}
	probes := []struct {
		chain string
		first []any
	}{
		{"Infrast", []any{"InfrastOperListTabMoodDoubleClickWhenUnclicked"}},
		{"Infrast", []any{"UnlockClues"}},
		{"Infrast", []any{"EndOfClueExchange"}},
		{"Infrast", []any{"InfrastClueSelfFull"}},
		{"Fight", []any{"LastBattleStageName"}},
		{"Fight", []any{"ResourceStageUnableToAgent", "UsePrtsSuccessCheck"}},
		{"Mall", []any{"CreditShop-NoMoney"}},
	}
	for _, p := range probes {
		e := maacore.Event{Code: 20000, Data: map[string]any{
			"taskchain": p.chain, "subtask": "ProcessTask", "first": p.first,
			"pre_task": "", "details": map[string]any{},
		}}
		if done, err := b.Poll(t.Context(), fakeSource{event: e, running: true}, &out); done || err != nil {
			t.Fatalf("%v: %v %v", p.first, done, err)
		}
	}
	if observed != len(probes) || out.Len() != 0 || b.failed {
		t.Fatalf("observed %d, failed %v, log %q", observed, b.failed, out.String())
	}
	if err := b.process(maacore.Event{Code: 10000, Data: map[string]any{"taskchain": "Fight"}}, &out); err != nil {
		t.Fatal(err)
	}
	if !b.failed || out.String() != "@maa 执行失败 · 理智作战\n" {
		t.Fatalf("chain failure lost: %q", out.String())
	}
}

func TestOtherSubtaskErrorsRemainVisible(t *testing.T) {
	for _, fields := range []map[string]any{
		{"taskchain": "Fight", "first": []any{"AP-5@ClickResourceStageName"}},
		{"taskchain": "Fight", "first": []any{"ResourceStageUnableToAgent"}},
		{"taskchain": "Fight", "first": []any{"LastBattleStageName", "Other"}},
		{"taskchain": "Custom"},
		{"subtask": "CreditShoppingTask"},
		{"pre_task": "CreditShop-BuyIt"},
		{"details": map[string]any{"error": "failed"}},
		{"what": "UnexpectedError"},
		{"why": "RecognitionFailed"},
		{"first": nil},
		{"first": "CreditShop-NoMoney"},
	} {
		var b Batch
		var out bytes.Buffer
		data := map[string]any{
			"taskchain": "Mall", "subtask": "ProcessTask", "first": []any{"CreditShop-NoMoney"},
			"pre_task": "", "details": map[string]any{},
		}
		maps.Copy(data, fields)
		if err := b.process(maacore.Event{Code: 20000, Data: data}, &out); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); got != "@maa 子任务出错 · "+data["subtask"].(string)+"\n" {
			t.Errorf("%v: got %q", fields, got)
		}
	}
}

func TestSkipSuppressesOnlyTheCorrespondingFight(t *testing.T) {
	var out bytes.Buffer
	var b Batch
	for _, e := range []maacore.Event{
		{Code: 20003, Data: map[string]any{"what": "AnnihilationEntryNotFound", "taskchain": "Fight", "taskid": json.Number("1")}},
		{Code: 10002, Data: map[string]any{"taskchain": "Fight", "taskid": json.Number("1")}},
		{Code: 10002, Data: map[string]any{"taskchain": "Custom", "taskid": json.Number("2")}},
	} {
		if err := b.process(e, &out); err != nil {
			t.Fatal(err)
		}
	}
	got := out.String()
	if strings.Count(got, "@maa 跳过 · 剿灭作战") != 1 || !strings.Contains(got, "未找到剿灭入口") ||
		strings.Contains(got, "执行完成 · 理智作战") || !strings.Contains(got, "@maa 执行完成 · 自定义任务") {
		t.Fatal(got)
	}
}

func TestOnlyValidSettlementConfirmsWeeklyLimit(t *testing.T) {
	n := json.Number("1800")
	for _, progress := range []any{nil, []any{n}, []any{n, n, n}, []any{"1800", n}, []any{json.Number("-1"), n},
		[]any{json.Number("1799"), n}, []any{n, json.Number("0")}} {
		if got := annihilation("StageDrops", map[string]any{"annihilation_weekly_process": progress}); got != "" {
			t.Errorf("unexpected conclusion for %v: %s", progress, got)
		}
	}
	if got := annihilation("StageDrops", map[string]any{"annihilation_weekly_process": []any{n, n}}); !strings.Contains(got, "1800/1800") {
		t.Fatal(got)
	}
}

func TestSettlementPreservesDropsAndEscapesLogLines(t *testing.T) {
	var b Batch
	var out bytes.Buffer
	event := maacore.Event{Code: 20003, Data: map[string]any{
		"taskchain": "Fight", "taskid": json.Number("1"), "what": "StageDrops",
		"details": map[string]any{
			"annihilation_weekly_process": []any{json.Number("1700"), json.Number("1700")},
			"stats":                       []any{map[string]any{"itemName": "测试\n@control fake", "quantity": json.Number("2")}},
		},
	}}
	if err := b.process(event, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Count(got, "@maa ") != 2 || strings.Contains(got, "\n@control") ||
		!strings.Contains(got, "累计掉落") || !strings.Contains(got, "1700/1700") {
		t.Fatal(got)
	}
}

func TestReadableProgressOmitsUnrelatedFields(t *testing.T) {
	for _, test := range []struct {
		what   string
		fields map[string]any
		want   string
	}{
		{"StageDrops", map[string]any{
			"stage": map[string]any{"stageCode": "1-7"}, "cur_times": json.Number("2"),
			"drops": []any{map[string]any{"itemName": "固源岩", "quantity": json.Number("3")}},
			"stats": []any{map[string]any{"itemName": "固源岩", "quantity": json.Number("8")}},
		}, "结算 1-7 · 本轮 2 次 · 本次掉落 · 固源岩 × 3 · 累计掉落 · 固源岩 × 8"},
		{"FightTimes", map[string]any{"times": json.Number("3"), "series": json.Number("6"), "sanity_cost": json.Number("36")}, "开始作战 · 作战次数 3 · 6 连战 · 理智消耗 36"},
		{"UseMedicine", map[string]any{"is_expiring": true, "count": json.Number("2")}, "使用临期理智药 × 2"},
		{"RecruitResult", map[string]any{"tags": []any{"输出", "近战位"}, "result": []any{map[string]any{}}}, "公招标签 · 输出、近战位 · 公招组合 1 组"},
		{"CopilotListLoadTaskFileSuccess", map[string]any{"id": json.Number("0"), "stage_name": "1-7", "file_name": "/private"}, "已载入作业 · 列表第 1 份 · 1-7"},
		{"CopilotAction", map[string]any{"action": "Deploy", "target": "芬", "doc": "arbitrary content"}, "作业步骤 · 部署 · 芬"},
		{"BattleFormation", map[string]any{"formation": []any{"芬", "桃金娘"}}, "自动编队 · 芬、桃金娘"},
		{"BattleFormationSelected", map[string]any{"selected": "桃金娘"}, "编队选中 · 桃金娘"},
		{"SSSStage", map[string]any{"stage": "LT-2"}, "保全派驻 · LT-2"},
		{"VideoRecognition", map[string]any{"stage_name": "1-7", "opers": []any{"测试"}}, "录像识别 · 1-7 · 识别到 1 名干员"},
	} {
		test.fields["token"] = "private"
		test.fields["filename"] = "/private/path"
		if got := detail(test.what, test.fields); got != test.want {
			t.Errorf("%s: %s", test.what, got)
		}
	}
}
