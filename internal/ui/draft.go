// Package ui presents the native MaaMyGO desktop. The workbench owns all
// persistence, runtime access and background jobs.
package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/workbench"
)

// Keep text as entered, including temporarily invalid numbers. A draft is
// owned by a task, never by a recycled list row or the current inspector.
type taskDraft struct {
	task     workbench.Task
	kind     workbench.Kind
	name     *ui.Signal[string]
	enabled  *ui.Signal[bool]
	days     *ui.Signal[[7]bool]
	stages   *stagePlan
	fields   map[string]*parameter
	other    []*parameter
	tab      *ui.Signal[int]
	reveal   *ui.Signal[*parameter]
	rawMode  *ui.Signal[bool]
	raw      *ui.Signal[string]
	rawStart string
	replaced bool
}

type parameter struct {
	spec      catalog.Field
	initial   string
	defaultOn bool
	value     *ui.Signal[string]
	flag      *ui.Signal[bool]
}

var fightOptions = []string{"times", "series", "medicine", "stone", "medicine_expire_days"}
var fightKeys = append([]string{"stage", "backup_stages"}, fightOptions...)

// The editor treats all rows alike. Only the saved task distinguishes the
// first entry from the others. An empty backup_stages array keeps the mode
// enabled even when there is only one row.
type stagePlan struct {
	alternate    *ui.Signal[bool]
	rows         *ui.Signal[[]*ui.Signal[string]]
	initial      []string
	wasAlternate bool
}

func newStagePlan(params map[string]any) *stagePlan {
	stage, _ := params["stage"].(string)
	codes := []string{stage}
	switch backups := params["backup_stages"].(type) {
	case []string:
		codes = append(codes, backups...)
	case []any:
		for _, raw := range backups {
			if code, ok := raw.(string); ok {
				codes = append(codes, code)
			}
		}
	}
	rows := make([]*ui.Signal[string], len(codes))
	for i, code := range codes {
		rows[i] = ui.NewSignal(code)
	}
	alternate := params["backup_stages"] != nil
	return &stagePlan{alternate: ui.NewSignal(alternate), rows: ui.NewSignalFunc(rows, slices.Equal), initial: codes, wasAlternate: alternate}
}

func (p *stagePlan) changed() bool {
	rows := p.rows.Get()
	if p.alternate.Get() != p.wasAlternate {
		return true
	}
	if !p.wasAlternate {
		return rows[0].Get() != p.initial[0]
	}
	if len(rows) != len(p.initial) {
		return true
	}
	for i, row := range rows {
		if row.Get() != p.initial[i] {
			return true
		}
	}
	return false
}

func (p *stagePlan) write(params map[string]any) {
	rows := p.rows.Peek()
	params["stage"] = rows[0].Peek()
	if !p.alternate.Peek() {
		delete(params, "backup_stages")
		if rows[0].Peek() == "" {
			delete(params, "stage")
		}
		return
	}
	backups := make([]any, len(rows)-1)
	for i, row := range rows[1:] {
		backups[i] = row.Peek()
	}
	params["backup_stages"] = backups
}

func (p *parameter) text() string {
	if p.flag != nil {
		if p.flag.Get() == (p.initial == "true" || p.defaultOn) {
			return p.initial
		}
		if p.flag.Get() {
			return "true"
		}
		return "false"
	}
	return p.value.Get()
}

func (p *parameter) parse(fight bool) (any, error) {
	if p.spec.Type == "numbers" && p.text() == "" {
		// Recruit requires both arrays even when no stars are selected.
		return []any{}, nil
	}
	v, err := catalog.Parse(p.spec, p.text())
	if err != nil {
		return nil, err
	}
	if fight && p.spec.Key == "times" && v == 0 {
		return nil, errors.New("作战次数应大于 0，留空则不限次数")
	}
	return v, nil
}

// An invalid value still needs a correction even if a switch has just made
// the option inactive. Untouched legacy fields are left alone.
func (p *parameter) needsCorrection() bool {
	if p.text() == p.initial {
		return false
	}
	_, err := p.parse(false)
	return err != nil
}

func newDraft(task workbench.Task, kind workbench.Kind) *taskDraft {
	d := &taskDraft{
		task: task, kind: kind, name: ui.NewSignal(task.Name), enabled: ui.NewSignal(task.Enabled), days: ui.NewSignal(task.Days),
		tab: ui.NewSignal(0), reveal: ui.NewSignal[*parameter](nil), rawMode: ui.NewSignal(false), raw: ui.NewSignal(""),
	}
	// Fight summaries use the stage and count even outside the inspector.
	if task.Kind == "Fight" {
		d.stages = newStagePlan(task.Params)
		d.prepareFields()
	}
	return d
}

