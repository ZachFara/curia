package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/store"
)

// Defaults for the permission tool; Deps overrides them (tests).
const (
	defaultPermissionTimeout = 10 * time.Minute
	defaultPermissionPoll    = 250 * time.Millisecond
	maxPermissionInput       = 64 * 1024
)

// permissionArgs and permissionDecision mirror permissionArgs and
// permissionDecision (mcp may not import appsession, depguard).
type permissionArgs struct {
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
}

type permissionDecision struct {
	Behavior     string          `json:"behavior"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
}

const permissionSchema = `{"type":"object","required":["tool_name","input"],"properties":{
  "tool_name":{"type":"string","maxLength":200},
  "input":{"type":"object"},
  "tool_use_id":{"type":"string","maxLength":200}}}`

// permissionTool is Claude Code's --permission-prompt-tool for app sessions.
// It stores a pending prompt and polls the store (the owner answers from
// curia serve, another process) until it is answered or the timeout passes.
// Only an app session's MCP config sets Deps.AppSession, so terminal sessions
// never see it. shortcut: the stdio server handles calls one at a time, so
// two prompts of one session reach the owner one after the other; make Serve
// concurrent for tools/call if that is too slow.
func (t *tools) permissionTool() Tool {
	return Tool{
		Name:        "permission_prompt",
		Description: "Ask the owner to allow or deny one tool call. Used by Claude Code's --permission-prompt-tool only.",
		InputSchema: json.RawMessage(permissionSchema),
		Call: func(ctx context.Context, args json.RawMessage) (any, *ToolError) {
			var p permissionArgs
			if terr := decodeArgs(args, &p); terr != nil {
				return nil, terr
			}
			if p.ToolName == "" || len(p.Input) == 0 || len(p.Input) > maxPermissionInput {
				return nil, invalidArguments([]Problem{{Field: "input", Problem: "tool_name and an input object of at most 64 KiB are required"}})
			}
			d, err := t.askOwner(ctx, p)
			if err != nil {
				return nil, t.internal("permission_prompt", err)
			}
			return d, nil
		},
	}
}

func (t *tools) askOwner(ctx context.Context, p permissionArgs) (permissionDecision, error) {
	id, err := t.Store.AddAppPermission(ctx, store.AppPermission{
		SessionID: t.Caller(ctx).SessionID, ToolName: p.ToolName, Input: string(p.Input), ToolUseID: p.ToolUseID,
	}, t.Now())
	if err != nil {
		return permissionDecision{}, err
	}
	if mode, err := t.Store.SessionPermMode(ctx, t.Caller(ctx).SessionID); err == nil && modeAllows(mode, p.ToolName) {
		if _, err := t.Store.AnswerAppPermission(ctx, id, "allow", "", "", t.Now()); err != nil {
			return permissionDecision{}, err
		}
		return permissionDecision{Behavior: "allow", UpdatedInput: p.Input}, nil
	}
	timeout, poll := t.PermissionTimeout, t.PermissionPoll
	if timeout <= 0 {
		timeout = defaultPermissionTimeout
	}
	if poll <= 0 {
		poll = defaultPermissionPoll
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		row, found, err := t.Store.GetAppPermission(ctx, id)
		if err != nil || !found {
			return permissionDecision{}, err
		}
		if row.Status != "pending" {
			return decisionOf(row, p.Input), nil
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			return t.expire(id, p.Input)
		case <-ctx.Done():
			return t.expire(id, p.Input)
		}
	}
}

// modeAllows reports whether the session's permission mode allows tool without asking.
func modeAllows(mode, tool string) bool {
	switch mode {
	case "all":
		return true
	case "edits":
		return slices.Contains([]string{"Edit", "Write", "MultiEdit", "NotebookEdit"}, tool)
	}
	return false
}

// expire turns a still-pending prompt into a timeout, unless the owner just
// answered it; the answer in the store is then the one that counts.
func (t *tools) expire(id int64, input json.RawMessage) (permissionDecision, error) {
	ctx := context.WithoutCancel(context.Background())
	if _, err := t.Store.AnswerAppPermission(ctx, id, "timeout", "", "", t.Now()); err != nil {
		return permissionDecision{}, err
	}
	row, _, err := t.Store.GetAppPermission(ctx, id)
	return decisionOf(row, input), err
}

func decisionOf(row store.AppPermission, input json.RawMessage) permissionDecision {
	switch row.Status {
	case "allow":
		if row.UpdatedInput != "" {
			input = json.RawMessage(row.UpdatedInput)
		}
		return permissionDecision{Behavior: "allow", UpdatedInput: input}
	case "timeout":
		return permissionDecision{Behavior: "deny", Message: "The owner did not answer in time, so Curia denied this tool call. Ask again or carry on without it."}
	}
	msg := row.Message
	if msg == "" {
		msg = "The owner denied this tool call."
	}
	return permissionDecision{Behavior: "deny", Message: msg}
}

// AnswerPermission is what the Code page calls (slice 2) when the owner
// clicks allow or deny on prompt id. updatedInput is "" to run the tool with
// its original input; message is shown to the model on deny. It reports false
// when the prompt was already answered or has timed out.
func AnswerPermission(ctx context.Context, st *store.Store, id int64, allow bool, message, updatedInput string, now time.Time) (bool, error) {
	if allow {
		return st.AnswerAppPermission(ctx, id, "allow", "", updatedInput, now)
	}
	return st.AnswerAppPermission(ctx, id, "deny", message, "", now)
}
