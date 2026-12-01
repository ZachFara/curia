// Package state is the pure session state machine: one hook event in, the
// next session row out.
package state

import (
	"cmp"

	"github.com/ZachFara/curia/internal/model"
)

const maxLastUpdateRunes = 80

// sourceCompact is the SessionStart source Claude Code sends after a
// compaction.
const sourceCompact = "compact"

// Apply returns s after applying ev. openDecision reports whether the
// session has an open blocking decision ticket, which turns a Stop into
// needs_decision unless ev.StopBlocked (the hook is blocking the Stop to
// deliver answers), which makes it working.
// A SessionStart starts the session afresh, except a compaction's for a
// stored session that is not ended (Continues), which keeps it as it was.
// It is pure: no I/O and no clock. An ended session ignores SubagentStop and
// SessionEnd and is returned unchanged (see Ignores); any other event is
// applied as usual and brings it back.
func Apply(s model.Session, ev model.Event, openDecision bool) model.Session {
	if Ignores(s, ev) {
		return s
	}
	if s.ID == "" && ev.Kind != model.SessionStart {
		start(&s, ev) // first seen mid-run; SessionStart starts below
	}
	s.UpdatedAt = ev.At

	switch ev.Kind {
	case model.SessionStart:
		sessionStart(&s, ev)
	case model.UserPromptSubmit:
		s.State = model.StateWorking
		s.SeenAt = ev.At
	case model.PreToolUse, model.PostToolUse:
		toolCall(&s, ev)
	case model.Notification:
		if informational(ev) {
			// Only for a session first seen now (Ignores covers stored
			// ones): it sits at its prompt.
			s.State = model.StateIdle
			break
		}
		s.State = model.StateWaiting
		s.LastUpdate = truncate(ev.Message)
	case model.Stop:
		stop(&s, ev, openDecision)
	case model.SubagentStop:
		// A helper agent's stop matches no counted Agent or Task call.
		if !ev.HelperAgent && s.SubagentsActive > 0 {
			s.SubagentsActive--
		}
	case model.SessionEnd:
		s.State = model.StateEnded
		if s.Kind == model.SessionKindApp { // its process stopped (hand-over, restart); the session still resumes
			s.State = model.StateIdle
		}
	}
	return s
}

// Ignores reports whether Apply returns s unchanged for ev. An ended session
// ignores SubagentStop and SessionEnd; any other event means the session is
// alive (for example one ended by a nested session's SessionStart in its
// pane), so it is applied. A stored session also ignores an informational
// Notification (see informational).
func Ignores(s model.Session, ev model.Event) bool {
	if s.ID != "" && informational(ev) {
		return true
	}
	return s.State == model.StateEnded && (ev.Kind == model.SubagentStop || ev.Kind == model.SessionEnd)
}

// informational reports whether ev is a Notification that asks nothing of
// the user: idle_prompt, sent when the prompt has sat idle for about a
// minute, and auth_success (Ruling 31). Any other type, or none, means the
// session waits for input.
func informational(ev model.Event) bool {
	return ev.Kind == model.Notification && (ev.NotificationType == "idle_prompt" || ev.NotificationType == "auth_success")
}

// toolCall applies a tool event. A sub-agent's call leaves the session as it
// was: the main agent may have ended its turn while its sub-agents work.
func toolCall(s *model.Session, ev model.Event) {
	if ev.FromSubagent {
		return
	}
	s.State = model.StateWorking
	s.LastUpdate = toolUpdate(ev)
	if ev.Kind == model.PreToolUse {
		countSubagent(s, ev)
	}
}

func countSubagent(s *model.Session, ev model.Event) {
	if ev.ToolName == "Task" || ev.ToolName == "Agent" {
		s.SubagentsActive++
	}
}

// sessionStart starts s from ev. A new or /cleared session sits at an empty
// prompt the user just opened, so it is idle and seen (Ruling 37); its first
// prompt makes it working. A model ev names stands until a transcript read
// replaces it. A compaction's SessionStart that Continues the session is
// not a start: see compacted.
func sessionStart(s *model.Session, ev model.Event) {
	if Continues(*s, ev) {
		compacted(s, ev)
		return
	}
	start(s, ev)
	s.State = model.StateIdle
	s.SeenAt = ev.At
	s.SubagentsActive = 0
	if ev.Model != "" {
		s.Model = ev.Model
	}
}

// stop ends a turn. A Stop the hook blocks to deliver answers does not
// end it: Claude goes on with the answers, so the session is working.
// Otherwise an open blocking ticket makes it needs_decision; with none it
// is idle. A Stop that lists its background tasks sets the subagent count.
func stop(s *model.Session, ev model.Event, openDecision bool) {
	switch {
	case ev.StopBlocked:
		s.State = model.StateWorking
	case openDecision:
		s.State = model.StateNeedsDecision
	default:
		s.State = model.StateIdle
	}
	if ev.Message != "" {
		s.LastUpdate = truncate(ev.Message)
	}
	// The Stop's own list of background subagents is the count's truth: the
	// turn is over, so only background ones can still run (Ruling 87).
	if ev.BackgroundKnown {
		s.SubagentsActive = ev.RunningSubagents
	}
}

// start copies the session identity from ev, as SessionStart does. The
// transcript offset belongs to the old transcript, so it restarts at 0 when
// the path changes; a session with no path yet keeps it, because the hook
// read ev's transcript up to it. A new session takes ev's agent, Claude
// Code when ev names none; a stored one keeps its agent.
func start(s *model.Session, ev model.Event) {
	if s.TranscriptPath != "" && s.TranscriptPath != ev.TranscriptPath {
		s.TranscriptOffset = 0
	}
	s.ID = ev.SessionID
	if s.Agent == "" {
		s.Agent = cmp.Or(ev.Agent, model.AgentClaude)
	}
	s.Pane = ev.Pane
	s.Cwd = ev.Cwd
	s.TranscriptPath = ev.TranscriptPath
	s.StartedAt = ev.At
}

func toolUpdate(ev model.Event) string {
	if ev.ToolTarget == "" {
		return truncate(ev.ToolName)
	}
	return truncate(ev.ToolName + " " + ev.ToolTarget)
}

func truncate(s string) string {
	r := []rune(s)
	if len(r) <= maxLastUpdateRunes {
		return s
	}
	return string(r[:maxLastUpdateRunes])
}

// Compaction reports whether ev is the SessionStart Claude Code fires after
// compacting the conversation (source "compact"), which can come in the
// middle of a turn (Ruling 74).
func Compaction(ev model.Event) bool {
	return ev.Kind == model.SessionStart && ev.Source == sourceCompact
}

// Continues reports whether ev is a compaction's SessionStart for s that
// leaves s going on as it was: s has a row and is not ended (Rulings 74 and
// 74a). An ended session is plainly alive again, so for it, as for one with
// no row, a compaction is a start like any other.
func Continues(s model.Session, ev model.Event) bool {
	return s.ID != "" && s.State != model.StateEnded && Compaction(ev)
}

// compacted applies a compaction's SessionStart to a stored session: the
// session goes on as it was, so its state, seen time, start and subagent
// count stay. Only a changed transcript path (whose offset restarts) and a
// named model are taken; Apply has set UpdatedAt.
func compacted(s *model.Session, ev model.Event) {
	if ev.TranscriptPath != "" && ev.TranscriptPath != s.TranscriptPath {
		s.TranscriptPath, s.TranscriptOffset = ev.TranscriptPath, 0
	}
	if ev.Model != "" {
		s.Model = ev.Model
	}
}
