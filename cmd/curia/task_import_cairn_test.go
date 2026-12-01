package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
)

// cairnFake writes a fake `taskapp` that serves the given files (list.json,
// get-<KEY>.json, rel-<id>.json under dir) and appends every call to calls.
// The JSON shapes are those of `taskapp --json` read from a copy of the real database.
func cairnFake(t *testing.T, files map[string]string, failUpdate bool) (cli, calls string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	calls = filepath.Join(dir, "calls.log")
	fail := ""
	if failUpdate {
		fail = "exit 1"
	}
	script := `#!/bin/sh
echo "$@" >> '` + calls + `'
case "$*" in
"--json issue list"*) cat '` + dir + `/list.json' ;;
"--json issue get "*) cat '` + dir + `/get-'"$4"'.json' ;;
"--json api call relations_for_issue --args "*) id=$(echo "$6" | tr -dc 0-9); cat '` + dir + `/rel-'"$id"'.json' ;;
"issue update "*) ` + fail + ` ;;
*) echo "unexpected: $*" >&2; exit 2 ;;
esac
`
	cli = filepath.Join(dir, "taskapp")
	if err := os.WriteFile(cli, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("chmod", "+x", cli).CombinedOutput(); err != nil {
		t.Fatalf("chmod: %v %s", err, out)
	}
	return cli, calls
}

func cairnConfig(t *testing.T, cli string, write bool) {
	t.Helper()
	home, _ := os.UserHomeDir()
	path := configFile(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	w := "false"
	if write {
		w = "true"
	}
	if err := os.WriteFile(path, []byte("[cairn]\ncli = \""+cli+"\"\nwrite_status = "+w+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func cairnHome(t *testing.T) string {
	t.Helper()
	return taskHome(t)
}

func cairnRead(t *testing.T, path string) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Clean(path))
	return string(b)
}

var cairnFiles = map[string]string{
	"list.json": `[{"key":"MIT-1","labels":["For AI"],"priority":"High","project":"Curia","status":"Backlog","title":"first"},
	  {"key":"MIT-2","labels":["For AI","By AI"],"priority":"Medium","project":"Curia","status":"Todo","title":"second"},
	  {"key":"MIT-3","labels":["Other"],"priority":"Low","project":"Curia","status":"Todo","title":"not for AI"}]`,
	"get-MIT-1.json": `{"id":11,"key":"MIT-1","title":"first\u001b[31m task","description":"brief one","priority":2,"labels":["For AI"]}`,
	"get-MIT-2.json": `{"id":12,"key":"MIT-2","title":"second","description":"brief two","priority":3,"labels":["For AI","By AI"]}`,
	"rel-11.json":    `[{"from":11,"kind":"blocks","to":12},{"from":99,"kind":"blocks","to":11}]`,
	"rel-12.json":    `[{"from":11,"kind":"blocks","to":12}]`,
}

func TestCairnImportMapsAndKeepsStatus(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "trunk")
	cli, calls := cairnFake(t, cairnFiles, false)
	cairnConfig(t, cli, false)

	out := taskMust(t, "task", "import", "--cairn", "--repo", repo)
	if !strings.Contains(out, "imported 2, updated 0") {
		t.Fatalf("output:\n%s", out)
	}
	byRef := taskImportedByRef(t, db, 2)
	one, two := byRef["MIT-1"], byRef["MIT-2"]
	if one.Source != model.SourceCairn || one.Title != "first task" || !strings.HasPrefix(one.Body, "Cairn MIT-1\n\nbrief one") || one.Repo != repo || one.BaseBranch != "trunk" {
		t.Errorf("MIT-1 stored as %+v", one)
	}
	if len(two.Needs) != 1 || two.Needs[0] != one.ID || len(one.Needs) != 0 {
		t.Errorf("needs: MIT-1 %v, MIT-2 %v; want MIT-2 to need %s (the edge from outside the set is dropped)", one.Needs, two.Needs, one.ID)
	}
	if got := cairnRead(t, calls); strings.Contains(got, "update") || strings.Contains(got, "relation add") {
		t.Errorf("an import wrote to Cairn:\n%s", got)
	}
}

func TestCairnReimportUpdatesTextNotStatus(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "trunk")
	cli, _ := cairnFake(t, cairnFiles, false)
	cairnConfig(t, cli, false)
	taskMust(t, "task", "import", "--cairn", "--repo", repo)
	two := taskImportedByRef(t, db, 2)["MIT-2"]
	// Cairn changed the text; the user marked MIT-2 ready. Status stays, text and tags follow.
	taskMust(t, "task", "ready", two.ID)
	files := map[string]string{}
	for k, v := range cairnFiles {
		files[k] = v
	}
	files["get-MIT-2.json"] = `{"id":12,"key":"MIT-2","title":"second v2","description":"brief v2","priority":3,"labels":["For AI","New Label"]}`
	cli2, _ := cairnFake(t, files, false)
	cairnConfig(t, cli2, false)
	out := taskMust(t, "task", "import", "--cairn", "--repo", repo)
	if !strings.Contains(out, "imported 0, updated 1, unchanged 1") {
		t.Fatalf("second import:\n%s", out)
	}
	again := taskImportedByRef(t, db, 2)["MIT-2"]
	if again.Title != "second v2" || !strings.Contains(again.Body, "brief v2") || again.Status != model.TaskReady || again.Tags[len(again.Tags)-1] != "new-label" || len(again.Needs) != 1 {
		t.Errorf("after re-import: %+v", again)
	}
}

func TestCairnImportInProgressSetsStartedAt(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "trunk")
	files := map[string]string{}
	for k, v := range cairnFiles {
		files[k] = v
	}
	files["get-MIT-1.json"] = `{"id":11,"key":"MIT-1","title":"first","description":"brief one","priority":2,"labels":["For AI"],"status":"In Progress"}`
	cli, _ := cairnFake(t, files, false)
	cairnConfig(t, cli, false)
	taskMust(t, "task", "import", "--cairn", "--repo", repo)
	created := taskImportedByRef(t, db, 2)["MIT-1"]
	if created.StartedAt.IsZero() || created.Status != model.TaskReady {
		t.Fatalf("In Progress import: status %s, started_at %v; want ready and started", created.Status, created.StartedAt)
	}
	// Back to Next in Cairn: not started any more.
	files["get-MIT-1.json"] = `{"id":11,"key":"MIT-1","title":"first","description":"brief one","priority":2,"labels":["For AI"],"status":"Next"}`
	cli2, _ := cairnFake(t, files, false)
	cairnConfig(t, cli2, false)
	taskMust(t, "task", "import", "--cairn", "--repo", repo)
	if back := taskImportedByRef(t, db, 2)["MIT-1"]; !back.StartedAt.IsZero() || back.Status != model.TaskReady {
		t.Fatalf("Next re-import: status %s, started_at %v; want ready and not started", back.Status, back.StartedAt)
	}
}

