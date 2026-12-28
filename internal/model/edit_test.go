package model

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func sameNameFixture(t *testing.T) *Settings {
	t.Helper()
	s := readSettings(t, baseJSON)
	p := &s.Profiles[0]
	a := &p.Tasks[0]
	a.Name = "同名理智作战"
	a.Params["metadata"] = []any{map[string]any{"n": json.Number("18446744073709551615")}}
	b := a.Clone()
	b.ID = taskB
	b.Enabled = false
	b.Params["times"] = json.Number("13")
	p.Tasks = append(p.Tasks, b)
	clock := NewTimer("08:00")
	clock.Enabled = true
	clock.TaskIDs = &[]string{taskA}
	p.Timers = []Timer{clock, NewTimer("08:00"), NewTimer("08:00"), NewTimer("08:00")}
	p.Timers[2].TaskIDs = &[]string{}
	p.Timers[3].TaskIDs = &[]string{taskA, taskB}
	return s
}

func TestSameNameEditsAndTimerReferences(t *testing.T) {
	s := sameNameFixture(t)
	initial := writeSettings(t, s)
	draft := s.Clone()
	p := &draft.Profiles[0]
	if err := p.MoveTask(taskB, 0); err != nil {
		t.Fatal(err)
	}
	p.Tasks[p.TaskIndex(taskA)].Params["times"] = 3
	if writeSettings(t, s) != initial {
		t.Fatal("draft mutated original before save")
	}
	if err := p.MoveTask(taskA, 0); err != nil || p.Tasks[0].ID != taskA {
		t.Fatal("move toward start failed")
	}
	if err := p.MoveTask(taskA, 1); err != nil {
		t.Fatal(err)
	}
	draft = readSettings(t, writeSettings(t, draft))
	p = &draft.Profiles[0]
	b, a := p.Tasks[0], p.Tasks[1]
	if b.ID != taskB || b.Enabled || b.Params["times"] != json.Number("13") || a.ID != taskA || !a.Enabled ||
		a.Params["times"] != json.Number("3") || a.Name != b.Name {
		t.Fatal("edit targeted the wrong same-name card")
	}
	if a.Params["metadata"].([]any)[0].(map[string]any)["n"] != json.Number("18446744073709551615") {
		t.Fatal("unrelated large number changed")
	}
	if !p.Timers[0].Includes(a) || p.Timers[0].Includes(b) || p.Timers[2].Includes(a) || !p.Timers[1].Includes(a) {
		t.Fatal("reorder changed timer scope")
	}
	if err := p.SetTaskEnabled(taskA, false); err != nil || p.Timers[0].Includes(p.Tasks[1]) || !p.Timers[0].Enabled ||
		!slices.Equal(*p.Timers[0].TaskIDs, []string{taskA}) {
		t.Fatal("disable must keep the explicit selection")
	}
	if err := p.SetTaskEnabled(taskA, true); err != nil || !p.Timers[0].Includes(p.Tasks[1]) {
		t.Fatal("re-enable lost timer selection")
	}
	id, err := p.DuplicateTask(taskA)
	if err != nil || !validID(id) || id == taskA || p.TaskIndex(id) != 2 || p.Tasks[2].Enabled {
		t.Fatal("duplicate must start disabled with a new ID directly after the original")
	}
	p.Tasks[2].Params["metadata"].([]any)[0].(map[string]any)["n"] = 0
	if p.Tasks[1].Params["metadata"].([]any)[0].(map[string]any)["n"] != json.Number("18446744073709551615") {
		t.Fatal("duplicate shares nested parameters")
	}
	if err := p.RemoveTask(taskA); err != nil {
		t.Fatal(err)
	}
	if p.Timers[0].Enabled || p.Timers[0].TaskIDs == nil || len(*p.Timers[0].TaskIDs) != 0 ||
		p.Timers[1].TaskIDs != nil || p.Timers[2].TaskIDs == nil || !slices.Equal(*p.Timers[3].TaskIDs, []string{taskB}) {
		t.Fatal("removal widened a scope or changed unrelated timers")
	}
	encoded := writeSettings(t, draft)
	if strings.Count(encoded, `"task_ids": []`) != 2 {
		t.Fatal("explicit empty timer scope missing on disk")
	}
	q := readSettings(t, encoded).Profiles[0]
	if q.Timers[0].TaskIDs == nil || len(*q.Timers[0].TaskIDs) != 0 {
		t.Fatal("removed selection widened on reload")
	}
}

func TestStaleEditsAreAtomic(t *testing.T) {
	s := sameNameFixture(t)
	p := &s.Profiles[0]
	before := writeSettings(t, s)
	_, dupErr := p.DuplicateTask("missing")
	for _, err := range []error{dupErr, p.SetTaskEnabled("missing", true), p.RemoveTask("missing"),
		p.MoveTask("missing", 0), p.MoveTask(taskA, -1), p.MoveTask(taskA, len(p.Tasks))} {
		if err == nil {
			t.Fatal("accepted stale edit")
		}
	}
	if before != writeSettings(t, s) {
		t.Fatal("failed edits mutated the profile")
	}
}

