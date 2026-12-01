package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func TestServewebBoardTokensDashAndSort(t *testing.T) {
	f := servewebWFix(t)
	ctx := context.Background()
	small, big := 2.0, 8.0
	a, err := f.st.CreateTask(ctx, model.Task{Title: "small", Repo: "/r/api", Status: model.TaskBacklog, CreatedAt: serveT0, Points: &small})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.st.CreateTask(ctx, model.Task{Title: "bigger", Repo: "/r/api", Status: model.TaskBacklog, CreatedAt: serveT0, Points: &big}); err != nil {
		t.Fatal(err)
	}
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	line := `{"type":"assistant","message":{"id":"m1","model":"x","usage":{"input_tokens":1000,"cache_creation_input_tokens":0,"output_tokens":500},"content":[]}}` + "\n"
	if err = os.WriteFile(tr, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readSession("s1", model.StateIdle, "%1")
	s.TaskID, s.TranscriptPath, s.UpdatedAt, s.StartedAt = a.ID, tr, f.clock(), f.clock()
	if err = f.st.UpsertSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	tab := servewebGet(t, f, cookie, "/board?view=table")
	if !strings.Contains(tab, "1.5k tok") || !strings.Contains(tab, `<td class="n z">–</td>`) {
		t.Error("table lacks tokens for the task with a transcript or a dash for the other")
	}
	if !strings.Contains(tab, "sort=tokens") {
		t.Error("the tokens header is not a sort link")
	}
	by := servewebGet(t, f, cookie, "/board?view=table&sort=points")
	if strings.Index(by, "bigger") > strings.Index(by, "small") {
		t.Error("sort=points does not put the bigger estimate first")
	}
}
