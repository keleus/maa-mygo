package coreevents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
)

type recoveryFixture struct {
	running, frozen, ready bool
	restarts, stops        int
	events                 []maacore.Event
	tasks                  []model.Task
}

func (f *recoveryFixture) Reset()                        {}
func (f *recoveryFixture) Frozen(context.Context) bool   { return f.frozen }
func (f *recoveryFixture) Restart(context.Context) error { f.restarts++; return nil }
func (f *recoveryFixture) Ready(context.Context) bool    { return f.ready }
func (f *recoveryFixture) Running() bool                 { return f.running }
func (f *recoveryFixture) Stop() error                   { f.stops++; f.running = false; return nil }
func (f *recoveryFixture) Append(kind string, p map[string]any) (int32, error) {
	f.tasks = append(f.tasks, model.Task{Kind: kind, Params: p})
	return int32(len(f.tasks) + 1), nil
}
func (f *recoveryFixture) Start() error { f.running = true; return nil }
func (f *recoveryFixture) Next(context.Context) (maacore.Event, error) {
	if len(f.events) == 0 {
		return maacore.Event{}, context.DeadlineExceeded
	}
	e := f.events[0]
	f.events = f.events[1:]
	return e, nil
}
func rogueEvent(code int32, id, what, task string) maacore.Event {
	return maacore.Event{Code: code, Data: map[string]any{"taskchain": "Roguelike", "taskid": json.Number(id), "what": what, "details": map[string]any{"task": task, "name": "点化"}}}
}

func TestRogueRecovery(t *testing.T) {
	f := &recoveryFixture{running: true, frozen: true}
	b := Batch{}
	b.Track(1)
	task := model.NewTask("Roguelike")
	task.Params["starts_count"] = json.Number("5")
	task.Params["recover_frozen_game"] = true
	b.WatchRoguelike(f, task, map[string]any{"address": "fixture"})
	b.recovery.watch = f
	step := func(events ...maacore.Event) {
		t.Helper()
		f.events = append(f.events, events...)
		if done, err := b.Poll(t.Context(), f, io.Discard); done || err != nil {
			t.Fatalf("early completion %v %v", done, err)
		}
	}
	step(rogueEvent(20001, "1", "", "StartExplore"))
	step(rogueEvent(20003, "9", "StageInfo", ""))
	if f.stops != 0 {
		t.Fatal("stopped outside battle")
	}
	step(rogueEvent(20003, "1", "StageInfo", ""))
	if f.stops != 1 || f.restarts != 0 {
		t.Fatal("wrong stop order")
	}
	step(rogueEvent(10004, "9", "", ""))
	if f.restarts != 0 {
		t.Fatal("stale stop acknowledged")
	}
	step(rogueEvent(10004, "1", "", ""))
	if f.restarts != 1 || len(f.tasks) != 0 {
		t.Fatal("started before Android ready")
	}
	f.ready = true
	step()
	if len(f.tasks) != 1 || f.tasks[0].Kind != "StartUp" || f.tasks[0].Params["start_game_enabled"] != false {
		t.Fatal(f.tasks)
	}
	f.running = false
	step(maacore.Event{Code: 3, Data: map[string]any{"finished_tasks": []any{json.Number("2")}}})
	b.idle = time.Now().Add(-time.Second)
	step()
	if len(f.tasks) != 2 || f.tasks[1].Kind != "Roguelike" || f.tasks[1].Params["starts_count"] != int64(4) || f.tasks[1].Params["recover_frozen_game"] != nil || task.Params["starts_count"] != json.Number("5") {
		t.Fatal(f.tasks)
	}
	f.events = []maacore.Event{rogueEvent(20003, "3", "StageInfo", "")}
	if _, err := b.Poll(t.Context(), f, io.Discard); err == nil || !strings.Contains(err.Error(), "再次卡死") || f.restarts != 1 {
		t.Fatal(err, f.restarts)
	}
}

func TestRecoveryGuardrails(t *testing.T) {
	f := &recoveryFixture{}
	for _, p := range []map[string]any{{}, {"mode": 1, "recover_frozen_game": true}, {"recover_frozen_game": false}} {
		b := Batch{}
		b.WatchRoguelike(f, model.Task{Kind: "Roguelike", Params: p}, nil)
		if b.recovery != nil {
			t.Fatal(p)
		}
	}
	for _, p := range []map[string]any{{"starts_count": 1}, {"starts_count": 3, "investments_count": 1}} {
		b := Batch{recovery: &recovery{core: f, watch: f, params: p, phase: loggingIn, starts: 1, until: time.Now().Add(time.Minute)}, completed: true, idle: time.Now().Add(-time.Second)}
		if _, err := b.Poll(t.Context(), f, io.Discard); err == nil || len(f.tasks) != 0 {
			t.Fatal(err, f.tasks)
		}
	}
	b := Batch{recovery: &recovery{core: f, watch: f, phase: stopping, stopped: true, until: time.Now().Add(time.Second)}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.Poll(ctx, f, io.Discard); !errors.Is(err, context.Canceled) || f.restarts != 0 {
		t.Fatal(err)
	}
	b.recovery.until = time.Now().Add(-time.Second)
	if _, err := b.Poll(t.Context(), f, io.Discard); err == nil || f.restarts != 0 {
		t.Fatal(err)
	}
}

func TestRepeatedBattleExitStopsEvenWithoutRecovery(t *testing.T) {
	b := Batch{}
	for i := 1; i <= 12; i++ {
		err := b.process(rogueEvent(20001, "1", "", "RoguelikeBattleExitBegin"), io.Discard)
		if (err != nil) != (i == 12) {
			t.Fatal(i, err)
		}
	}
}