func (d *taskDraft) prepareFields() {
	if d.fields != nil {
		return
	}
	task := d.task
	spec, _ := catalog.Lookup(task.Kind)
	d.fields = make(map[string]*parameter, len(spec.Fields))
	for _, f := range spec.Fields {
		if d.stages != nil && (f.Key == "stage" || f.Key == "backup_stages") {
			continue
		}
		text := catalog.Display(f, task.Params[f.Key])
		p := &parameter{spec: f, initial: text}
		if f.Type == "bool" {
			if text == "" {
				switch f.Key {
				case "preserve_enabled":
					p.defaultOn = task.Params["preserve_tags"] != nil
				case "prefer_enabled":
					p.defaultOn = task.Params["first_tags"] != nil
				case "monthly_squad_auto_iterate", "monthly_squad_check_comms", "deep_exploration_auto_iterate", "investment_enabled", "update_depot":
					p.defaultOn = true
				}
			}
			p.flag = ui.NewSignal(text == "true" || p.defaultOn)
		} else {
			p.value = ui.NewSignal(text)
		}
		d.fields[f.Key] = p
		if task.Kind != "Fight" || !slices.Contains(fightKeys, f.Key) {
			d.other = append(d.other, p)
		}
	}
}

func (d *taskDraft) title() string {
	if name := strings.TrimSpace(d.name.Get()); name != "" {
		return name
	}
	return d.kind.Name
}

func (d *taskDraft) changed() bool {
	if d.replaced || d.name.Get() != d.task.Name || d.enabled.Get() != d.task.Enabled || d.days.Get() != d.task.Days ||
		d.rawMode.Get() && d.raw.Get() != d.rawStart {
		return true
	}
	if d.stages != nil && d.stages.changed() {
		return true
	}
	for _, param := range d.fields {
		if param.text() != param.initial {
			return true
		}
	}
	return false
}

// Decode only edited text. Unknown properties and integer precision from the
// original document survive unrelated changes, including reordering.
func (d *taskDraft) params() (map[string]any, error) {
	if d.rawMode.Peek() && d.raw.Peek() != d.rawStart {
		var all map[string]any
		dec := json.NewDecoder(strings.NewReader(d.raw.Peek()))
		dec.UseNumber()
		if err := dec.Decode(&all); err != nil || all == nil || dec.Decode(new(any)) != io.EOF {
			return nil, errors.New("参数必须是单个有效的 JSON 对象")
		}
		if _, known := catalog.Lookup(d.task.Kind); known {
			if err := catalog.Validate(d.task.Kind, all); err != nil {
				return nil, err
			}
		}
		return all, nil
	}
	p := maps.Clone(d.task.Params)
	if p == nil {
		p = make(map[string]any)
	}
	if d.fields == nil {
		return p, nil
	}
	fight := d.task.Kind == "Fight"
	if fight && d.stages.changed() {
		d.stages.write(p)
	}
	spec, _ := catalog.Lookup(d.task.Kind)
	for _, f := range spec.Fields {
		param := d.fields[f.Key]
		if param == nil || param.text() == param.initial {
			continue
		}
		v, err := param.parse(fight)
		if err != nil {
			d.tab.Set(parameterTab(d.task.Kind, f.Key))
			d.reveal.Set(param)
			return nil, fmt.Errorf("%s · %w", f.Title, err)
		}
		if v == nil {
			delete(p, f.Key)
		} else {
			p[f.Key] = v
		}
	}
	return p, nil
}

func (d *taskDraft) edited() (workbench.Task, error) {
	task := d.task
	task.Name, task.Enabled, task.Days = d.name.Peek(), d.enabled.Peek(), d.days.Peek()
	params, err := d.params()
	task.Params = params
	return task, err
}

// Switch modes only after a successful conversion. Invalid raw text remains
// editable even when selecting a different task and coming back later.
func (q *queue) switchMode(d *taskDraft) error {
	params, err := d.params()
	if err != nil {
		return err
	}
	if !d.rawMode.Peek() {
		b, err := json.MarshalIndent(params, "", "  ")
		if err != nil {
			return err
		}
		d.rawStart = string(b)
		d.raw.Set(d.rawStart)
		d.rawMode.Set(true)
		return nil
	}
	if d.raw.Peek() == d.rawStart {
		d.rawMode.Set(false)
		return nil
	}
	t := d.task
	t.Params = params
	next := newDraft(t, d.kind)
	next.name, next.enabled, next.days, next.tab = d.name, d.enabled, d.days, d.tab
	for _, original := range q.profile.Tasks {
		if original.ID == t.ID {
			next.replaced = !reflect.DeepEqual(original.Params, params)
			break
		}
	}
	tasks := slices.Clone(q.tasks.Peek())
	tasks[slices.Index(tasks, d)] = next
	q.tasks.Set(tasks)
	return nil
}

