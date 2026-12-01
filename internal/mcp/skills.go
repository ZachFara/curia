package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// The review skills a repository requires before a submit (MIT-510): the user switches them on per
// repository (review.auto_skills); submit_review and complete_task refuse until each ran in the
// session after the head commit, or the agent gives skills_skipped_reason.
const (
	checklistName        = "review_checklist"
	checklistDescription = "Read which review skills the user requires before you submit work from this repository, and which have not run on your latest commit. Read-only; call it before submit_review or complete_task."
	checklistSchema      = `{"type":"object","properties":{}}`

	maxSkippedReason = 300 // the schemas of submit_review and complete_task say the same

	instrChecklist = "Run each skill in its own sub-agent (the Agent tool) on your final commit, put each sub-agent's verdict in your summary, then submit."
)

func (t *tools) checklistTool() Tool {
	return Tool{Name: checklistName, Description: checklistDescription, InputSchema: json.RawMessage(checklistSchema), Call: t.wrap(checklistName, t.checklist)}
}

type checklistResult struct {
	Skills      []string `json:"skills"`
	NotYetRun   []string `json:"not_yet_run"`
	Instruction string   `json:"instruction,omitempty"`
}

// checklist is review_checklist: the caller's repository's required skills, and the ones with no run after its head commit.
func (t *tools) checklist(ctx context.Context, _ json.RawMessage, _ time.Time) (any, *ToolError) {
	req, missing, err := t.skillGate(ctx)
	if err != nil {
		return nil, t.internal(checklistName, err)
	}
	res := checklistResult{Skills: nonNil(req), NotYetRun: nonNil(missing)}
	if len(req) > 0 {
		res.Instruction = instrChecklist
	}
	return res, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// skillGate asks cmd/curia which skills the caller's repository requires and which have no run after the head commit.
func (t *tools) skillGate(ctx context.Context) (required, missing []string, err error) {
	c := t.Caller(ctx)
	if t.SkillGate == nil || c.SessionID == "" || c.Repo == "" {
		return nil, nil, nil
	}
	return t.SkillGate(ctx, c)
}

// skillProblems is the gate of submit_review and complete_task: one problem per required skill that has
// not run on the head commit, none when skipped gives a reason. kept is the reason to store with the
// review: only one that was needed.
func (t *tools) skillProblems(ctx context.Context, skipped string) (ps []Problem, kept string, terr *ToolError) {
	_, missing, err := t.skillGate(ctx)
	if err != nil {
		return nil, "", t.internal("skill gate", err)
	}
	skipped = strings.TrimSpace(skipped)
	switch {
	case utf8.RuneCountInString(skipped) > maxSkippedReason:
		return []Problem{{Field: "skills_skipped_reason", Problem: "must be at most 300 characters"}}, "", nil
	case len(missing) == 0:
		return nil, "", nil
	case skipped != "":
		return nil, skipped, nil
	}
	for _, s := range missing {
		ps = append(ps, Problem{Field: "skills", Problem: "the review skill " + s + " has not run on your latest commit: run it in its own sub-agent on this commit, then submit again; or pass skills_skipped_reason to submit without it"})
	}
	return ps, "", nil
}
