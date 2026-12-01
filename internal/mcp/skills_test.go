package mcp

import (
	"fmt"
	"strings"
	"testing"
)

// MIT-510: with review skills required, submit_review and complete_task refuse until each ran on the head
// commit, unless the agent gives a reason, which is stored on the review.
func TestSkillGateRefusesNamesMissingSkillsAndAcceptsAReason(t *testing.T) {
	f := newFixture(t)
	f.caller.Branch, f.caller.Cwd, f.checkout = "feature/x", "/r/a", "feature/x"
	f.required, f.missing = []string{"code-review", "simplify"}, []string{"simplify"}
	terr := f.wantError("submit_review", submission("Add retries"), "invalid_arguments")
	if len(terr.Problems) != 1 || terr.Problems[0].Field != "skills" || !strings.Contains(terr.Problems[0].Problem, "simplify") ||
		!strings.Contains(terr.Problems[0].Problem, "own sub-agent") || strings.Contains(terr.Problems[0].Problem, "code-review") {
		t.Fatalf("problems = %+v, want one that names only simplify", terr.Problems)
	}
	f.wantNoReview()
	args := submission("Add retries")
	args["skills_skipped_reason"] = strings.Repeat("x", 301)
	f.wantError("submit_review", args, "invalid_arguments")
	args["skills_skipped_reason"] = "docs only change"
	m := f.mustCall("submit_review", args)
	if rs := f.reviews(); len(rs) != 1 || rs[0].SkillsSkipped != "docs only change" {
		t.Fatalf("reviews = %+v, want the reason stored", rs)
	}
	f.missing = nil // every skill ran: accepted, and no stale reason is kept
	f.caller.TaskID = fmt.Sprint(m["task"])
	f.mustCall("submit_review", submission("Add retries again"))
	if rs := f.reviews(); len(rs) != 1 || rs[0].SkillsSkipped != "" {
		t.Fatalf("reviews = %+v, want the reason cleared", rs)
	}
}

func TestSkillGateAppliesToCompleteTaskAndChecklistReadsIt(t *testing.T) {
	f := newFixture(t)
	f.required, f.missing = []string{"code-review"}, []string{"code-review"}
	m := f.mustCall("review_checklist", map[string]any{})
	if got := fmt.Sprint(m["skills"], m["not_yet_run"]); got != "[code-review] [code-review]" || m["instruction"] == "" {
		t.Errorf("checklist = %v", m)
	}
	f.caller.TaskID = "T-1"
	args := map[string]any{"summary": "Done.", "tests_status": "passed"}
	terr := f.wantError("complete_task", args, "invalid_arguments")
	if len(terr.Problems) != 1 || !strings.Contains(terr.Problems[0].Problem, "code-review") {
		t.Fatalf("problems = %+v", terr.Problems)
	}
	f.required, f.missing = nil, nil
	if m = f.mustCall("review_checklist", map[string]any{}); fmt.Sprint(m["skills"]) != "[]" {
		t.Errorf("no skills required: checklist = %v", m)
	}
}
