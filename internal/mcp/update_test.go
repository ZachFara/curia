package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/task"
)

func (f *fixture) taskByID(id string) model.Task {
	f.t.Helper()
	tk, ok, err := f.st.GetTask(context.Background(), id)
	if err != nil || !ok {
		f.t.Fatalf("task %s: %v %v", id, ok, err)
	}
	return tk
}

func TestUpdateTaskStatusAndNote(t *testing.T) {
	f := newFixture(t)
	f.mustCall("file_task", fileArgs("piece one"))
	f.mustCall("update_task", map[string]any{"id": "T-1", "status": "running", "note": "started"})
	tk := f.taskByID("T-1")
	if tk.StartedAt.IsZero() || tk.Notes == "" || tk.Status != model.TaskBacklog {
		t.Fatalf("stored %+v", tk)
	}
	if got := task.Derive(tk, nil, 0, ""); got != model.TaskRunning {
		t.Errorf("derived %s, want running (the path the Cairn write-back reads)", got)
	}
	f.mustCall("update_task", map[string]any{"id": "T-1", "status": "dropped"})
	if got := f.taskByID("T-1").Status; got != model.TaskDropped {
		t.Errorf("status %s", got)
	}
}

func TestUpdateTaskRefusals(t *testing.T) {
	f := newFixture(t)
	f.mustCall("file_task", fileArgs("mine"))
	for _, s := range []string{"ready", "review"} {
		f.wantError("update_task", map[string]any{"id": "T-1", "status": s}, "refused")
	}
	other := model.Task{Title: "theirs", Repo: "/r/b", Status: model.TaskBacklog, CreatedAt: toolsT0}
	if _, err := f.st.CreateTask(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	f.wantError("update_task", map[string]any{"id": "T-2", "note": "x"}, "refused") // another repository
	f.caller.SessionID = "S2"
	f.wantError("update_task", map[string]any{"id": "T-1", "status": "dropped"}, "refused") // not filed by S2
	if _, err := f.st.CreateTask(context.Background(), model.Task{Title: "assigned here", Repo: "/r/a", Status: model.TaskBacklog, CreatedAt: toolsT0}); err != nil {
		t.Fatal(err)
	}
	f.caller.SessionID, f.caller.TaskID = "S1", "T-3"
	f.wantError("update_task", map[string]any{"status": "dropped"}, "refused") // own task, not filed by it
	f.mustCall("update_task", map[string]any{"note": "own task note"})
}

// MIT-642: a session reports on work the owner assigned it, by T-id or Cairn key; the status it asks for is
// applied or refused, never dropped silently.
func TestUpdateTaskAssignedWork(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	mk := func(src model.TaskSource, ref string) model.Task {
		tk, err := f.st.CreateTask(ctx, model.Task{Title: "assigned", Repo: "/r/a", Status: model.TaskReady, Source: src, SourceRef: ref, CreatedAt: toolsT0})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	local, cairn := mk(model.SourceLocal, ""), mk(model.SourceCairn, "MIT-9")
	got := f.mustCall("update_task", map[string]any{"id": local.ID, "status": "running", "note": "owner asked"})
	if !strings.Contains(fmt.Sprint(got), "running") {
		t.Errorf("reply %v does not say running", got)
	}
	if tk := f.taskByID(local.ID); tk.StartedAt.IsZero() || !strings.Contains(tk.Notes, "S1: owner asked") {
		t.Errorf("not started or session not recorded: %+v", tk)
	}
	f.mustCall("update_task", map[string]any{"id": "MIT-9", "status": "done"})
	if tk := f.taskByID(cairn.ID); tk.Status != model.TaskDone {
		t.Errorf("MIT-9 is %s, want done", tk.Status)
	}
	f.wantError("update_task", map[string]any{"id": "MIT-9", "status": "running"}, "refused") // closed
}
