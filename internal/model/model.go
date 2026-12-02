// Package model defines the types shared by every Curia package.
package model

import "time"

// State is the status of one agent session.
type State string

// Session states.
const (
	StateWorking       State = "working"
	StateWaiting       State = "waiting"
	StateNeedsDecision State = "needs_decision"
	StateIdle          State = "idle"
	StateEnded         State = "ended"
	StateStale         State = "stale"
)

// EventKind is the name of a Claude Code hook event.
type EventKind string

// Hook event kinds, one per Claude Code hook name.
const (
	SessionStart     EventKind = "SessionStart"
	UserPromptSubmit EventKind = "UserPromptSubmit"
	PreToolUse       EventKind = "PreToolUse"
	PostToolUse      EventKind = "PostToolUse"
	Notification     EventKind = "Notification"
	Stop             EventKind = "Stop"
	SubagentStop     EventKind = "SubagentStop"
	SessionEnd       EventKind = "SessionEnd"
	// A tool call that failed (non-zero exit, interrupt) and a turn that ended on an API error (MIT-437).
	PostToolUseFailure EventKind = "PostToolUseFailure"
	StopFailure        EventKind = "StopFailure"
	// Claude Code is about to ask the user whether a tool call may run (MIT-627).
	PermissionRequest EventKind = "PermissionRequest"
)

// Session is one row of the store: an agent session and its latest state.
type Session struct {
	ID, Agent, Pane, TmuxSession, TmuxWindow, Cwd, Repo, Branch, Model, LastUpdate, TranscriptPath string
	State                                                                                          State
	ContextUsed, ContextMax, SubagentsActive                                                       int
	TranscriptOffset                                                                               int64
	StartedAt, UpdatedAt, SeenAt                                                                   time.Time
	// TaskID is the task whose agent this is; Worktree its worktree. TeamID,
	// TeamRole and TeamMember place the session in an agent team.
	// CheckedCwd is the directory the hook last asked git about.
	CheckedCwd                                     string
	TaskID, Worktree, TeamID, TeamRole, TeamMember string
	// Socket is the tmux server's socket path (stored). ReviewPending is
	// never stored; fleet.WithReviews sets it.
	Socket        string
	ReviewPending bool
	// EndReason is why an ended session ended (SessionEnd's reason, stored
	// normalised by the store and only while the session is ended; Ruling
	// 117): "other" when tmux was killed or crashed, a user's own exit
	// otherwise.
	EndReason string
	// Plan 5 cost columns, written only by store.Ingest. CostKnown false:
	// cost_usd is NULL. A zero CacheExpiresAt means unknown.
	CostUSD         float64
	CostKnown       bool
	CacheExpiresAt  time.Time
	CacheRebuildUSD float64
	// CacheRecacheTokens is what a cold cache would have to re-read, as a
	// count of tokens (Curia keeps no price table, Ruling P5-R2); 0 unknown.
	CacheRecacheTokens int64
	// Mode is the session's permission mode (F20), written only by
	// store.SetModes; "" means the configured default. ModeUntil lapses it
	// (zero: never).
	Mode      string
	ModeUntil time.Time
	// ModeRoot is the directory the mode allows paths in, frozen by
	// store.SetModes; "" means none.
	ModeRoot string
	// RC, RCHow and RCCheckedAt are F21's Remote Control belief (off, pending,
	// on or unknown; "" reads as off), how Curia knows it and when it looked.
	RC, RCHow   string
	RCCheckedAt time.Time
	// Kind is how the session is driven (MIT-564): SessionKindApp (a claude child owned by curia serve)
	// or "" (SessionKindTerminal, a tmux pane, the default; the store reads it back as ""). Written only by store.SetSessionKind.
	Kind string
}

// Session kinds.
const (
	SessionKindTerminal = "terminal"
	SessionKindApp      = "app"
)

