package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
)

// update_task's fixed texts and schema (MIT-483).
const (
	updateName        = "update_task"
	updateDescription = "Keep a task up to date as you work: set its status to running when you start it, or dropped when it is no longer needed (only a task you filed), and add a short note. The task is your own task or one you filed; leave id out for your own. Ready, review and done are not yours to set."
	updateSchema      = `{"type":"object","properties":{"id":{"type":"string","maxLength":16},"status":{"type":"string","enum":["running","dropped"]},"note":{"type":"string","maxLength":500}}}`

	maxNote = 500 // characters
)

var errRefused = errors.New("update refused") // fn's way out of UpdateTask when a guard refuses

func (t *tools) updateTool() Tool {
	return Tool{Name: updateName, Description: updateDescription, InputSchema: json.RawMessage(updateSchema), Call: t.wrap(updateName, t.update)}
}

type updateArgs struct{ ID, Status, Note string }

type updateResult struct {
	Task   string           `json:"task"`
	Status model.TaskStatus `json:"status"`
}

func refused(msg string) *ToolError { return &ToolError{Code: "refused", Message: msg} }

// update is update_task: the caller's session moves or annotates its own task
// or one it filed. Running is shown through task.Derive (Task.StartedAt), so
// the existing Cairn write-back carries it; ready, review and done are refused.
func (t *tools) update(ctx context.Context, args json.RawMessage, now time.Time) (any, *ToolError) {
	c := t.Caller(ctx)
	if c.SessionID == "" || c.Repo == "" {
		return nil, &ToolError{Code: "no_session", Message: "This call is not from a Curia-tracked session in a repository."}
	}
	if !t.agentFor(c.Repo).Allows("edit_task") {
		return nil, switchOff("edit_task")
	}
	a, note, terr := updateInput(args)
	if terr != nil {
		return nil, terr
	}
	id := a.ID
	if id == "" {
		id = c.TaskID
	}
	if id == "" {
		return nil, &ToolError{Code: "no_task", Message: "This session is not linked to a Curia task: give the id of a task you filed."}
	}
	stored, err := t.Store.UpdateTask(ctx, id, func(cur model.Task) (model.Task, error) {
		if terr = updateGuard(cur, c, a.Status, note); terr != nil {
			return cur, errRefused
		}
		if a.Status == "running" && cur.ID != c.TaskID {
			cur.StartedAt = now
		}
		if a.Status == "dropped" {
			cur.Status = model.TaskDropped
		}
		if note != "" {
			cur.Notes += now.UTC().Format(time.RFC3339) + " " + c.SessionID + ": " + note + "\n"
		}
		cur.UpdatedAt = now
		return cur, nil
	})
	switch {
	case errors.Is(err, errRefused):
		return nil, terr
	case errors.Is(err, store.ErrNoTask):
		return nil, &ToolError{Code: "no_task", Message: "There is no such task."}
	case err != nil:
		return nil, t.internal(updateName, err)
	}
	return updateResult{Task: stored.ID, Status: stored.Status}, nil
}

// updateInput decodes and checks the arguments; note comes back cleaned.
func updateInput(args json.RawMessage) (a updateArgs, note string, terr *ToolError) {
	if terr = decodeArgs(args, &a); terr != nil {
		return a, "", terr
	}
	if utf8.RuneCountInString(a.Note) > maxNote {
		return a, "", invalidArguments([]Problem{{Field: "note", Problem: "must be at most 500 characters"}})
	}
	note = sanitize.Line(a.Note, maxNote)
	if a.Status == "" && note == "" {
		return a, "", invalidArguments([]Problem{{Field: "status", Problem: "give a status or a note"}})
	}
	if a.Status != "" && a.Status != "running" && a.Status != "dropped" {
		return a, "", refused("Only the user marks a task ready, review comes from complete_task or submit_review, and done from the merge. You may set running or dropped.")
	}
	return a, note, nil
}

// updateGuard is who may change cur and how: the caller's own task or one it filed.
func updateGuard(cur model.Task, c Caller, status, note string) *ToolError {
	own, filed := cur.ID == c.TaskID, cur.FiledBy != "" && cur.FiledBy == c.SessionID
	switch {
	case !own && !filed:
		return refused("That task is neither yours nor one you filed.")
	case status == "dropped" && !filed:
		return refused("You may drop only a task you filed yourself.")
	case status != "" && (cur.Status == model.TaskDropped || cur.Status == model.TaskDone):
		return refused("That task is already closed.")
	case status == "running" && !own && cur.Status != model.TaskBacklog:
		return refused("Only a backlog task you filed can be set to running; Curia starts a ready one.")
	case len(cur.Notes)+len(note) > task.MaxBody:
		return refused("The task's notes are full.")
	}
	return nil
}
