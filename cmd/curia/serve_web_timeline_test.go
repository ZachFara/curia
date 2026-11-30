package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// servewebLanesSeed makes T-1 running (a live session: working, then waiting on me
// 25 minutes, with a ticket asked and answered and a review opened), T-2
// blocked by T-1, and a session with no task. Its titles are hostile.
func servewebLanesSeed(t *testing.T, f *servewebFix) {
	t.Helper()
	ctx := context.Background()
	at := func(m int) time.Time { return serveT0.Add(time.Duration(m) * time.Minute) }
	if _, err := f.st.CreateTask(ctx, model.Task{Title: `<script>alert(1)</script>`, Repo: "/r/api", Status: model.TaskReady, CreatedAt: at(-200)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateTask(ctx, model.Task{Title: `blockedtitle<img src=x>`, Repo: "/r/api", Status: model.TaskReady, Needs: []string{"T-1"}, CreatedAt: at(-200)}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []model.Session{
		{ID: "s1", Repo: "/r/api", Branch: "feat/x", TaskID: "T-1", State: model.StateEnded},
		{ID: "s2", Repo: "/r/api", TaskID: "T-1", State: model.StateEnded},
		{ID: "loose<b>", Repo: "/r/api", State: model.StateEnded},
	} {
		if err := f.st.UpsertSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	ev := func(sid string, k model.EventKind, m int, raw string) {
		if err := f.st.AppendEvent(ctx, model.Event{Kind: k, SessionID: sid, At: at(m)}, []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	bash := `{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}`
	ev("s1", model.UserPromptSubmit, -60, `{}`)
	ev("s1", model.PreToolUse, -59, bash)
	ev("s1", model.PostToolUse, -50, `{}`)
	ev("s1", model.Stop, -50, `{}`)
	ev("s1", model.UserPromptSubmit, -25, `{}`)
	ev("s1", model.SessionEnd, -20, `{}`)
	ev("s2", model.UserPromptSubmit, -10, `{}`)
	ev("s2", model.SessionEnd, -5, `{}`)
	ev("loose<b>", model.UserPromptSubmit, -30, `{}`)
	ev("loose<b>", model.SessionEnd, -20, `{}`)
	d := model.Decision{
		SessionID: "s1", TaskID: "T-1", Repo: "/r/api", Question: "q one", Options: []model.Option{{Key: "A", Label: "a"}, {Key: "B", Label: "b"}},
		Recommendation: "B", Rationale: "r", Reversibility: model.ReversCheap, Mode: model.ModeBlocking, Scope: model.ScopeRepo, CreatedAt: at(-40), ArgsHash: "q1",
	}
	made, _, err := f.st.CreateDecision(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.st.AnswerDecision(ctx, made.ID, model.Answer{Key: "A", Via: model.AnsweredCLI}, at(-35)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.st.CompleteTask(ctx, model.Review{TaskID: "T-1", SessionID: "s1", Summary: "done", Tests: model.TestsNotRun, Status: model.ReviewPending, CreatedAt: at(-30)}); err != nil {
		t.Fatal(err)
	}
}

func TestServewebTimelineLanes(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	servewebLanesSeed(t, f)
	cookie := f.login(f.device("phone"))
	page := servewebGet(t, f, cookie, "/timeline")
	if n := strings.Count(page, `<svg`); n != 1 {
		t.Fatalf("%d svg drawings, want 1", n)
	}
	for _, c := range []string{"bar working", "bar waiting", "bar idle", "mark ticket", "mark answer", "mark review", "now"} {
		if !strings.Contains(page, `class="`+c+`"`) {
			t.Errorf("no element with class %q", c)
		}
	}
	// The table fallback: T-1 waited 25 minutes (turn end to prompt), within the idle cap; the gap between its sessions is idle.
	_, row, _ := strings.Cut(page, "<td>T-1")
	row, _, _ = strings.Cut(row, "</tr>")
	if !strings.Contains(row, "25m") || !strings.Contains(row, `<td class="n">1</td><td class="n">1</td><td class="n">1</td>`) {
		t.Errorf("T-1 row = %s", row)
	}
	// Groups, in order: T-1 has a pending review, T-2 is blocked, the loose session has no task.
	order := []string{"Review", "Blocked", "Sessions without a task"}
	last := -1
	for _, g := range order {
		i := strings.Index(page, ">"+g+"</text>")
		if i <= last {
			t.Errorf("group %q at %d, after %d", g, i, last)
		}
		last = i
	}
	if i, j := strings.Index(page, ">Blocked</text>"), strings.Index(page, "blockedtitle"); j < i {
		t.Error("the blocked task is not under the Blocked group")
	}
	// The event table is still there.
	if !strings.Contains(page, "session_start") && !strings.Contains(page, "review_opened") {
		t.Error("the event table is gone")
	}
}

func TestServewebTimelineHostileTextIsEscaped(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	servewebLanesSeed(t, f)
	cookie := f.login(f.device("phone"))
	page := servewebGet(t, f, cookie, "/timeline")
	for _, bad := range []string{"<script>alert", "<img src=x>", "loose<b>"} {
		if strings.Contains(page, bad) {
			t.Errorf("page holds %q unescaped", bad)
		}
	}
}

func TestServewebTimelineWindowLinks(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	servewebLanesSeed(t, f)
	old := model.Decision{
		SessionID: "s1", TaskID: "T-1", Repo: "/r/api", Question: "old", Options: []model.Option{{Key: "A", Label: "a"}, {Key: "B", Label: "b"}},
		Recommendation: "B", Rationale: "r", Reversibility: model.ReversCheap, Mode: model.ModeBlocking, Scope: model.ScopeRepo, CreatedAt: serveT0.Add(-10 * time.Hour), ArgsHash: "old",
	}
	if _, _, err := f.st.CreateDecision(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	def := servewebGet(t, f, cookie, "/timeline")
	day := servewebGet(t, f, cookie, "/timeline?since=24h")
	for page, links := range map[string][]string{def: {"24h", "7d"}, day: {"6h", "7d"}} {
		for _, l := range links {
			if !strings.Contains(page, `href="/timeline?since=`+l+`"`) {
				t.Errorf("no link to %s", l)
			}
		}
	}
	week := servewebGet(t, f, cookie, "/timeline?since=7d")
	bad := servewebGet(t, f, cookie, "/timeline?since=1y")
	marks := func(s string) int { return strings.Count(s, `class="mark ticket"`) }
	if marks(def) != 1 || marks(day) != 2 || marks(week) != 2 || marks(bad) != 1 {
		t.Errorf("ticket marks 6h=%d 24h=%d 7d=%d bad=%d, want 1 2 2 1", marks(def), marks(day), marks(week), marks(bad))
	}
}

// Sessions without a task are labeled repo@branch and sorted by repo, then
// branch; the session id is only a tooltip.
func TestServewebTimelineSessionLanesByRepoBranch(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	ctx := context.Background()
	at := func(m int) time.Time { return serveT0.Add(time.Duration(m) * time.Minute) }
	for _, s := range []model.Session{
		{ID: "a1", Repo: "/r/web", Branch: "main", State: model.StateEnded},
		{ID: "a2", Repo: "/r/api", Branch: "main", State: model.StateEnded},
		{ID: "a3", Repo: "/r/api", Branch: "dev", State: model.StateEnded},
	} {
		if err := f.st.UpsertSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if err := f.st.AppendEvent(ctx, model.Event{Kind: model.UserPromptSubmit, SessionID: s.ID, At: at(-30)}, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		if err := f.st.AppendEvent(ctx, model.Event{Kind: model.SessionEnd, SessionID: s.ID, At: at(-20)}, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	cookie := f.login(f.device("phone"))
	page := servewebGet(t, f, cookie, "/timeline")
	labels := []string{">api@dev<", ">api@main<", ">web@main<"}
	last := -1
	for _, l := range labels {
		i := strings.Index(page, l)
		if i <= last {
			t.Errorf("lane %s at %d, after %d", l, i, last)
		}
		last = i
	}
	if !strings.Contains(page, "<title>a1</title>") {
		t.Error("the session id is not the lane tooltip")
	}
}

// The legend has a swatch for every color and shape the drawing uses.
func TestServewebTimelineLegendSwatches(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	servewebLanesSeed(t, f)
	cookie := f.login(f.device("phone"))
	page := servewebGet(t, f, cookie, "/timeline")
	for _, c := range []string{"working", "waiting", "idle", "ticket", "answer", "review", "now"} {
		if !strings.Contains(page, `class="sw `+c+`"`) {
			t.Errorf("no legend swatch for %q", c)
		}
	}
	for _, name := range []string{"working on it", "waiting on you", "idle", "ticket raised", "answered", "review opened"} {
		if !strings.Contains(page, name) {
			t.Errorf("legend does not name %q", name)
		}
	}
}

// TestSessionLabelWithoutRepo: a session with no repository is named by its short id, not ".".
func TestSessionLabelWithoutRepo(t *testing.T) {
	if got := sessionLabel(model.Session{ID: "abcdef123456"}); got != "abcdef12" {
		t.Errorf("label = %q, want abcdef12", got)
	}
}