// F20 permission modes.
const (
	ModeNormal = "normal"
	ModeEdits  = "edits"
	ModeAway   = "away"
	ModeBypass = "bypass"
)

// Modes lists the valid modes, mildest first.
var Modes = []string{ModeNormal, ModeEdits, ModeAway, ModeBypass}

// Team roles.
const (
	RoleLead     = "lead"
	RoleTeammate = "teammate"
)

// Event is a parsed hook payload. NotificationType is a Notification's
// notification_type (for example "permission_prompt" or "idle_prompt").
// LastAssistantMessage is a Stop's last_assistant_message: Claude's final
// answer, which the transcript may not hold yet when Stop fires. Model is a
// SessionStart's model, empty when the payload has none. Source is a
// SessionStart's source ("startup", "resume", "clear" or "compact").
// StopBlocked is set by the hook on a Stop it is about to block.
// HelperAgent marks a SubagentStop of one of Claude Code's own helper agents
// (agent_type present and empty), which no Agent or Task tool call started
// (Ruling 87). On a Stop, RunningSubagents counts the subagents its
// background_tasks lists as running, when BackgroundKnown says the payload
// has that list. Prompt is a UserPromptSubmit's prompt.
type Event struct {
	Kind                                                                                  EventKind
	SessionID, Pane, Cwd, TranscriptPath, ToolName, ToolTarget, Message, NotificationType string
	LastAssistantMessage, Model, Source, Prompt                                           string
	StopBlocked, HelperAgent, BackgroundKnown                                             bool
	RunningSubagents                                                                      int
	At                                                                                    time.Time
	// TaskID is the task named by the hook's environment (CURIA_TASK_ID).
	TaskID string
	// EndReason is SessionEnd's reason (Ruling 117), untrusted and at most
	// 64 bytes: "other" when tmux was killed or crashed.
	EndReason string
	// Agent is the agent that sent the event; empty means Claude Code.
	Agent string
	// Sub-agent identity (S3), all untrusted. ToolUseID, SubagentType and
	// SubagentDesc are a PreToolUse's tool_use_id and its tool_input's
	// subagent_type and description; AgentID and SubagentType are a
	// SubagentStop's agent_id and agent_type.
	ToolUseID, AgentID, SubagentType, SubagentDesc string
	// FromSubagent: a tool event a sub-agent made (its payload carries agent_id), not the main agent.
	FromSubagent bool
	// CallerAgent is that sub-agent's agent_id (untrusted).
	CallerAgent string
	// AgentTranscript is a SubagentStop's agent_transcript_path (untrusted).
	AgentTranscript string
	// ToolSummary is the call's command or path (untrusted, unbounded), on PermissionRequest, PostToolUse and
	// PostToolUseFailure; it ties a permission prompt to the call it asked about (MIT-627).
	ToolSummary string
}

// Subagent is one row of a session's sub-agents (S3): an Agent or Task call
// the hook saw start, shown under the session while it is expanded.
type Subagent struct {
	Key, AgentType, Description string
	// AgentID is the id the sub-agent's own hook events carry ('' until its stop or a background list names it).
	AgentID            string
	Running            bool
	StartedAt, EndedAt time.Time
	SubagentStats
	// Outcome is "" while running, then "done", "failed" or "ended" (no stop seen).
	Outcome string
	// HasChat: the finished transcript is kept in the store (MIT-567).
	HasChat bool
}

// SubagentStats is what a stopped sub-agent's transcript says (MIT-433):
// counts and names only. Failed is the last tool call erroring.
type SubagentStats struct {
	Model, LastTool     string
	TokensIn, TokensOut int64
	ToolCalls           int
	Failed              bool
	// Chat is the raw transcript tail kept at stop; written, never listed.
	Chat string
}

// FileID names the sub-agent's transcript file: its agent id once known, else its key.
func (s Subagent) FileID() string {
	if s.AgentID != "" {
		return s.AgentID
	}
	return s.Key
}
