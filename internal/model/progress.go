package model

// TaskState describes a submitted queue entry, not an individual native chain.
type TaskState string

const (
	Waiting   TaskState = "waiting"
	Running   TaskState = "running"
	Completed TaskState = "completed"
	Skipped   TaskState = "skipped"
	Failed    TaskState = "failed"
	Stopped   TaskState = "stopped"
	Unstarted TaskState = "unstarted"
)
