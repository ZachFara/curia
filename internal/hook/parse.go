// Package hook turns one Claude Code hook event into a session update: it
// parses the payload, folds in what the transcript says, applies the state
// machine and writes the result to the store. Two events also answer
// Claude Code: a Stop hands back the answers and instructions queued for the
// session (run.go), and a PreToolUse may deny or ask for a tool call
// (decide.go, mode.go).
//
// Payloads are untrusted. Parse tolerates missing and wrongly typed fields
// and rejects only what it cannot attribute to a session.
package hook

import (
	"cmp"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/transcript"
)

// maxToolTargetRunes caps Event.ToolTarget.
const maxToolTargetRunes = 60

// maxFailureReasonRunes caps the sanitized error text of a failure event.
const maxFailureReasonRunes = 100

// maxEndReasonBytes caps Event.EndReason, as the store caps a stored end
// reason (Ruling 117).
const maxEndReasonBytes = 64

// endReasonOther is the end reason Claude Code gives when tmux is killed or
// crashes, which curia restore offers to bring back (Ruling 117).
const endReasonOther = "other"

// knownKinds are the events Parse accepts.
var knownKinds = map[model.EventKind]bool{
	model.SessionStart: true, model.UserPromptSubmit: true, model.PreToolUse: true,
	model.PostToolUse: true, model.Notification: true, model.Stop: true,
	model.SubagentStop: true, model.SessionEnd: true,
	model.PostToolUseFailure: true, model.StopFailure: true, model.PermissionRequest: true,
}

// Parse reads a hook payload into an Event of the given kind, in pane, at
// now. It reads session_id, cwd, transcript_path, tool_name, message and
// notification_type, on PermissionRequest, PostToolUse and PostToolUseFailure
// the call's summary and tool_use_id (MIT-627), on SessionStart model and source, on UserPromptSubmit
// prompt, on Stop last_assistant_message and the running subagents of
// background_tasks, on SubagentStop whether agent_type is present and
// empty, on SessionEnd reason (see endReason), and on a failure event its
// error text as Message, sanitized (MIT-437);
// ToolTarget is the first present of tool_input.file_path,
// tool_input.pattern or tool_input.command, cut to 60 runes. A field that is
// missing or not a string reads as empty. Parse fails on an unknown kind, a
// payload that is not a JSON object, or a missing session_id.
func Parse(kind model.EventKind, payload []byte, pane string, now time.Time) (model.Event, error) {
	if !knownKinds[kind] {
		return model.Event{}, fmt.Errorf("unknown hook event %q", kind)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return model.Event{}, fmt.Errorf("%s payload: %w", kind, err)
	}
	if fields == nil { // the payload was JSON null
		return model.Event{}, fmt.Errorf("%s payload is not a JSON object", kind)
	}
	ev := model.Event{
		Kind:             kind,
		SessionID:        str(fields["session_id"]),
		Pane:             pane,
		Cwd:              str(fields["cwd"]),
		TranscriptPath:   str(fields["transcript_path"]),
		ToolName:         str(fields["tool_name"]),
		ToolTarget:       toolTarget(fields["tool_input"]),
		Message:          str(fields["message"]),
		NotificationType: str(fields["notification_type"]),
		At:               now,
	}
	switch kind {
	case model.PreToolUse, model.PostToolUse:
		agentCall(&ev, fields)
		ev.CallerAgent = str(fields["agent_id"])
		ev.FromSubagent = ev.CallerAgent != ""
	case model.SessionStart:
		ev.Model, ev.Source = str(fields["model"]), str(fields["source"])
	case model.UserPromptSubmit:
		ev.Prompt = str(fields["prompt"])
	case model.Stop:
		ev.LastAssistantMessage = str(fields["last_assistant_message"])
		ev.RunningSubagents, ev.BackgroundKnown = runningSubagents(fields["background_tasks"])
	case model.SubagentStop:
		// Claude Code's helper agents stop with an empty agent_type; an
		// Agent or Task tool's subagent names its type (Ruling 87).
		raw, present := fields["agent_type"]
		ev.HelperAgent = present && str(raw) == ""
		ev.AgentID, ev.SubagentType = str(fields["agent_id"]), str(raw)
		ev.AgentTranscript = str(fields["agent_transcript_path"])
	case model.SessionEnd:
		ev.EndReason = endReason(fields["reason"])
	case model.PostToolUseFailure, model.StopFailure:
		ev.Message = sanitize.Line(str(fields["error"]), maxFailureReasonRunes)
	}
	promptCall(&ev, fields)
	if ev.SessionID == "" {
		return model.Event{}, fmt.Errorf("%s payload has no session_id", kind)
	}
	return ev, nil
}

