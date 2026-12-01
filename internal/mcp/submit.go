package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
)

// submit_review's fixed texts and schema (MIT-479).
const (
	submitName        = "submit_review"
	submitDescription = "Submit your current branch to the user's review queue before any pull request goes out. Works in any session, including one the user started by hand. Give a pull request title (aim for 72 characters or fewer), a description, and the tests you ran. Commit everything first; do not push or open a pull request. The user approves it or sends it back with a note."
	submitSchema      = `{"type":"object","required":["title","description","tests_status"],"properties":{"title":{"type":"string","maxLength":120},"description":{"type":"string","maxLength":2000},"tests_status":{"type":"string","enum":["passed","failed","not_run"]},"tests_detail":{"type":"string","maxLength":200},"base":{"type":"string","maxLength":200},"skills_skipped_reason":{"type":"string","maxLength":300}}}`

	defaultSubmitBase = "main"
	msgNoBranch       = "This session has no known git branch, so there is nothing to submit. Commit your work on a branch first."
)

func (t *tools) submitTool() Tool {
	return Tool{Name: submitName, Description: submitDescription, InputSchema: json.RawMessage(submitSchema), Call: t.wrap(submitName, t.submit)}
}

type submitArgs struct {
	Title         string `json:"title"`
	Description   string `json:"description"`
	TestsStatus   string `json:"tests_status"`
	TestsDetail   string `json:"tests_detail"`
	Base          string `json:"base"`
	SkillsSkipped string `json:"skills_skipped_reason"`
}

// submitGuard is submit_review's checks on the caller, before its arguments are read.
func (t *tools) submitGuard(c Caller) *ToolError {
	switch {
	case c.SessionID == "" || c.Repo == "":
		return &ToolError{Code: "no_session", Message: "This call is not from a Curia-tracked session in a repository, so there is nowhere to submit."}
	case !t.agentFor(c.Repo).Allows("submit_review"):
		return switchOff("submit_review")
	case c.TeamRole == model.RoleTeammate:
		return &ToolError{Code: "ask_lead", Message: msgDoneLead}
	case c.Branch == "":
		return &ToolError{Code: "no_branch", Message: msgNoBranch}
	}
	return nil
}

// branchProblems refuses a detached HEAD and the base branch (MIT-484).
func branchProblems(cur, base string) []Problem {
	switch cur {
	case "":
		return []Problem{{Field: "branch", Problem: "check out a branch first"}}
	case base:
		return []Problem{{Field: "branch", Problem: fmt.Sprintf("you are on the base branch %s: create a branch for this work, commit there, and submit again", base)}}
	}
	return nil
}

// submit is submit_review: the caller's session puts its own branch in the
// review queue. A session with a task updates that task's review as
// complete_task does; one without gets a launched task row of its own
// (title, description, branch, directory) so the review has what it needs.
func (t *tools) submit(ctx context.Context, args json.RawMessage, now time.Time) (any, *ToolError) {
	c := t.Caller(ctx)
	if terr := t.submitGuard(c); terr != nil {
		return nil, terr
	}
	var a submitArgs
	if terr := decodeArgs(args, &a); terr != nil {
		return nil, terr
	}
	done := task.NormalizeCompletion(task.Completion{
		Summary: a.Description, Tests: model.TestsStatus(a.TestsStatus), TestsDetail: a.TestsDetail,
	})
	ps := toProblems(task.ValidateCompletion(done))
	if utf8.RuneCountInString(a.Title) > task.MaxTitle {
		ps = append(ps, Problem{Field: "title", Problem: "must be at most 120 characters"})
	}
	base := a.Base
	if base == "" {
		base = defaultSubmitBase
	}
	cur, berr := t.CurrentBranch(ctx, c.Cwd)
	if berr != nil {
		return nil, t.internal(submitName, berr)
	}
	ps = append(ps, branchProblems(cur, base)...)
	tk := task.Normalize(model.Task{
		Title: a.Title, Body: done.Summary, Repo: c.Repo, BaseBranch: base, Branch: cur, Worktree: c.Cwd,
		Status: model.TaskBacklog, Source: model.SourceLocal, CreatedAt: now, LaunchedAt: now, Pane: c.Pane,
	})
	if c.TaskID == "" {
		ps = append(ps, toProblems(task.Validate(tk))...)
	}
	gate, skipped, terr := t.skillProblems(ctx, a.SkillsSkipped)
	if terr != nil {
		return nil, terr
	}
	if ps = append(ps, gate...); len(ps) > 0 {
		return nil, invalidArguments(ps)
	}
	rv := model.Review{TaskID: c.TaskID, SessionID: c.SessionID, Summary: done.Summary, Tests: done.Tests, TestsDetail: done.TestsDetail, CreatedAt: now, SkillsSkipped: skipped}
	var (
		r       model.Review
		updated bool
		err     error
	)
	if c.TaskID != "" {
		r, updated, err = t.Store.CompleteTask(ctx, rv)
	} else {
		r, err = t.Store.SubmitReview(ctx, tk, rv)
	}
	if errors.Is(err, store.ErrNoTask) {
		return nil, &ToolError{Code: "no_task", Message: "Task " + sanitize.Line(c.TaskID, maxTaskIDEcho) + " does not exist or was dropped."}
	}
	if err != nil {
		return nil, t.internal(submitName, err)
	}
	if !updated && t.Reviewed != nil {
		t.Reviewed(ctx, r, c.Pane)
	}
	return completeResult{Review: r.ID, Task: r.TaskID, Updated: updated, Instruction: instrComplete}, nil
}
