package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/usage"
)

func TestOverviewFinding(t *testing.T) {
	for _, c := range []struct {
		needs   []servewebNeed
		working int
		want    string
	}{
		{nil, 5, "Nothing needs you · 5 agents working · longest turn 17m · $104.00 today"},
		{nil, 0, "Nothing needs you · $104.00 today"},
		{[]servewebNeed{{Kind: "decision", Age: "12m"}, {Kind: "decision", Age: "3m"}}, 0, "2 decisions waiting · oldest 12m · $104.00 today"},
		{[]servewebNeed{{Kind: "review", Age: "1h"}, {Kind: "decision", Age: "2h"}}, 1, "1 decision and 1 review waiting · oldest 1h · 1 agent working · longest turn 17m · $104.00 today"},
	} {
		if got := overviewFinding(c.needs, c.working, 17*time.Minute, "$104.00"); got != c.want {
			t.Errorf("finding = %q, want %q", got, c.want)
		}
	}
	// The sidebar's spend line already ends in "today" (owner saw "$191 today today").
	if got := overviewFinding(nil, 0, 0, "$191 today"); got != "Nothing needs you · $191 today" {
		t.Errorf("finding = %q", got)
	}
}

func TestOverviewCells(t *testing.T) {
	now := serveT0
	spans := []usage.Span{
		{Start: now.Add(-30 * time.Minute), End: now.Add(-20 * time.Minute), Class: usage.ClassOther},
		{Start: now.Add(-10 * time.Minute), End: now, Class: usage.ClassWaitingMe},
	}
	t.Setenv("HOME", t.TempDir())
	cells := overviewCells(spans, now.Add(-45*time.Minute), now, loadView("", config.Activity{}))
	if len(cells) != 60 {
		t.Fatalf("%d cells, want 60", len(cells))
	}
	for i, want := range map[int]string{0: "none", 13: "none", 20: "k-idle", 35: "k-cmd", 45: "k-idle", 55: "k-waiting", 59: "k-waiting"} {
		if cells[i].Class != want {
			t.Errorf("cell %d = %q, want %q", i, cells[i].Class, want)
		}
	}
}

func TestServewebOverviewPage(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	page := servewebGet(t, f, cookie, "/sessions")
	if !strings.Contains(page, "Nothing needs you") || !strings.Contains(page, "No live agents.") || strings.Contains(page, "Open the oldest") {
		t.Error("empty Overview should say nothing needs you and offer no primary action")
	}
	servewebSeedSession(t, f, model.Session{ID: "slive", State: model.StateWorking, Repo: "/r/api", SeenAt: serveT0, StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0, LastUpdate: "running tests"})
	for _, e := range []struct {
		k model.EventKind
		m int
		p string
	}{
		{model.UserPromptSubmit, -40, `{}`},
		{model.PreToolUse, -39, `{"tool_name":"Bash","tool_input":{"command":"./run-it.sh"}}`},
		{model.PostToolUse, -30, `{}`},
		{model.Stop, -30, `{}`},
		{model.UserPromptSubmit, -10, `{}`},
	} {
		if err := f.st.AppendEvent(context.Background(), model.Event{Kind: e.k, SessionID: "slive", At: serveT0.Add(time.Duration(e.m) * time.Minute)}, []byte(e.p)); err != nil {
			t.Fatal(err)
		}
	}
	page = servewebGet(t, f, cookie, "/sessions")
	for _, want := range []string{`<i class="c k-cmd">`, `<i class="c k-idle">`, `<i class="c k-working">`} {
		if !strings.Contains(page, want) {
			t.Errorf("floor lacks a %s cell", want)
		}
	}
	if n := strings.Count(page, `<i class="c `); n != 60 {
		t.Errorf("floor has %d minute cells, want 60", n)
	}
	if !strings.Contains(page, "running tests") || !strings.Contains(page, "1 agent working") {
		t.Error("floor lacks the live line or the finding lacks the working count")
	}
}