func TestCairnImportKeepsEdgeToBlockerThatLeftTheList(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "main")
	cli, _ := cairnFake(t, cairnFiles, false)
	cairnConfig(t, cli, false)
	taskMust(t, "task", "import", "--cairn", "--repo", repo)
	// MIT-1 moved on in Cairn (In Progress), so only MIT-2 is listed now.
	files := map[string]string{}
	for k, v := range cairnFiles {
		files[k] = v
	}
	files["list.json"] = `[{"key":"MIT-2","labels":["For AI"]}]`
	cli2, _ := cairnFake(t, files, false)
	cairnConfig(t, cli2, false)
	taskMust(t, "task", "import", "--cairn", "--repo", repo)
	byRef := taskImportedByRef(t, db, 2)
	if got := byRef["MIT-2"].Needs; len(got) != 1 || got[0] != byRef["MIT-1"].ID {
		t.Errorf("MIT-2 needs %v, want %s kept", got, byRef["MIT-1"].ID)
	}
}

func TestCairnImportRefusals(t *testing.T) {
	cairnHome(t)
	repo := taskRepo(t, "main")
	if out, err := taskRun(t, nil, "task", "import", "--cairn", "--repo", repo); err == nil || !strings.Contains(err.Error(), "cairn.cli") {
		t.Errorf("no cairn.cli: err %v\n%s", err, out)
	}
	cli, calls := cairnFake(t, cairnFiles, false)
	cairnConfig(t, cli, false)
	for _, args := range [][]string{
		{"task", "import", "--cairn", "--linear"},
		{"task", "import", "--cairn", "--project", "a b;rm"},
		{"task", "import", "--cairn", "--team", "ENG"},
	} {
		if _, err := taskRun(t, nil, append(args, "--repo", repo)...); err == nil {
			t.Errorf("curia %v was accepted", args)
		}
	}
	if got := cairnRead(t, calls); got != "" {
		t.Errorf("a refused import ran the CLI:\n%s", got)
	}
}