func TestProfileCopyRemapsOnlyKnownIDs(t *testing.T) {
	s := sameNameFixture(t)
	p := &s.Profiles[0]
	p.Push["bark"] = map[string]any{"target": "sentinel", "enabled": true}
	p.ScheduledPower = true
	p.AfterQueue = Actions{"close_game", "sleep"}
	last := "2026-12-28"
	p.Timers[0].Last = &last
	p.Timers[3].TaskIDs = &[]string{NewID(), taskB, taskA}
	before := writeSettings(t, s)
	copy := p.Duplicate("副本")
	if copy.ID == p.ID || copy.Name != "副本" || len(copy.Push) != 0 || copy.ScheduledPower ||
		!slices.Equal(copy.AfterQueue, p.AfterQueue) || copy.Tasks[0].ID == taskA || copy.Tasks[1].ID == taskB ||
		!copy.Tasks[0].Enabled || copy.Tasks[1].Enabled {
		t.Fatal("incorrect duplicate profile state")
	}
	for i, clock := range copy.Timers {
		if clock.Enabled || clock.Last != nil || clock.ID == p.Timers[i].ID {
			t.Fatal("copied timer retained execution state")
		}
	}
	want := []string{copy.Tasks[0].ID, copy.Tasks[1].ID}
	slices.Sort(want)
	if !slices.Equal(*copy.Timers[0].TaskIDs, []string{copy.Tasks[0].ID}) || copy.Timers[1].TaskIDs != nil ||
		copy.Timers[2].TaskIDs == nil || len(*copy.Timers[2].TaskIDs) > 0 || !slices.Equal(*copy.Timers[3].TaskIDs, want) {
		t.Fatal("incorrect timer remapping")
	}
	copy.Device["client"] = "txwy"
	if before != writeSettings(t, s) {
		t.Fatal("copy modified the source")
	}
	s.Profiles = append(s.Profiles, copy)
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestEditorDraftPresets(t *testing.T) {
	for kind := range taskDefaults {
		draft := DraftTask(kind)
		if draft.Enabled || draft.Kind != kind || draft.Days != everyDay() || !validID(draft.ID) || draft.Params == nil {
			t.Fatalf("invalid %s draft", kind)
		}
	}
	if DraftTask("Fight").Params["stage"] != nil || DraftTask("Fight").Params["series"] != NewTask("Fight").Params["series"] ||
		len(DraftTask("Infrast").Params["facility"].([]any)) > 0 || DraftTask("Recruit").Params["times"] != 0 {
		t.Fatal("editor draft unexpectedly selected targets")
	}
	paths := ADBCandidates("/private/test-user")
	if len(paths) != 10 || paths[0] != "/opt/homebrew/bin/adb" || paths[9] != "/private/test-user/Library/Android/sdk/platform-tools/adb" ||
		len(ADBCandidates("")) != 9 {
		t.Fatal("incorrect ADB candidate order")
	}
}

func TestCopilotSourceAndWorkspace(t *testing.T) {
	for _, src := range []string{"maa://42", "prts://42", "42", "https://zoot.plus/#/operation/42",
		"https://www.prts.plus/copilot/42", "https://prts.plus/?operationId=42", "local://asset", "builtin://file.json", "/tmp/中文.json"} {
		id, ok := singleSource(src)
		if !ok || id != 0 && id != 42 {
			t.Errorf("valid source rejected: %s", src)
		}
	}
	for _, src := range []string{"", "maa://0", "prts://abc", "maa://s42", "s/42", "https://prts.plus/#/operation-set/42",
		"https://other.example/copilot/42", "https://prts.plus/?setId=42", "4294967296", "bad\x00file"} {
		if _, ok := singleSource(src); ok {
			t.Errorf("bad source accepted: %s", src)
		}
	}
	p := BlankProfile("作业")
	id := uint32(42)
	p.Copilot.Single = &Entry{Filename: "local://ref", Kind: "Paradox", WindowsID: &id}
	p.Copilot.Options = map[string]any{"formation": true, "support_unit_usage": 3, "formation_index": 4}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	other := p.Clone()
	*other.Copilot.Single.WindowsID = 0
	if *p.Copilot.Single.WindowsID != 42 || other.Validate() == nil {
		t.Fatal("invalid copied workspace")
	}
	p.Copilot.Single.Filename = "maa://43"
	if p.Validate() == nil {
		t.Fatal("mismatched Windows ID accepted")
	}
	p.Copilot.Single.Filename = "maa://42"
	p.Copilot.Single.NavNameOverride = "错误:值"
	if p.Validate() == nil {
		t.Fatal("invalid navigation name accepted")
	}
}
