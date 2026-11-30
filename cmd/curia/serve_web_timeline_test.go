package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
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
	if n := strings.Count(page, `<svg class="lanes"`); n != 1 { // the sidebar mark is an svg too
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
		i := strings.Index(page, ">"+g)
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
	for _, g := range []string{">Sessions without a task · api<", ">Sessions without a task · web<"} {
		if !strings.Contains(page, g) {
			t.Errorf("no project group %q", g)
		}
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

// TestSessionLabelNamesTheTmuxWindow: a session is repo@branch and its tmux window, not its id.
func TestSessionLabelNamesTheTmuxWindow(t *testing.T) {
	if got := sessionLabel(model.Session{ID: "abcdef123456", Repo: "/r/api", Branch: "main", TmuxWindow: "web"}); got != "api@main · web" {
		t.Errorf("sessionLabel = %q, want api@main · web", got)
	}
}

// TestSubagentLaneNamesItsDescription: a sub-agent lane is its description, then its type, then its id.
func TestSubagentLaneNamesItsDescription(t *testing.T) {
	s := model.Session{ID: "c2"}
	for _, tc := range []struct{ desc, typ, want string }{
		{"Web A: board", "general-purpose", "Web A: board"},
		{"", "general-purpose", "general-purpose"},
		{"", "", "a1234567"},
	} {
		rows := []model.Subagent{{AgentID: "a1234567ff", AgentType: tc.typ, Description: tc.desc}}
		if got := tlSubLane(s, "a1234567ff", nil, rows).Label; got != tc.want {
			t.Errorf("label with desc %q type %q = %q, want %q", tc.desc, tc.typ, got, tc.want)
		}
	}
}

// TestSessionLabelWithoutRepo: a session with no repository is named by its short id, not ".".
func TestSessionLabelWithoutRepo(t *testing.T) {
	if got := sessionLabel(model.Session{ID: "abcdef123456"}); got != "abcdef12" {
		t.Errorf("label = %q, want abcdef12", got)
	}
}

// A long command, a CI wait and a failure each get their own bar or mark, a
// legend swatch and a column in the lane table.
func TestServewebTimelineCommandCIAndFailed(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	ctx := context.Background()
	at := func(m int) time.Time { return serveT0.Add(time.Duration(m) * time.Minute) }
	if err := f.st.UpsertSession(ctx, model.Session{ID: "c1", Repo: "/r/api", Branch: "main", State: model.StateEnded}); err != nil {
		t.Fatal(err)
	}
	ev := func(k model.EventKind, m int, raw string) {
		if err := f.st.AppendEvent(ctx, model.Event{Kind: k, SessionID: "c1", At: at(m)}, []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	ev(model.UserPromptSubmit, -60, `{}`)
	ev(model.PreToolUse, -59, `{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}`) // 9 minutes: a long command
	ev(model.PostToolUse, -50, `{"tool_response":{"interrupted":true}}`)
	ev(model.PreToolUse, -49, `{"tool_name":"Bash","tool_input":{"command":"gh run watch 1"}}`)
	ev(model.PostToolUse, -38, `{}`)
	ev(model.PreToolUse, -37, `{"tool_name":"Bash","tool_input":{"command":"go test ./x"}}`) // 10 seconds: still working
	ev(model.PostToolUse, -37, `{}`)
	ev(model.SessionEnd, -30, `{}`)
	if err := f.st.AddPermissionEvent(ctx, store.PermissionEvent{SessionID: "c1", Mode: "auto", Tool: "Bash", Summary: "rm -rf", Verdict: "deny", At: at(-35)}); err != nil {
		t.Fatal(err)
	}
	page := servewebGet(t, f, f.login(f.device("phone")), "/timeline")
	for _, c := range []string{"bar cmd", "bar ci", "mark failed"} {
		if !strings.Contains(page, `class="`+c+`"`) {
			t.Errorf("no element with class %q", c)
		}
	}
	if n := strings.Count(page, `class="mark failed"`); n != 2 { // the interrupted call and the denied action
		t.Errorf("%d failed marks, want 2", n)
	}
	for _, c := range []string{"cmd", "ci", "failed"} {
		if !strings.Contains(page, `class="sw `+c+`"`) {
			t.Errorf("no legend swatch for %q", c)
		}
	}
	for _, name := range []string{"running a command", "waiting on CI", "failed"} {
		if !strings.Contains(page, name) {
			t.Errorf("page does not name %q", name)
		}
	}
	_, row, _ := strings.Cut(page, "<td>api@main</td>")
	row, _, _ = strings.Cut(row, "</tr>")
	if !strings.Contains(row, "9m") || !strings.Contains(row, "11m") {
		t.Errorf("lane row = %s, want 9m command and 11m CI", row)
	}
}

// The lanes drawing has a time axis: hourly for 6h, every 4 hours for 24h, daily for 7d.
func TestServewebTimelineAxis(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		span  time.Duration
		n     int
		first string
		last  string
	}{
		{6 * time.Hour, 6, "07:00", "12:00"},
		{24 * time.Hour, 6, "16:00", "12:00"},
		{7 * 24 * time.Hour, 7, "Sun 08", "Sat 14"},
	} {
		got := tlTicks(now, tc.span)
		if len(got) != tc.n || got[0].Label != tc.first || got[len(got)-1].Label != tc.last {
			t.Errorf("%v: ticks = %v, want %d from %s to %s", tc.span, got, tc.n, tc.first, tc.last)
		}
	}
	f := servewebNewFix(t, true, "http")
	servewebLanesSeed(t, f)
	page := servewebGet(t, f, f.login(f.device("phone")), "/timeline")
	if n := strings.Count(page, `class="tick"`); n != 6 {
		t.Errorf("%d tick labels on the 6h page, want 6", n)
	}
}

// TestTimelineAxisAcrossDST: the 7d axis ends and has one tick per day across a 25-hour day.
func TestTimelineAxisAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, loc) // the window starts on 1 November, the 25-hour day
	if got := tlTicks(now, 7*24*time.Hour); len(got) != 7 {
		t.Errorf("ticks = %d, want 7: %+v", len(got), got)
	}
}

// The parent waits on its sub-agent (a task, not working or idle); the
// sub-agent's own command is its lane, linked to its conversation, and the
// parent's working time excludes it.
func TestServewebTimelineSubagentLanes(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	ctx := context.Background()
	at := func(m int) time.Time { return serveT0.Add(time.Duration(m) * time.Minute) }
	if err := f.st.UpsertSession(ctx, model.Session{ID: "c2", Repo: "/r/api", Branch: "main", State: model.StateEnded}); err != nil {
		t.Fatal(err)
	}
	ev := func(k model.EventKind, m int, raw string) {
		if err := f.st.AppendEvent(ctx, model.Event{Kind: k, SessionID: "c2", At: at(m)}, []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	tx := func(f2 func(*store.Tx) error) {
		if err := f.st.UpdateSessionTx(ctx, "c2", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
			return cur, f2(tx)
		}); err != nil {
			t.Fatal(err)
		}
	}
	ev(model.UserPromptSubmit, -60, `{}`)
	ev(model.Stop, -50, `{}`)
	tx(func(tx *store.Tx) error {
		return tx.OpenSubagent(ctx, "c2", "tu1", "general-purpose", "Web A: kanban board", at(-45))
	})
	ev(model.PreToolUse, -44, `{"tool_name":"Bash","agent_id":"a1","tool_input":{"command":"go test ./..."}}`)
	ev(model.PostToolUse, -30, `{"tool_name":"Bash","agent_id":"a1"}`)
	tx(func(tx *store.Tx) error {
		return tx.CloseSubagent(ctx, "c2", "a1", "general-purpose", model.SubagentStats{}, at(-30))
	})
	ev(model.SessionEnd, -10, `{}`)
	page := servewebGet(t, f, f.login(f.device("phone")), "/timeline")
	for _, want := range []string{`href="/code/c2?agent=a1"`, "Web A: kanban board", `class="bar task"`, `class="bar working"`, `class="sw task"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page does not contain %s", want)
		}
	}
	_, row, _ := strings.Cut(page, "<td>api@main</td>")
	row, _, _ = strings.Cut(row, "</tr>")
	if !strings.Contains(row, "10m") || !strings.Contains(row, "15m") {
		t.Errorf("parent row = %s, want 10m working and 15m waiting on a task", row)
	}
}

// A Bash call of 30 seconds or more is a command whatever its class; a short
// one and any other tool stay working until two minutes.
func TestTlClassLongBashIsACommand(t *testing.T) {
	span := func(class string, bash bool, d time.Duration) usage.Span {
		return usage.Span{Start: serveT0, End: serveT0.Add(d), Class: class, Bash: bash}
	}
	for _, c := range []struct {
		s    usage.Span
		want string
	}{
		{span(usage.ClassReading, true, time.Minute), "cmd"},
		{span(usage.ClassThinking, true, 5*time.Minute), "cmd"},
		{span(usage.ClassBuilding, true, 10*time.Second), "working"},
		{span(usage.ClassReading, false, time.Minute), "working"},
		{span(usage.ClassCI, true, time.Hour), "ci"},
		{span(usage.ClassWaitingTask, true, time.Hour), "task"},
		{span(usage.ClassOther, false, 3*time.Minute), "cmd"},
	} {
		if got := tlClass(c.s); got != c.want {
			t.Errorf("%+v = %q, want %q", c.s, got, c.want)
		}
	}
}
