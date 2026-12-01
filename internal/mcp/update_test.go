package mcp

import (
	"context"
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
	for _, s := range []string{"ready", "review", "done"} {
		f.wantError("update_task", map[string]any{"id": "T-1", "status": s}, "refused")
	}
	other := model.Task{Title: "theirs", Repo: "/r/a", Status: model.TaskBacklog, CreatedAt: toolsT0}
	if _, err := f.st.CreateTask(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	f.wantError("update_task", map[string]any{"id": "T-2", "note": "x"}, "refused")
	f.caller.SessionID = "S2"
	f.wantError("update_task", map[string]any{"id": "T-1", "note": "x"}, "refused")
	f.caller.SessionID, f.caller.TaskID = "S1", "T-2"
	f.wantError("update_task", map[string]any{"status": "dropped"}, "refused") // own task, not filed by it
	f.mustCall("update_task", map[string]any{"note": "own task note"})
}
