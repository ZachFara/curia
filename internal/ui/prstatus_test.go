package ui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

func prModel(t *testing.T, fetch PRFetch) Model {
	t.Helper()
	s := threeSessions()
	s[0].TaskID = "T-42"
	s[1].Cwd = "/wt/T-42/sub" // no CURIA_TASK_ID, but inside the task's worktree
	src := &fakeSource{sessions: s, tasks: map[string]model.Task{"T-42": {ID: "T-42", Title: "auth refactor", Worktree: "/wt/T-42"}}}
	m := New(src, &tmux.Fake{}, config.Default(), func() time.Time { return testNow }, ModePopup)
	if fetch != nil {
		m = m.WithPRStatus(fetch)
	}
	mm, _ := refresh(t, m).Update(tea.WindowSizeMsg{Width: 200, Height: 20})
	out, ok := mm.(Model)
	if !ok {
		t.Fatalf("model is %T", mm)
	}
	return out
}

func TestRowsShowTaskIDAndPRAfterItArrives(t *testing.T) {
	m := prModel(t, func(context.Context, string, string) string { return "" })
	view := m.View()
	if r := rowOf(t, view, "claude-opus-5-5"); !strings.Contains(r, "T-42") || strings.Contains(r, "#7") {
		t.Errorf("before the PR arrives: row = %q, want the task id and no PR", r)
	}
	// A session in a task's worktree without CURIA_TASK_ID still gets the task's id.
	if r := rowOf(t, view, "claude-sonnet-4-5"); !strings.Contains(r, "T-42") {
		t.Errorf("worktree join: row = %q, want T-42", r)
	}
	mm, _ := m.Update(prMsg{key: prKey("curia", "main"), text: "#7 checks failing", at: testNow})
	if r := rowOf(t, mm.View(), "claude-opus-5-5"); !strings.Contains(r, "#7 checks failing") {
		t.Errorf("after the PR arrives: row = %q", r)
	}
}

func TestPRFetchRunsInTheBackgroundAndOncePerBranch(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	m := prModel(t, func(_ context.Context, repo, branch string) string {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, repo+"@"+branch)
		return "#9 open"
	})
	m.prBusy = nil // the first refresh in prModel started reads whose results nobody fed back
	_, cmd := m.Update(refreshMsg{sessions: m.sessions, chain: m.chain})
	var got []prMsg
	var collect func(tea.Cmd)
	collect = func(c tea.Cmd) {
		switch v := c().(type) {
		case tea.BatchMsg:
			for _, c := range v {
				collect(c)
			}
		case prMsg:
			got = append(got, v)
		}
	}
	collect(cmd)
	if len(got) != 2 || len(asked) != 2 { // sessions a and b have a repo and branch; c has no branch
		t.Fatalf("fetched %v, messages %v; want 2 each", asked, got)
	}
}

func TestReviewViewShowsPRLineOnlyAfterItArrives(t *testing.T) {
	src := &fakeReviews{}
	src.set(rvDetail(1))
	r := openReview(t, src, ReviewOptions{PR: func(context.Context, string, string) string { return "" }})
	r.wantNotIn("#12 open")
	r.feed(reviewPRMsg{taskID: "T-41", text: "#12 open"})
	r.wantIn("#12 open")
}
