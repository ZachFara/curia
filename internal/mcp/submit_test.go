package mcp

import (
	"fmt"
	"strings"
	"testing"
)

func submission(title string) map[string]any {
	return map[string]any{"title": title, "description": "Adds retries.", "tests_status": "passed", "tests_detail": "go test ./..."}
}

func TestSubmitReviewOpensAndUpdatesAReview(t *testing.T) {
	f := newFixture(t)
	f.caller.Branch, f.caller.Cwd, f.checkout = "feature/x", "/r/a", "feature/x"
	m := f.mustCall("submit_review", submission("Add retries"))
	if m["review"] != "R-1" || m["updated"] != false {
		t.Fatalf("result = %v, want a new R-1", m)
	}
	if len(f.reviewed) != 1 {
		t.Errorf("reviewed callbacks = %d, want 1", len(f.reviewed))
	}
	tk, found, err := f.st.GetTask(t.Context(), fmt.Sprint(m["task"]))
	if err != nil || !found || tk.Title != "Add retries" || tk.Branch != "feature/x" || tk.BaseBranch != "main" {
		t.Fatalf("task = %+v, %v, %v", tk, found, err)
	}
	f.caller.TaskID = tk.ID // the session row now names the task
	if m = f.mustCall("submit_review", submission("Add retries again")); m["updated"] != true || len(f.reviews()) != 1 {
		t.Errorf("second call = %v, want an update of the one pending review", m)
	}
}

// The review is recorded on the branch checked out now, not the one the session was first seen on (MIT-484).
func TestSubmitReviewRecordsTheCheckedOutBranch(t *testing.T) {
	f := newFixture(t)
	f.caller.Branch, f.checkout = "main", "feature/y"
	m := f.mustCall("submit_review", submission("Add retries"))
	tk, _, err := f.st.GetTask(t.Context(), fmt.Sprint(m["task"]))
	if err != nil || tk.Branch != "feature/y" {
		t.Fatalf("task branch = %q, %v; want feature/y", tk.Branch, err)
	}
}

// Detached HEAD and the base branch are refused with a problem on the branch field (MIT-484).
func TestSubmitReviewRefusesDetachedAndBaseBranch(t *testing.T) {
	f := newFixture(t)
	f.caller.Branch = "feature/x"
	f.checkout = ""
	terr := f.wantError("submit_review", submission("x"), "invalid_arguments")
	if len(terr.Problems) != 1 || terr.Problems[0].Field != "branch" || !strings.Contains(terr.Problems[0].Problem, "check out a branch first") {
		t.Fatalf("detached problems = %+v", terr.Problems)
	}
	f.checkout = "main"
	terr = f.wantError("submit_review", submission("x"), "invalid_arguments")
	if len(terr.Problems) != 1 || terr.Problems[0].Field != "branch" || !strings.Contains(terr.Problems[0].Problem, "base branch main") {
		t.Fatalf("base problems = %+v", terr.Problems)
	}
	f.wantNoReview()
}

func TestSubmitReviewRefusals(t *testing.T) {
	f := newFixture(t)
	f.wantError("submit_review", submission("x"), "no_branch")
	f.caller.Branch = "feature/x"
	f.wantError("submit_review", submission(""), "invalid_arguments")
	f.wantNoReview()
	f.caller.SessionID = ""
	f.wantError("submit_review", submission("x"), "no_session")
}