type queue struct {
	temporary bool
	profile  workbench.Profile
	tasks    *ui.Signal[[]*taskDraft]
	selected *ui.Signal[string]
}

func (q *queue) current() *taskDraft {
	id := q.selected.Get()
	for _, d := range q.tasks.Get() {
		if d.task.ID == id {
			d.prepareFields()
			return d
		}
	}
	return nil
}

func (q *queue) taskCount() int {
	if q.tasks == nil {
		return len(q.profile.Tasks)
	}
	return len(q.tasks.Peek())
}

func (q *queue) changed() bool {
	if q.tasks == nil {
		return false
	}
	// Track selection so the dirty memo subscribes to newly opened fields.
	q.current()
	tasks := q.tasks.Get()
	if len(tasks) != len(q.profile.Tasks) {
		return true
	}
	for i, d := range tasks {
		if q.profile.Tasks[i].ID != d.task.ID || d.changed() {
			return true
		}
	}
	return false
}

type document struct {
	base     workbench.Snapshot
	settings *settingsDraft
	queues   []*queue
	current  *ui.Signal[int]
	dark     *ui.Signal[bool]
}

func load(snapshot workbench.Snapshot) *document {
	index := snapshot.Selected
	if index < 0 || index >= len(snapshot.Profiles) {
		index = 0
	}
	doc := &document{base: snapshot, settings: newSettingsDraft(snapshot.Settings), current: ui.NewSignal(index), dark: ui.NewSignal(snapshot.Dark)}
	doc.queues = make([]*queue, len(snapshot.Profiles))
	for i, p := range snapshot.Profiles {
		doc.queues[i] = &queue{profile: p}
	}
	doc.queue()
	return doc
}

func (doc *document) kind(id string) workbench.Kind {
	for _, k := range doc.base.Kinds {
		if k.ID == id {
			return k
		}
	}
	return workbench.Kind{ID: id, Name: id}
}

func (doc *document) queue() *queue {
	if len(doc.queues) == 0 {
		return nil
	}
	i := doc.current.Get()
	q := doc.queues[i]
	if q.tasks == nil {
		tasks := make([]*taskDraft, 0, len(q.profile.Tasks))
		selected := ""
		for _, task := range q.profile.Tasks {
			tasks = append(tasks, newDraft(task, doc.kind(task.Kind)))
			if selected == "" || i == doc.base.Selected && task.ID == doc.base.TaskID {
				selected = task.ID
			}
		}
		q.tasks = ui.NewSignalFunc(tasks, slices.Equal)
		q.selected = ui.NewSignal(selected)
	}
	if d := doc.settings; d != nil && d.profiles[q.profile.ID] == nil {
		if p, err := profileByID(doc.base.Settings, q.profile.ID); err == nil {
			d.profiles[p.ID] = newProfileForm(*p)
		}
	}
	return q
}

func (doc *document) changed() bool {
	return doc.queueChanged() || doc.settings.changed()
}

func (doc *document) queueChanged() bool {
	if doc.dark.Get() != doc.base.Dark || doc.current.Get() != doc.base.Selected {
		return true
	}
	return slices.ContainsFunc(doc.queues, (*queue).changed)
}

// A nil target saves every draft. For an offline check, a bad draft in a
// different profile or an unrelated task must not block the requested check.
func (doc *document) snapshot(target *string) (workbench.Snapshot, error) {
	out := doc.base
	// The settings include notification credentials and timer keys that are
	// deliberately excluded from their JSON encoding. Queue actions only
	// need the editor fields. Never round-trip these settings through JSON.
	out.Settings = nil
	out.Selected, out.Dark = doc.current.Peek(), doc.dark.Peek()
	if q := doc.queue(); q != nil {
		out.TaskID = q.selected.Peek()
	}
	out.Profiles = slices.Clone(out.Profiles)
	for i, q := range doc.queues {
		if q.tasks == nil {
			continue
		}
		tasks := make([]workbench.Task, 0, len(q.tasks.Peek()))
		for _, d := range q.tasks.Peek() {
			task := d.task
			task.Enabled = d.enabled.Peek()
			if target == nil || i == out.Selected && (*target == task.ID || *target == "" && task.Enabled) {
				var err error
				task, err = d.edited()
				if err != nil {
					doc.current.Set(i)
					q.selected.Set(d.task.ID)
					return workbench.Snapshot{}, fmt.Errorf("%s · %s · %w", q.profile.Name, d.title(), err)
				}
			}
			tasks = append(tasks, task)
		}
		out.Profiles[i].Tasks = tasks
	}
	// Detach all nested values, including maps in arrays and catalog defaults,
	// before handing a snapshot to an action on a different goroutine.
	b, err := json.Marshal(out)
	if err != nil {
		return workbench.Snapshot{}, err
	}
	var copy workbench.Snapshot
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	err = decoder.Decode(&copy)
	return copy, err
}