// promptCall reads what ties a permission prompt to the call it asked about (MIT-627): the summary deniedSummary
// gives of tool_input, shared by the PermissionRequest and the call's PostToolUse or PostToolUseFailure, and the
// call's tool_use_id (a PermissionRequest has none).
func promptCall(ev *model.Event, fields map[string]json.RawMessage) {
	switch ev.Kind {
	case model.PermissionRequest, model.PostToolUse, model.PostToolUseFailure:
		var in map[string]json.RawMessage
		_ = json.Unmarshal(fields["tool_input"], &in) // not an object: the summary is the tool name
		ev.ToolSummary = deniedSummary(ev.ToolName, in)
		ev.ToolUseID = cmp.Or(ev.ToolUseID, str(fields["tool_use_id"]))
	}
}

// agentCall reads an Agent or Task tool call: its tool_use id and, before the
// call, the sub-agent's type and description; after it, the agent id its
// result names, which links the row the PreToolUse opened.
func agentCall(ev *model.Event, fields map[string]json.RawMessage) {
	if ev.ToolName != "Task" && ev.ToolName != "Agent" {
		return
	}
	ev.ToolUseID = str(fields["tool_use_id"])
	if ev.Kind == model.PostToolUse {
		ev.AgentID = transcript.AgentID(string(fields["tool_response"]))
		return
	}
	var in map[string]json.RawMessage
	_ = json.Unmarshal(fields["tool_input"], &in) // not an object: no sub-agent text
	ev.SubagentType, ev.SubagentDesc = str(in["subagent_type"]), str(in["description"])
}

// storedPayload is what the store keeps of a payload: a failure event keeps
// only its tool, sanitized reason (its error text is untrusted) and tool_use_id
// (it ties a sub-agent's failure to its lane, MIT-539), every other event
// keeps the payload as it came.
func storedPayload(ev model.Event, payload []byte) []byte {
	if ev.Kind != model.PostToolUseFailure && ev.Kind != model.StopFailure {
		return payload
	}
	var f map[string]json.RawMessage
	_ = json.Unmarshal(payload, &f) // not an object: no tool_use_id
	b, _ := json.Marshal(map[string]string{"tool": sanitize.Line(ev.ToolName, 60), "reason": ev.Message, "tool_use_id": sanitize.Line(str(f["tool_use_id"]), 100)})
	return b
}

// runningSubagents counts the entries of a Stop's background_tasks whose
// type is "subagent" and status "running", and reports whether raw is such
// a list at all.
func runningSubagents(raw json.RawMessage) (int, bool) {
	list, ok := runningList(raw)
	return len(list), ok
}

// runningList is runningSubagents' entries, as sub-agent rows keyed by id.
func runningList(raw json.RawMessage) ([]model.Subagent, bool) {
	var tasks []map[string]json.RawMessage
	if json.Unmarshal(raw, &tasks) != nil || tasks == nil { // absent, null or not a list
		return nil, false
	}
	var list []model.Subagent
	for _, t := range tasks {
		if str(t["type"]) == "subagent" && str(t["status"]) == "running" {
			list = append(list, model.Subagent{Key: str(t["id"]), AgentType: str(t["agent_type"]), Description: str(t["description"])})
		}
	}
	return list, true
}

// backgroundSubagents is the running subagents of a Stop payload's
// background_tasks, nil when it has no such list.
func backgroundSubagents(payload []byte) []model.Subagent {
	var p struct {
		Tasks json.RawMessage `json:"background_tasks"`
	}
	_ = json.Unmarshal(payload, &p)
	list, _ := runningList(p.Tasks)
	return list
}

// endReason returns SessionEnd's reason (Ruling 117), which is untrusted:
// one longer than maxEndReasonBytes is not one Claude Code sends and reads
// as endReasonOther, which is what the store would keep for it. The store
// maps anything outside [a-z0-9_] to "other" in the same way.
func endReason(raw json.RawMessage) string {
	if r := str(raw); len(r) <= maxEndReasonBytes {
		return r
	}
	return endReasonOther
}

// str returns raw as a string, or "" if it is absent or not a JSON string.
func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func toolTarget(raw json.RawMessage) string {
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil {
		return ""
	}
	for _, key := range []string{"file_path", "pattern", "command"} {
		if s := str(input[key]); s != "" {
			if r := []rune(s); len(r) > maxToolTargetRunes {
				return string(r[:maxToolTargetRunes])
			}
			return s
		}
	}
	return ""
}
