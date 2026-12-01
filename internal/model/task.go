package model

import "time"

// TaskStatus is the status of a task.
type TaskStatus string

// Task statuses. Only backlog, ready and dropped are stored as such; the
// others are derived.
const (
	TaskBacklog       TaskStatus = "backlog"
	TaskReady         TaskStatus = "ready"
	TaskRunning       TaskStatus = "running"
	TaskNeedsDecision TaskStatus = "needs_decision"
	TaskReview        TaskStatus = "review"
	TaskDone          TaskStatus = "done"
	TaskDropped       TaskStatus = "dropped"
)

// TaskSource says where a task came from.
type TaskSource string

// Task sources.
const (
	SourceLocal     TaskSource = "local"
	SourceBacklogMD TaskSource = "backlog_md"
	SourceLinear    TaskSource = "linear"
	SourceCairn     TaskSource = "cairn"
)

// Task is one row of the tasks table.
type Task struct {
	N                                                     int64
	ID, Title, Body, Repo, BaseBranch                     string
	Status                                                TaskStatus // as stored: backlog, ready or dropped
	Source                                                TaskSource
	SourceRef                                             string
	Tags                                                  []string
	Needs                                                 []string // ids of tasks this one waits for
	Branch, Worktree, AgentModel, Pane, ResumeSession     string
	PaneSocket                                            string // the tmux server of Pane; empty: unknown
	Team                                                  bool
	CreatedAt, UpdatedAt, LaunchedAt, PausedAt, CleanedAt time.Time
	// Priority is 1 to 3; a zero value means PriorityNormal. Agent is empty
	// for claude.
	Priority int
	Agent    string
	// FiledBy is the session that filed the task through file_task, "" for a
	// task the user wrote; FiledReason is its reason and FiledLineage the
	// JSON of what Curia saw of its team (display and audit only).
	FiledBy, FiledReason, FiledLineage string
	// BudgetUSD is the task's own budget in dollars; 0 means none (the config default applies).
	BudgetUSD float64
	// ReadyHash is F29's hash of title and body when the user marked the task ready ("" when none); AutoSpawnedAt is when the monitor started it.
	ReadyHash     string
	AutoSpawnedAt time.Time
	// CairnStatus is the Cairn status last written back for a cairn task ("" when none).
	CairnStatus string
	// Notes is the agents' log on the task (update_task); StartedAt is when an agent started a task it filed (zero when none).
	Notes     string
	StartedAt time.Time
	// Points is the story-point estimate (Cairn allows one decimal); nil when none.
	Points *float64
}

// MaxBudgetUSD bounds a task budget and cost.task_budget_default, in dollars.
const MaxBudgetUSD = 1_000_000

// MaxPoints bounds a task estimate.
const MaxPoints = 1000
