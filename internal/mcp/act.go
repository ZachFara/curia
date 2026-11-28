package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/decision"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/task"
)

// ActArgs are the arguments of an action tool, already checked for shape.
type ActArgs struct{ ID, Head, How, Option, Text, Reason string }

// actionTool is one tool that does what only the user could do until the
// user switched its action on for the repository (decision 0046). kind is
// what ID names: a task, a review or a decision.
type actionTool struct{ name, action, kind, desc, schema string }

const (
	idSchema   = `{"type":"object","required":["id"],"properties":{"id":{"type":"string","maxLength":20}}}`
	headSchema = `{"type":"object","required":["id","head"],"properties":{"id":{"type":"string","maxLength":20},"head":{"type":"string","maxLength":64,"description":"The full commit id of the branch head you reviewed."},"how":{"type":"string","enum":["merge","pr"]}}}`
	ansSchema  = `{"type":"object","required":["id"],"properties":{"id":{"type":"string","maxLength":20},"option":{"type":"string","maxLength":8},"text":{"type":"string","maxLength":2000},"reason":{"type":"string","maxLength":1200}}}`
)

var actionTools = []actionTool{
	{"mark_ready", "mark_ready", "task", "Mark a backlog task ready to start. Works only when the user switched agent.mark_ready on for this repository.", idSchema},
	{"spawn_task", "spawn", "task", "Start an agent on a ready task. Works only when the user switched agent.spawn on for this repository.", idSchema},
	{"pause_task", "pause", "task", "Pause a task's session. Works only when the user switched agent.pause on for this repository.", idSchema},
	{"resume_task", "resume", "task", "Resume a paused task. Works only when the user switched agent.resume on for this repository.", idSchema},
	{"clean_task", "clean", "task", "Remove a finished task's worktree and branch. Works only when the user switched agent.clean on for this repository.", idSchema},
	{"approve_review", "approve_merge", "review", "Approve a pending review (R-n) at the head you reviewed: merges, or opens a pull request. Works only when the user switched agent.approve_merge on for this repository.", headSchema},
	{"push_branch", "push", "task", "Push a task's branch to its remote. Works only when the user switched agent.push on for this repository.", idSchema},
	{"answer_decision", "answer_ticket", "decision", "Answer an open decision ticket (D-n) that another session raised, with an option key or text. Works only when the user switched agent.answer_ticket on for this repository.", ansSchema},
}

func (t *tools) actionTools() []Tool {
	out := make([]Tool, 0, len(actionTools))
	for _, a := range actionTools {
		out = append(out, Tool{Name: a.name, Description: a.desc, InputSchema: json.RawMessage(a.schema), Call: t.wrap(a.name, t.actHandler(a))})
	}
	return out
}

// agentFor is the switches that hold for the repository (decision 0046):
// Deps.Agent when set, else the global ones.
func (t *tools) agentFor(repo string) config.Agent {
	if t.Agent != nil {
		return t.Agent(repo)
	}
	return t.Cfg.Agent
}

// switchOff is the refusal that names the switch.
func switchOff(action string) *ToolError {
	return &ToolError{Code: "switch_off", Message: fmt.Sprintf("agent.%s is off for this repository, so you may not do this. "+
		"Only the user can turn it on (curia config set agent.%s true, or in [agent.repos.\"<repo>\"]). Tell the user what you need.", action, action)}
}

func (t *tools) actHandler(a actionTool) handler {
	return func(ctx context.Context, args json.RawMessage, _ time.Time) (any, *ToolError) {
		c := t.Caller(ctx)
		if c.SessionID == "" || c.Repo == "" {
			return nil, &ToolError{Code: "no_session", Message: "This call is not from a Curia-tracked session in a repository."}
		}
		if !t.agentFor(c.Repo).Allows(a.action) {
			return nil, switchOff(a.action)
		}
		var in ActArgs
		if terr := decodeArgs(args, &in); terr != nil {
			return nil, terr
		}
		if terr := t.actCheck(ctx, a, c, in); terr != nil {
			return nil, terr
		}
		if t.Act == nil {
			return nil, &ToolError{Code: "unavailable", Message: "This server cannot carry out actions."}
		}
		line, err := t.Act(ctx, c, a.action, in)
		if err != nil {
			return nil, &ToolError{Code: "refused", Message: sanitize.Line(err.Error(), 400)}
		}
		return map[string]string{"result": sanitize.Line(line, 400)}, nil
	}
}

// actCheck refuses a bad id, and an answer to a ticket the caller raised
// itself (its session or its task): no agent answers its own question.
func (t *tools) actCheck(ctx context.Context, a actionTool, c Caller, in ActArgs) *ToolError {
	bad := func(want string) *ToolError {
		return invalidArguments([]Problem{{Field: "id", Problem: "must be " + want}})
	}
	switch a.kind {
	case "task":
		if !task.ValidID(in.ID) {
			return bad("a task id such as T-12")
		}
	case "review":
		if !task.ValidReviewID(in.ID) {
			return bad("a review id such as R-3")
		}
		if in.Head == "" {
			return invalidArguments([]Problem{{Field: "head", Problem: "is required"}})
		}
	case "decision":
		if !decision.ValidID(in.ID) {
			return bad("a decision id such as D-117")
		}
		d, found, err := t.Store.GetDecision(ctx, in.ID)
		switch {
		case err != nil:
			return t.internal(a.name, err)
		case !found:
			return &ToolError{Code: "not_found", Message: "no such decision"}
		case d.SessionID == c.SessionID || (c.TaskID != "" && d.TaskID == c.TaskID):
			return &ToolError{Code: "own_ticket", Message: "You raised this ticket (or your task did): only the user or another agent may answer it."}
		}
	}
	return nil
}
