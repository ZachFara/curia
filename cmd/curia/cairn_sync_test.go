package main

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
)

func syncEnv(t *testing.T, db, cli, repo string, write bool) *monitorEnv {
	t.Helper()
	cfg := config.Config{Cairn: config.Cairn{CLI: cli, WriteStatus: write, SyncEvery: 5 * time.Minute, Projects: map[string]string{"curia": repo}}}
	return &monitorEnv{st: taskOpen(t, db), cfg: cfg, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}
}

// syncFiles is cairnFiles with MIT-1 changed to the given Cairn status and MIT-2 as the only listed issue.
func syncFiles(status string) map[string]string {
	files := maps.Clone(cairnFiles)
	files["list.json"] = `[{"key":"MIT-2","labels":["For AI"],"status":"In Progress"}]`
	files["get-MIT-1.json"] = `{"id":11,"key":"MIT-1","title":"first","description":"brief one","priority":2,"labels":["For AI"],` + status + `}`
	return files
}

func TestCairnSyncImportsNewInProgressTicketOnInterval(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "main")
	cli, calls := cairnFake(t, cairnFiles, false)
	env := syncEnv(t, db, cli, repo, false)
	if err := env.cairnSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	taskImportedByRef(t, db, 2)
	if !strings.Contains(cairnRead(t, calls), "--status Backlog,Todo,In Progress") {
		t.Errorf("list did not ask for In Progress:\n%s", cairnRead(t, calls))
	}
	before := cairnRead(t, calls)
	if err := env.cairnSync(context.Background()); err != nil || cairnRead(t, calls) != before {
		t.Errorf("a second pass inside sync_every ran the CLI (err %v)", err)
	}
	env.lastCairnSync = time.Time{}
	env.cfg.Cairn.SyncEvery = 0
	if err := env.cairnSync(context.Background()); err != nil || cairnRead(t, calls) != before {
		t.Errorf("sync_every = 0 ran the CLI (err %v)", err)
	}
}

func TestCairnSyncCairnClosingWins(t *testing.T) {
	for _, c := range []struct{ name, status string }{
		{"done", `"status":"Done"`},
		{"canceled", `"status":"Canceled"`},
		{"someday", `"status":"Someday"`},
		{"archived", `"status":"Todo","archived_at":"2026-11-29T10:00:00Z"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := cairnHome(t)
			repo := taskRepo(t, "main")
			cli, _ := cairnFake(t, cairnFiles, false)
			env := syncEnv(t, db, cli, repo, false)
			if err := env.cairnSync(context.Background()); err != nil {
				t.Fatal(err)
			}
			cli2, _ := cairnFake(t, syncFiles(c.status), false)
			env.cfg.Cairn.CLI, env.lastCairnSync = cli2, time.Time{}
			if err := env.cairnSync(context.Background()); err != nil {
				t.Fatal(err)
			}
			by := taskImportedByRef(t, db, 2)
			if by["MIT-1"].Status != model.TaskDropped || by["MIT-2"].Status == model.TaskDropped {
				t.Errorf("MIT-1 %s, MIT-2 %s; want MIT-1 dropped only", by["MIT-1"].Status, by["MIT-2"].Status)
			}
		})
	}
}

func TestCairnSyncLeavesRunningTaskAndWriteBackDoesNotReopen(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "main")
	cli, _ := cairnFake(t, cairnFiles, false)
	env := syncEnv(t, db, cli, repo, true)
	ctx := context.Background()
	if err := env.cairnSync(ctx); err != nil {
		t.Fatal(err)
	}
	one := taskImportedByRef(t, db, 2)["MIT-1"]
	if err := env.st.UpsertSession(ctx, model.Session{ID: "s1", Repo: one.Repo, Branch: "b", TaskID: one.ID, State: model.StateWorking}); err != nil {
		t.Fatal(err)
	}
	cli2, calls := cairnFake(t, syncFiles(`"status":"Canceled"`), false)
	env.cfg.Cairn.CLI, env.lastCairnSync = cli2, time.Time{}
	if err := env.cairnSync(ctx); err != nil {
		t.Fatal(err)
	}
	if got := taskImportedByRef(t, db, 2)["MIT-1"]; got.Status == model.TaskDropped {
		t.Fatalf("a running task was dropped: %+v", got)
	}
	if err := env.cairnWriteStatus(ctx); err != nil {
		t.Fatal(err)
	}
	if got := cairnRead(t, calls); strings.Contains(got, "issue update MIT-1") {
		t.Errorf("write-back reopened a task Cairn closed:\n%s", got)
	}
	// Once the agent is gone the next pass drops it.
	if err := env.st.UpsertSession(ctx, model.Session{ID: "s1", Repo: one.Repo, Branch: "b", TaskID: one.ID, State: model.StateEnded}); err != nil {
		t.Fatal(err)
	}
	env.lastCairnSync = time.Time{}
	if err := env.cairnSync(ctx); err != nil {
		t.Fatal(err)
	}
	if got := taskImportedByRef(t, db, 2)["MIT-1"]; got.Status != model.TaskDropped {
		t.Errorf("after the session ended MIT-1 is %s, want dropped", got.Status)
	}
}

func TestCairnSyncFailureIsLoggedNotReturned(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "main")
	env := syncEnv(t, db, "/nonexistent/taskapp", repo, false)
	if err := env.cairnSync(context.Background()); err != nil {
		t.Errorf("a failed sync returned %v, want nil (retry next interval)", err)
	}
	if env.lastCairnSync.IsZero() {
		t.Error("a failed sync did not wait for the next interval")
	}
}