func TestCairnWriteStatusOncePerChange(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "main")
	cli, calls := cairnFake(t, cairnFiles, false)
	cairnConfig(t, cli, true)
	taskMust(t, "task", "import", "--cairn", "--repo", repo)
	st := taskOpen(t, db)
	one := taskImportedByRef(t, db, 2)["MIT-1"]
	env := &monitorEnv{st: st, cfg: config.Config{Cairn: config.Cairn{CLI: cli, WriteStatus: true}}, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}
	ctx := context.Background()
	pass := func() string {
		t.Helper()
		if err := env.cairnWriteStatus(ctx); err != nil {
			t.Fatal(err)
		}
		return cairnRead(t, calls)
	}
	if got := pass(); strings.Contains(got, "update") {
		t.Fatalf("a backlog task was written back:\n%s", got)
	}
	if err := st.UpsertSession(ctx, model.Session{ID: "s1", Repo: repo, Branch: "b", TaskID: one.ID, State: model.StateWorking}); err != nil {
		t.Fatal(err)
	}
	if got := pass(); strings.Count(got, "issue update MIT-1 --status In Progress") != 1 {
		t.Fatalf("running did not write In Progress once:\n%s", got)
	}
	if got := pass(); strings.Count(got, "issue update") != 1 {
		t.Errorf("the same status was written twice:\n%s", got)
	}
	env.cfg.Cairn.WriteStatus = false
	if err := st.UpsertSession(ctx, model.Session{ID: "s1", Repo: repo, Branch: "b", TaskID: one.ID, State: model.StateEnded}); err != nil {
		t.Fatal(err)
	}
	if got := pass(); strings.Count(got, "issue update") != 1 {
		t.Errorf("write_status = false still wrote:\n%s", got)
	}
}

func TestCairnWriteStatusRetriesAFailedWrite(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "main")
	cli, calls := cairnFake(t, cairnFiles, true)
	cairnConfig(t, cli, true)
	taskMust(t, "task", "import", "--cairn", "--repo", repo)
	st := taskOpen(t, db)
	one := taskImportedByRef(t, db, 2)["MIT-1"]
	ctx := context.Background()
	if err := st.UpsertSession(ctx, model.Session{ID: "s1", Repo: repo, Branch: "b", TaskID: one.ID, State: model.StateWorking}); err != nil {
		t.Fatal(err)
	}
	env := &monitorEnv{st: st, cfg: config.Config{Cairn: config.Cairn{CLI: cli, WriteStatus: true}}, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}
	_ = env.cairnWriteStatus(ctx)
	_ = env.cairnWriteStatus(ctx)
	if n := strings.Count(cairnRead(t, calls), "issue update"); n != 2 {
		t.Errorf("a failed write was tried %d times over two passes, want 2", n)
	}
	if got, _, _ := st.GetTask(ctx, one.ID); got.CairnStatus != "" {
		t.Errorf("a failed write left cairn_status %q", got.CairnStatus)
	}
}

func TestCairnImportStoresAndUpdatesPoints(t *testing.T) {
	db := cairnHome(t)
	repo := taskRepo(t, "trunk")
	files := map[string]string{}
	for k, v := range cairnFiles {
		files[k] = v
	}
	files["get-MIT-1.json"] = strings.Replace(cairnFiles["get-MIT-1.json"], `"priority":2`, `"points":5.5,"priority":2`, 1)
	cli, _ := cairnFake(t, files, false)
	cairnConfig(t, cli, false)
	taskMust(t, "task", "import", "--cairn", "--repo", repo)
	by := taskImportedByRef(t, db, 2)
	if p := by["MIT-1"].Points; p == nil || *p != 5.5 {
		t.Errorf("MIT-1 points = %v, want 5.5", p)
	}
	if by["MIT-2"].Points != nil {
		t.Errorf("MIT-2 has no points in Cairn, stored %v", *by["MIT-2"].Points)
	}
	files["get-MIT-1.json"] = strings.Replace(cairnFiles["get-MIT-1.json"], `"priority":2`, `"points":8,"priority":2`, 1)
	cli2, _ := cairnFake(t, files, false)
	cairnConfig(t, cli2, false)
	if out := taskMust(t, "task", "import", "--cairn", "--repo", repo); !strings.Contains(out, "updated 1") {
		t.Errorf("a points change is not an update:\n%s", out)
	}
	if p := taskImportedByRef(t, db, 2)["MIT-1"].Points; p == nil || *p != 8 {
		t.Errorf("after re-import MIT-1 points = %v, want 8", p)
	}
}
