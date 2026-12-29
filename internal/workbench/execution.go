package workbench

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/worker"
)

// Execution is an immutable view of one admitted queue. Task parameters are
// detached at submission. Device settings and notification targets stay out.
type Execution struct {
	ID      string
	Profile string
	Action  string
	Started time.Time
	State   model.TaskState
	Lines   []string
	Nodes   []Node
}

type Node struct {
	Task  model.Task
	State model.TaskState
}

func queueAction(name string) bool {
	switch name {
	case "run", "run-one", "run-from", "scheduled":
		return true
	}
	return false
}

func (h *history) beginRun(p model.Profile, action string) {
	run := &Execution{
		ID: model.NewID(), Profile: p.Name, Action: labels[action],
		Started: time.Now(), State: model.Running,
	}
	for _, task := range p.Tasks {
		if task.Enabled {
			run.Nodes = append(run.Nodes, Node{Task: task.Clone(), State: model.Waiting})
		}
	}
	h.mu.Lock()
	h.run = run
	h.mu.Unlock()
	h.jobLine("开始 · " + run.Action)
}

func (h *history) progress(update worker.Progress) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.run == nil || h.run.State != model.Running {
		return
	}
	run := *h.run
	for i, node := range run.Nodes {
		if node.Task.ID != update.ID {
			continue
		}
		if node.State != model.Waiting && node.State != model.Running || node.State == update.State {
			return
		}
		run.Nodes = slices.Clone(run.Nodes)
		run.Nodes[i].State = update.State
		h.run = &run
		h.invalidate()
		return
	}
}

func (h *history) endRun(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.run == nil || h.run.State != model.Running {
		return
	}
	run := *h.run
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
			run.Nodes[i].State = run.State
		}
	}
	h.run = &run
	h.invalidate()
}
