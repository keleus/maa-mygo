package workbench

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/worker"
)

// Execution is an immutable view of one admitted queue. Task parameters are
// detached at submission. Device settings and notification targets stay out.
type Execution struct {
	CopilotProfile string // Set only for a direct run from the Copilot workspace.
	ID             string
	ProfileID      string
	Profile        string
	Action         string
	Started, Ended time.Time
	State          model.TaskState
	Lines          []string
	Nodes          []Node
}

type Node struct {
	Started, Ended time.Time
	CopilotRow     int
	ShiftNumber    int
	Summary        string
	Task           model.Task
	State          model.TaskState
}

// Mark transitions once, on the new snapshot. A task filtered out before
// starting has no duration, even when it is later displayed as skipped.
func (n *Node) transition(state model.TaskState, at time.Time) {
	if state == model.Running && n.Started.IsZero() {
		n.Started = at
	}
	if state != model.Running && !n.Started.IsZero() && n.Ended.IsZero() {
		n.Ended = at
	}
	n.State = state
}

func queueAction(name string) bool {
	switch name {
	case "run-once", "run", "run-one", "run-from", "scheduled", "copilot-run":
		return true
	}
	return false
}

func (h *history) beginRun(p model.Profile, action string) {
	run := &Execution{
		ID: model.NewID(), ProfileID: p.ID, Profile: p.Name, Action: labels[action],
		Started: time.Now(), State: model.Running,
	}
	if action == "copilot-run" {
		run.CopilotProfile = p.ID
		run.Nodes = copilotNodes(p.Tasks[0], p.Copilot)
	} else {
		for _, task := range p.Tasks {
			if task.Enabled {
				run.Nodes = append(run.Nodes, Node{Task: task.Clone(), State: model.Waiting})
			}
		}
	}
	h.mu.Lock()
	h.run = run
	h.mu.Unlock()
	h.jobLine("开始 · " + run.Action)
	if action == "copilot-run" {
		for i, node := range run.Nodes {
			h.jobLine(fmt.Sprintf("作业 [%d/%d] %s · %s", i+1, len(run.Nodes), node.Task.Name, node.Summary))
		}
	}
}

// A book is one native task. Keep the original row IDs across unchecked gaps
// and project only that row's settings into its read-only node.
func copilotNodes(task model.Task, book model.Book) []Node {
	task = task.Clone()
	delete(task.Params, "copilot_list")
	delete(task.Params, "list")
	var nodes []Node
	add := func(e model.Entry, row int) {
		t := task
		t.Name = cmp.Or(e.Title, e.Stage, "未命名作业")
		t.Params = maps.Clone(task.Params)
		t.Params["filename"] = e.Filename
		summary := cmp.Or(e.Stage, "自动识别关卡")
		switch e.Kind {
		case "Paradox":
			summary += " · 悖论模拟"
		case "Sss":
			summary += " · 保全派驻"
		case "Normal":
			if row > 0 && e.IsRaid {
				summary += " · 突袭"
			}
			if row > 0 && e.NavNameOverride != "" {
				summary += " · 导航 " + e.NavNameOverride
			}
		}
		nodes = append(nodes, Node{Task: t, State: model.Waiting, CopilotRow: row, Summary: summary})
	}
	if book.Multi {
		for i, e := range book.Items {
			if e.Checked {
				add(e, i+1)
			}
		}
	} else {
		add(*book.Single, 0)
	}
	return nodes
}

func (h *history) progress(update worker.Progress) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.run == nil || h.run.State != model.Running {
		return
	}
	run := *h.run
	if update.ShiftNumber != 0 {
		// Resolution happens after Running. Publish a new node without
		// restarting its clock or changing the submitted task parameters.
		if update.ShiftNumber < 1 || update.State != model.Running || update.CopilotRow != 0 {
			return
		}
		for i, n := range run.Nodes {
			if n.Task.ID == update.ID && n.Task.Kind == "Infrast" && n.State == model.Running && n.ShiftNumber == 0 {
				run.Nodes = slices.Clone(run.Nodes)
				run.Nodes[i].ShiftNumber = update.ShiftNumber
				h.run = &run
				h.invalidate()
				return
			}
		}
		return
	}
	if run.CopilotProfile != "" && len(run.Nodes) > 1 {
		if !run.advanceCopilot(update) {
			return
		}
		h.run = &run
		h.invalidate()
		return
	}
	if update.CopilotRow != 0 {
		return
	}
	for i, node := range run.Nodes {
		if node.Task.ID != update.ID {
			continue
		}
		if node.State != model.Waiting && node.State != model.Running || node.State == update.State {
			return
		}
		run.Nodes = slices.Clone(run.Nodes)
		run.Nodes[i].transition(update.State, time.Now())
		h.run = &run
		h.invalidate()
		return
	}
}

// MaaCore processes the list sequentially. Loading the next file is the
// boundary between entries. A terminal error only applies to the current row.
func (run *Execution) advanceCopilot(update worker.Progress) bool {
	if update.ID != run.Nodes[0].Task.ID {
		return false
	}
	current := slices.IndexFunc(run.Nodes, func(n Node) bool { return n.State == model.Running })
	if current < 0 && run.Nodes[0].State != model.Waiting {
		return false // Ignore late callbacks after a terminal task result.
	}
	if update.CopilotRow != 0 {
		next := slices.IndexFunc(run.Nodes, func(n Node) bool { return n.CopilotRow == update.CopilotRow })
		if update.State != model.Running || next < 0 || next <= current || run.Nodes[next].State != model.Waiting {
			return false
		}
		run.Nodes = slices.Clone(run.Nodes)
		for i := max(current, 0); i < next; i++ {
			run.Nodes[i].transition(model.Completed, time.Now())
		}
		run.Nodes[next].transition(model.Running, time.Now())
		return true
	}
	if current < 0 {
		current = 0
	}
	if update.State == model.Running && run.Nodes[current].State != model.Waiting {
		return false
	}
	run.Nodes = slices.Clone(run.Nodes)
	if update.State == model.Completed || update.State == model.Skipped {
		// Older cores may only report the final result for the whole list.
		for i := current; i < len(run.Nodes); i++ {
			run.Nodes[i].transition(update.State, time.Now())
		}
	} else {
		run.Nodes[current].transition(update.State, time.Now())
	}
	return true
}

func (h *history) endRun(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.run == nil || h.run.State != model.Running {
		return
	}
	run := *h.run
	run.Ended = time.Now()
	switch {
	case errors.Is(err, context.Canceled):
		run.State = model.Stopped
	case errors.Is(err, worker.ErrSkipped):
		run.State = model.Skipped
	case err != nil:
		run.State = model.Failed
	default:
		run.State = model.Completed
	}
	run.Nodes = slices.Clone(run.Nodes)
	for i, node := range run.Nodes {
		switch node.State {
		case model.Waiting:
			run.Nodes[i].State = model.Unstarted
		case model.Running:
			run.Nodes[i].transition(run.State, run.Ended)
		}
	}
	h.run = &run
	h.invalidate()
}
