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
	updateDescription = "Keep a task up to date as you work: set its status to running when you start it, done when you finish it, or dropped when it is no longer needed (only a task you filed), and add a short note. Leave id out for your own task; for work the owner assigned you in chat, give its T-id or Cairn key (MIT-123). Ready and review are not yours to set."
	updateSchema      = `{"type":"object","properties":{"id":{"type":"string","maxLength":16},"status":{"type":"string","enum":["running","done","dropped"]},"note":{"type":"string","maxLength":500}}}`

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

// update is update_task: the caller's session moves or annotates a task of its repository that it names (its own,
// one it filed, or one the owner assigned in chat). Running is shown through task.Derive (Task.StartedAt) and done
// is stored; the existing Cairn write-back carries both. Ready and review are refused; a status never applies silently.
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
		return nil, &ToolError{Code: "no_task", Message: "This session is not linked to a Curia task: give the T-id or Cairn key of the task you work on."}
	}
	id = t.resolveTask(ctx, c.Repo, id)
	stored, err := t.Store.UpdateTask(ctx, id, func(cur model.Task) (model.Task, error) {
		if terr = updateGuard(cur, c, a.Status, note); terr != nil {
			return cur, errRefused
		}
		return applyUpdate(cur, c, a.Status, note, now), nil
	})
	switch {
	case errors.Is(err, errRefused):
		return nil, terr
	case errors.Is(err, store.ErrNoTask):
		return nil, &ToolError{Code: "no_task", Message: "There is no such task."}
	case err != nil:
		return nil, t.internal(updateName, err)
	}
	res := updateResult{Task: stored.ID, Status: stored.Status}
	if a.Status == "running" {
		res.Status = model.TaskRunning // shown through task.Derive; the stored status stays backlog or ready
	}
	return res, nil
}

// applyUpdate is cur with status and note applied; the note names the session that set them.
func applyUpdate(cur model.Task, c Caller, status, note string, now time.Time) model.Task {
	if status == "running" && cur.ID != c.TaskID {
		cur.StartedAt = now
	}
	if status == "dropped" || status == "done" {
		cur.Status = model.TaskStatus(status)
	}
	if note != "" {
		cur.Notes += now.UTC().Format(time.RFC3339) + " " + c.SessionID + ": " + note + "\n"
	}
	cur.UpdatedAt = now
	return cur
}

// resolveTask turns a Cairn key (MIT-123) of a task in repo into its T-id; anything else comes back as given.
func (t *tools) resolveTask(ctx context.Context, repo, id string) string {
	if _, ok, err := t.Store.GetTask(ctx, id); ok || err != nil || !task.CairnKeyRe.MatchString(id) {
		return id
	}
	ts, err := t.Store.ListTasks(ctx, store.TaskFilter{Repo: repo})
	if err != nil {
		return id
	}
	for _, x := range ts {
		if x.Source == model.SourceCairn && x.SourceRef == id {
			return x.ID
		}
	}
	return id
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
	if a.Status != "" && a.Status != "running" && a.Status != "done" && a.Status != "dropped" {
		return a, "", refused("Only the user marks a task ready, and review comes from complete_task or submit_review. You may set running, done or dropped.")
	}
	return a, note, nil
}

// updateGuard is who may change cur and how: any task of the caller's repository that the session names (the owner
// assigned it in chat; the note records the session), but a task is dropped only by the session that filed it.
func updateGuard(cur model.Task, c Caller, status, note string) *ToolError {
	filed := cur.FiledBy != "" && cur.FiledBy == c.SessionID
	switch {
	case cur.Repo != c.Repo:
		return refused("That task is in another repository.")
	case status == "dropped" && !filed:
		return refused("You may drop only a task you filed yourself.")
	case status != "" && (cur.Status == model.TaskDropped || cur.Status == model.TaskDone):
		return refused("That task is already closed.")
	case len(cur.Notes)+len(note) > task.MaxBody:
		return refused("The task's notes are full.")
	}
	return nil
}
