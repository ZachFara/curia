package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/testkit"
)

func TestCIPrintAndFilter(t *testing.T) {
	pr := &review.CIPR{
		Number: 3, State: "OPEN", Mergeable: "MERGEABLE", URL: "https://github.com/o/r/pull/3",
		Checks: []review.CICheck{{Name: "static", Result: "success", Seconds: 65, URL: "https://x/1"}, {Name: "unit", Result: "running"}},
	}
	all := []ciEntry{
		{Task: "T-1", CIResult: review.CIResult{PR: pr}},
		{Task: "T-2", CIResult: review.CIResult{Note: "no pull request for branch b"}},
		{Task: "T-3", CIResult: review.CIResult{Note: "gh is not installed"}},
		{Task: "T-4", CIResult: review.CIResult{Note: "gh is not installed"}},
	}
	kept := ciWithPR(all)
	if len(kept) != 2 || kept[1].Task != "T-3" {
		t.Fatalf("kept = %+v", kept)
	}
	var b bytes.Buffer
	if err := ciPrint(&b, kept); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"T-1  PR #3  OPEN  mergeable", "static", "1m5s", "T-3: gh is not installed"} {
		if !strings.Contains(b.String(), w) {
			t.Errorf("output lacks %q:\n%s", w, b.String())
		}
	}
}

func TestCICommandNoGH(t *testing.T) {
	// the test default gh is "not installed": one line, no failure
	out, err := runRoot(t, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no task has a pull request") && !strings.Contains(out, "gh is not installed") {
		t.Fatalf("out = %q", out)
	}
}

func TestCIFetchEntriesFromFixture(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/ci/pr_view.json")
	if err != nil {
		t.Fatal(err)
	}
	prev := review.GH
	review.GH = func(context.Context, string, ...string) ([]byte, error) { return raw, nil }
	t.Cleanup(func() { review.GH = prev })
	got := ciFetch(context.Background(), []model.Task{{ID: "T-1", Branch: "b"}, {ID: "T-2", Branch: "c"}})
	if len(got) != 2 || got[1].Task != "T-2" || got[0].PR == nil || got[0].PR.Number != 221 {
		t.Fatalf("got %+v", got)
	}
}

func TestShowCIGivesUpOnSlowGH(t *testing.T) {
	st, err := store.Open(testkit.HookHome(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	tk, err := st.CreateTask(ctx, task.Normalize(model.Task{Title: "x", Repo: "/src/api", BaseBranch: "main", Status: model.TaskReady, CreatedAt: clock()}))
	if err != nil {
		t.Fatal(err)
	}
	if tk, err = st.UpdateTask(ctx, tk.ID, func(cur model.Task) (model.Task, error) { cur.Branch = "b"; return cur, nil }); err != nil {
		t.Fatal(err)
	}
	prev, prevWait := review.GH, showCIWait
	review.GH = func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Second):
			return nil, nil
		}
	}
	showCIWait = 100 * time.Millisecond
	t.Cleanup(func() { review.GH, showCIWait = prev, prevWait })
	start := time.Now()
	r, ok := ciOfTask(ctx, st, tk.ID)
	if !ok || time.Since(start) > 2*time.Second {
		t.Fatalf("ok=%v after %v", ok, time.Since(start))
	}
	if got := ciLine(r); got != "PR status: still checking" {
		t.Fatalf("line = %q", got)
	}
}
