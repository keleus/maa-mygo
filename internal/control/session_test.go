package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
)

func TestCommandSchema(t *testing.T) {
	for _, line := range []string{
		`{}`, `null`, `[]`, `{"op":"start"}{}`, `{"op":"start","op":"quit"}`,
		`{"op":"click","x":1}`, `{"op":"click","x":1.1,"y":0}`, `{"op":"click","x":"0","y":0}`,
		`{"op":"click","x":1,"y":0,"repeat":2}`, `{"op":"click","x":null,"y":0}`,
		`{"op":"click","x":2147483648,"y":1}`, `{"op":"Click","x":0,"y":0}`,
		`{"op":"append","kind":"Fight","params":null}`, `{"op":"append","kind":"Fight","params":[]}`,
		`{"op":"append","kind":"Fight","id":1}`, `{"op":"set_params","id":1}`, `{"op":"quit","x":0}`,
		`{"op":"screenshot","Path":"bad.png"}`, `{"op":"wait","extra":true}`,
	} {
		if _, err := parseCommand(line); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
	for _, line := range []string{
		`{"op":"click","x":0,"y":0}`, `{"op":"append","kind":"Fight"}`, `{"op":"screenshot","path":"a.png"}`,
		`{"op":"set_params","params":{"times":1},"id":1}`, `{"op":"wait"}`, `{"op":"start"}`, `{"op":"quit"}`, `{"op":"stop"}`,
	} {
		if _, err := parseCommand(line); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
	cmd, err := parseCommand(`{"op":"append","kind":"Custom","params":{"n":9007199254740993}}`)
	if err != nil || cmd.params["n"] != json.Number("9007199254740993") {
		t.Fatal("parameter lost precision")
	}
}

func TestPatchedPreservesDefaultsAndRejectsIndirectTasks(t *testing.T) {
	original := model.NewTask("Fight")
	task, err := patched(original, map[string]any{"medicine": 2}, false)
	if err != nil {
		t.Fatal(err)
	}
	next, err := patched(task, map[string]any{"times": 1}, true)
	if err != nil || next.Params["medicine"] != 2 || next.Params["stage"] != "1-7" ||
		task.Params["times"] != nil || original.Params["medicine"] != json.Number("0") {
		t.Fatalf("mutated original or lost fields: %v %v", next, err)
	}
	for _, patch := range []map[string]any{{"stage": "CE-6"}, {"times": 0}, {"series": 11}, {"timse": 2}} {
		if _, err := patched(task, patch, true); err == nil {
			t.Fatal(patch)
		}
	}
	for kind, patch := range map[string]map[string]any{
		"Recruit": {"recruit_limit": 2}, "Fight": {"inventory_target": false}, "Infrast": {"cycle_plan": false},
		"Mall": {"visit_friends_once": false}, "Stock": {}, "UserDataUpdate": {}, "Unknown": {},
	} {
		if _, err := patched(model.NewTask(kind), patch, false); err == nil {
			t.Fatal(kind)
		}
	}
}

type fakeController struct {
	lastKind            string
	appends, updates    []map[string]any
	running             bool
	starts, stops, taps int
	events              []maacore.Event
	capture             func(string) ([]byte, error)
}

func (c *fakeController) Append(kind string, p map[string]any) (int32, error) {
	c.appends = append(c.appends, p)
	c.lastKind = kind
	return int32(len(c.appends)), nil
}

func (c *fakeController) SetParams(_ int32, p map[string]any) error {
	c.updates = append(c.updates, p)
	return nil
}

func (c *fakeController) Start() error {
	c.starts++
	c.running = true
	if c.lastKind == "Custom" {
		c.events = []maacore.Event{
			{Code: 10002, Data: map[string]any{"taskchain": "Custom", "taskid": json.Number("1")}},
			{Code: 3},
		}
	}
	return nil
}

func (c *fakeController) Next(ctx context.Context) (maacore.Event, error) {
	if len(c.events) == 0 {
		select {
		case <-ctx.Done():
			return maacore.Event{}, ctx.Err()
		case <-time.After(time.Millisecond):
			return maacore.Event{}, context.DeadlineExceeded
		}
	}
	e := c.events[0]
	c.events = c.events[1:]
	if e.Code == 3 {
		c.running = false
	}
	return e, nil
}

func (c *fakeController) Running() bool                             { return c.running }
func (c *fakeController) Stop() error                               { c.stops++; c.running = false; return nil }
func (c *fakeController) Click(context.Context, int32, int32) error { c.taps++; return nil }
func (c *fakeController) BorrowScreenshot(_ context.Context, format string) ([]byte, error) {
	return c.capture(format)
}

func script(t *testing.T, core *fakeController, lines ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var out bytes.Buffer
	err := run(ctx, core, map[string]any{"client": "YoStarJP"}, strings.NewReader(strings.Join(lines, "\n")), &out, 0)
	return out.String(), err
}

func TestTwoBatchesAndLivePatch(t *testing.T) {
	c := &fakeController{}
	out, err := script(t, c,
		`{"op":"append","kind":"Custom","params":{"task_names":["Stop"]}}`,
		`{"op":"start"}`, `{"op":"wait"}`,
		`{"op":"append","kind":"Fight","params":{"stage":"1-7","times":4,"medicine":2}}`,
		`{"op":"set_params","id":2,"params":{"times":3}}`, `{"op":"start"}`,
		`{"op":"set_params","id":2,"params":{"times":1}}`, `{"op":"stop"}`)
	if err != nil || c.starts != 2 || c.stops != 1 || len(c.updates) != 2 {
		t.Fatalf("session: %v %v %s", c, err, out)
	}
	if !strings.Contains(out, "@maa 执行完成 · 自定义任务") || !strings.Contains(out, `@control {"completed":true}`) ||
		strings.Count(out, `@control {"updated":2}`) != 2 || !strings.Contains(out, `@control {"closing":true}`) {
		t.Fatal(out)
	}
	if got := c.updates[1]; got["medicine"] != json.Number("2") || got["times"] != json.Number("1") ||
		got["stage"] != "1-7" || got["server"] != "JP" || got["client_type"] != "YoStarJP" {
		t.Fatal(got)
	}
}

func TestSessionErrorsStopAndDoNotConsumeFurtherOperations(t *testing.T) {
	const appendFight = `{"op":"append","kind":"Fight"}`
	const start = `{"op":"start"}`
	const tap = `{"op":"click","x":1,"y":2}`
	for _, lines := range [][]string{
		{appendFight, start},
		{appendFight, start, tap},
		{appendFight, start, `{"op":"set_params","id":1,"params":{"stage":"CE-6"}}`, tap},
		{appendFight, start, `{"op":"bad"}`, tap},
	} {
		c := &fakeController{}
		if _, err := script(t, c, lines...); err == nil || c.stops != 1 || c.taps > 0 {
			t.Fatalf("lines %v: %v, %v", lines, c, err)
		}
	}
	for _, lines := range [][]string{
		{start}, {`{"op":"wait"}`}, {appendFight, `{"op":"set_params","id":1,"params":{}}`},
		{`{"op":"append","kind":"Custom","params":{"task_names":["Stop"]}}`, `{"op":"set_params","id":1,"params":{"task_names":["Stop"]}}`},
		{`{"op":"append","kind":"Custom","params":{"task_names":["Stop"]}}`, start, `{"op":"wait"}`,
			`{"op":"set_params","id":1,"params":{"times":1}}`},
	} {
		c := &fakeController{}
		if _, err := script(t, c, lines...); err == nil || len(c.updates) != 0 {
			t.Fatalf("lines %v: %v, %v", lines, c, err)
		}
	}
	if _, err := script(t, &fakeController{}, "", "  "); err != nil {
		t.Fatal(err)
	}
}

func TestFrameNeverOverwritesDestination(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "frame.png")
	cmd := fmt.Sprintf(`{"op":"screenshot","path":%q}`, path)
	c := &fakeController{capture: func(format string) ([]byte, error) {
		if format != "png" {
			t.Fatal(format)
		}
		return []byte("image"), nil
	}}
	if _, err := script(t, c, cmd); err != nil {
		t.Fatal(err)
	}
	if _, err := script(t, c, cmd); err == nil {
		t.Fatal("replaced existing file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "image" {
		t.Fatal(b, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	c.capture = func(string) ([]byte, error) {
		return []byte("new image"), os.WriteFile(path, []byte("other writer"), 0600)
	}
	if _, err := script(t, c, cmd); err == nil {
		t.Fatal("overwrote concurrent writer")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "other writer" {
		t.Fatal(b, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal("temporary files leaked", files, err)
	}
}

func TestCanceledInputReturns(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, &fakeController{}, nil, r, io.Discard, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestExecutionLimitStopsActiveBatch(t *testing.T) {
	c := &fakeController{}
	in := strings.NewReader(`{"op":"append","kind":"Fight"}
{"op":"start"}
{"op":"wait"}
`)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := run(ctx, c, nil, in, io.Discard, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "执行时限") || c.stops != 1 {
		t.Fatalf("expected execution limit and exactly one stop, got %v, %v", c, err)
	}
}
