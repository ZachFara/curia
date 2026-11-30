package mcp

import (
	"fmt"
	"testing"
)

func submission(title string) map[string]any {
	return map[string]any{"title": title, "description": "Adds retries.", "tests_status": "passed", "tests_detail": "go test ./..."}
}

func TestSubmitReviewOpensAndUpdatesAReview(t *testing.T) {
	f := newFixture(t)
	f.caller.Branch, f.caller.Cwd = "feature/x", "/r/a"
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

func TestSubmitReviewRefusals(t *testing.T) {
	f := newFixture(t)
	f.wantError("submit_review", submission("x"), "no_branch")
	f.caller.Branch = "feature/x"
	f.wantError("submit_review", submission(""), "invalid_arguments")
	f.wantNoReview()
	f.caller.SessionID = ""
	f.wantError("submit_review", submission("x"), "no_session")
}
