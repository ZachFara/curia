package main

import (
	"context"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/testkit"
)

func TestMergeRefs(t *testing.T) {
	got := mergeRefs([]string{"fix(x): thing (MIT-641)\n\nCloses T-12, not xMIT-9y or t-3. See MIT-642.", "plain"})
	for _, k := range []string{"MIT-641", "T-12", "MIT-642"} {
		if !got[k] {
			t.Errorf("missing %s in %v", k, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("want exactly 3 refs, got %v", got)
	}
}

func TestDoneOnMergeMarksNamedTasks(t *testing.T) {
	repo := taskRepo(t, "main")
	env := syncEnv(t, cairnHome(t), "", repo, false)
	ctx := context.Background()
	mk := func(title string, src model.TaskSource, ref string) model.Task {
		tk, err := env.st.CreateTask(ctx, task.Normalize(model.Task{Title: title, Repo: repo, BaseBranch: "main", Status: model.TaskReady, Source: src, SourceRef: ref, CreatedAt: time.Now()}))
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	local, cairn, other := mk("local", model.SourceLocal, ""), mk("cairn", model.SourceCairn, "MIT-7"), mk("other", model.SourceLocal, "")
	if err := env.doneOnMerge(ctx); err != nil { // first sight: only records the head
		t.Fatal(err)
	}
	testkit.GitRun(t, repo, "commit", "-q", "--allow-empty", "-m", "feat: work ("+local.ID+")\n\nAlso MIT-7 and ZZ-99.")
	if err := env.doneOnMerge(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id   string
		want model.TaskStatus
	}{{local.ID, model.TaskDone}, {cairn.ID, model.TaskDone}, {other.ID, model.TaskReady}} {
		if got, _, _ := env.st.GetTask(ctx, c.id); got.Status != c.want {
			t.Errorf("%s is %s, want %s", c.id, got.Status, c.want)
		}
	}
}
