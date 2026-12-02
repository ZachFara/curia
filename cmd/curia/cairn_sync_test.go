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
	if !strings.Contains(cairnRead(t, calls), "--status Backlog,Inbox,Someday,Todo,Next,In Progress,Delegated,In Review") {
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
		{"duplicate", `"status":"Duplicate"`},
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
			want := model.TaskDropped
			if c.name == "done" {
				want = model.TaskDone
			}
			if by["MIT-1"].Status != want || by["MIT-2"].Status == model.TaskDropped {
				t.Errorf("MIT-1 %s, MIT-2 %s; want MIT-1 %s only", by["MIT-1"].Status, by["MIT-2"].Status, want)
			}
		})
	}
}

// MIT-641: a started task with no live agent whose Cairn ticket is Done is closed, not left Running.
func TestCairnSyncClosesStartedTaskWithoutAgent(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "main")
	files := maps.Clone(cairnFiles)
	files["get-MIT-1.json"] = `{"id":11,"key":"MIT-1","title":"first","description":"b","priority":2,"labels":["For AI"],"status":"In Progress"}`
	cli, _ := cairnFake(t, files, false)
	env := syncEnv(t, db, cli, repo, false)
	if err := env.cairnSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if one := taskImportedByRef(t, db, 2)["MIT-1"]; one.StartedAt.IsZero() {
		t.Fatalf("In Progress did not start MIT-1: %+v", one)
	}
	cli2, _ := cairnFake(t, syncFiles(`"status":"Done"`), false)
	env.cfg.Cairn.CLI, env.lastCairnSync = cli2, time.Time{}
	if err := env.cairnSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := taskImportedByRef(t, db, 2)["MIT-1"]; got.Status != model.TaskDone || !strings.Contains(got.Notes, "Cairn is Done") {
		t.Errorf("MIT-1 %s, notes %q; want done with a note", got.Status, got.Notes)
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

// Each Cairn status of a listed issue lands on its Curia status (MIT-459). A task starts at the mapped status;
// a later sync follows Cairn when Cairn changed last, and a dropped task stays dropped.
func TestCairnSyncMapsEachStatus(t *testing.T) {
	for _, c := range []struct {
		cairn string
		want  model.TaskStatus
	}{
		{"Backlog", model.TaskBacklog},
		{"Inbox", model.TaskBacklog},
		{"Someday", model.TaskBacklog},
		{"Todo", model.TaskReady},
		{"Next", model.TaskReady},
		{"In Progress", model.TaskReady},
		{"In Review", model.TaskReady},
		{"Done", model.TaskDone},
		{"Canceled", model.TaskDropped},
		{"Duplicate", model.TaskDropped},
	} {
		t.Run(c.cairn, func(t *testing.T) {
			db := cairnHome(t)
			repo := taskRepo(t, "main")
			files := maps.Clone(cairnFiles)
			files["get-MIT-1.json"] = `{"id":11,"key":"MIT-1","title":"first","description":"b","priority":2,"labels":["For AI"],"status":"` + c.cairn + `"}`
			cli, _ := cairnFake(t, files, false)
			env := syncEnv(t, db, cli, repo, false)
			if err := env.cairnSync(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := taskImportedByRef(t, db, 2)["MIT-1"].Status; got != c.want {
				t.Errorf("Cairn %s stored as %s, want %s", c.cairn, got, c.want)
			}
		})
	}
}

func TestCairnSyncFollowsCairnStatusLater(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "main")
	cli, _ := cairnFake(t, cairnFiles, false)
	env := syncEnv(t, db, cli, repo, false)
	ctx := context.Background()
	if err := env.cairnSync(ctx); err != nil {
		t.Fatal(err)
	}
	by := taskImportedByRef(t, db, 2)
	run := func(status string) {
		t.Helper()
		files := maps.Clone(cairnFiles)
		files["get-MIT-2.json"] = `{"id":12,"key":"MIT-2","title":"second","description":"brief two","priority":3,"labels":["For AI"],"status":"` + status + `"}`
		cli2, _ := cairnFake(t, files, false)
		env.cfg.Cairn.CLI, env.lastCairnSync = cli2, time.Time{}
		if err := env.cairnSync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	two := by["MIT-2"].ID
	run("In Progress")
	if got := taskImportedByRef(t, db, 2)["MIT-2"].Status; got != model.TaskReady {
		t.Fatalf("after In Progress: %s, want ready", got)
	}
	run(`Backlog","updated_at":"2000-01-01T00:00:00Z`)
	if got := taskImportedByRef(t, db, 2)["MIT-2"].Status; got != model.TaskReady {
		t.Errorf("Cairn Backlog changed before the task did, yet took ready back to %s", got)
	}
	run(`Someday","updated_at":"2099-01-01T00:00:00Z`)
	if got := taskImportedByRef(t, db, 2)["MIT-2"]; got.Status != model.TaskBacklog || !strings.Contains(got.Notes, "Cairn is Someday: ready -> backlog") {
		t.Errorf("a newer Cairn Someday left %s, notes %q", got.Status, got.Notes)
	}
	if _, err := env.st.UpdateTask(ctx, two, func(x model.Task) (model.Task, error) { x.Status = model.TaskDropped; return x, nil }); err != nil {
		t.Fatal(err)
	}
	run(`In Progress","updated_at":"2099-01-01T00:00:00Z`)
	if got := taskImportedByRef(t, db, 2)["MIT-2"].Status; got != model.TaskDropped {
		t.Errorf("a dropped task came back as %s", got)
	}
}

// MIT-526: the sync job gets its own cairnLimit, not the 20 seconds of the other jobs, or a slow Cairn CLI
// kills it before it closes Done issues.
func TestMonitorJobLimitGivesCairnSyncItsOwnLimit(t *testing.T) {
	if got := monitorJobLimit(monitorJob{name: "sync cairn"}); got != cairnLimit {
		t.Errorf("sync cairn limit %v, want %v", got, cairnLimit)
	}
	if got := monitorJobLimit(monitorJob{name: "pr watch"}); got != monitorJobTimeout {
		t.Errorf("pr watch limit %v, want %v", got, monitorJobTimeout)
	}
}
