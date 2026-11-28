package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// taskTodayDoc is the part of `curia task today --json` the tests read.
type taskTodayDoc struct {
	InProgress []taskLsRow `json:"in_progress"`
	UpNext     []taskLsRow `json:"up_next"`
	DoneSince  []taskLsRow `json:"done_since"`
}

func taskTodayRows(t *testing.T, args ...string) taskTodayDoc {
	t.Helper()
	out := taskMust(t, append([]string{"task", "today", "--json"}, args...)...)
	var got taskTodayDoc
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	return got
}

func taskIDsOf(rows []taskLsRow) []string {
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestTaskTodaySections(t *testing.T) {
	db := taskHome(t)
	repo := taskRepo(t, "main")
	ctx := context.Background()
	now := decisionsParse(t, taskNow)
	st := taskOpen(t, db)
	taskMust(t, "task", "add", "Running", "--repo", repo)                        // T-1
	taskMust(t, "task", "add", "Needs answer", "--repo", repo)                   // T-2
	taskMust(t, "task", "add", "In review", "--repo", repo)                      // T-3
	taskMust(t, "task", "add", "Ready low", "--repo", repo, "--priority", "P3")  // T-4
	taskMust(t, "task", "add", "Ready high", "--repo", repo, "--priority", "P1") // T-5
	taskMust(t, "task", "add", "Blocked", "--repo", repo, "--needs", "T-1")      // T-6
	taskMust(t, "task", "add", "Merged today", "--repo", repo)                   // T-7
	taskMust(t, "task", "add", "Merged long ago", "--repo", repo)                // T-8
	taskMust(t, "task", "add", "Title \x1b[31mred\x1b[0m\nline", "--repo", repo) // T-9
	for _, id := range []string{"T-1", "T-2", "T-3", "T-4", "T-5", "T-6", "T-7", "T-8", "T-9"} {
		taskMust(t, "task", "ready", id)
	}
	taskPutSession(t, db, "s1", "T-1", "%1", model.StateWorking)
	taskPutSession(t, db, "s2", "T-2", "%2", model.StateNeedsDecision)
	complete := func(task, session string) {
		t.Helper()
		if _, _, err := st.CompleteTask(ctx, model.Review{TaskID: task, SessionID: session, Summary: "done", Tests: model.TestsPassed, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	complete("T-3", "s3")
	complete("T-7", "s7")
	complete("T-8", "s8")
	if _, _, err := st.CloseReview(ctx, "R-2", store.ReviewClose{Status: model.ReviewMerged, How: model.ApproveMerge}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CloseReview(ctx, "R-3", store.ReviewClose{Status: model.ReviewMerged, How: model.ApproveMerge}, now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}

	got := taskTodayRows(t)
	if ids := taskIDsOf(got.InProgress); !slices.Equal(ids, []string{"T-1", "T-2", "T-3"}) {
		t.Errorf("in_progress = %v", ids)
	}
	if ids := taskIDsOf(got.UpNext); !slices.Equal(ids, []string{"T-5", "T-9", "T-4"}) {
		t.Errorf("up_next = %v (want priority order, blocked T-6 left out)", ids)
	}
	if ids := taskIDsOf(got.DoneSince); !slices.Equal(ids, []string{"T-7"}) {
		t.Errorf("done_since = %v", ids)
	}

	text := taskMust(t, "task", "today")
	for _, want := range []string{"In progress 3", "Up next 3", "Done since yesterday 1", "Merged today"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\x1b") || strings.Contains(text, "[31m") {
		t.Errorf("text keeps a control sequence from a title:\n%q", text)
	}
	if got := taskTodayRows(t, "--since", "100h"); !slices.Equal(taskIDsOf(got.DoneSince), []string{"T-7", "T-8"}) {
		t.Errorf("done_since --since 100h = %v", taskIDsOf(got.DoneSince))
	}
}
