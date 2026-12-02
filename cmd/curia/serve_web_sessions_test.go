package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
)

func servewebSeedSession(t *testing.T, f *servewebFix, s model.Session, subs ...string) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.UpsertSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	for _, d := range subs {
		err := f.st.UpdateSessionTx(ctx, s.ID, func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
			return cur, tx.OpenSubagent(ctx, s.ID, "k-"+d, "Explore", d, serveT0.Add(-time.Minute))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestServewebSessionsScreen(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	mk := func(id string, st model.State, ago time.Duration) model.Session {
		return model.Session{
			ID: id, State: st, Repo: "/r/api", Branch: "main", Model: "opus", ContextUsed: 50, ContextMax: 100,
			SeenAt: serveT0, StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0.Add(-ago),
		}
	}
	servewebSeedSession(t, f, mk("sold", model.StateIdle, 3*time.Hour))
	servewebSeedSession(t, f, mk("snew", model.StateWorking, time.Minute), "<b>probe</b>")
	servewebSeedSession(t, f, mk("sneed", model.StateNeedsDecision, 5*time.Hour))
	bad := mk("sbad", model.StateIdle, 2*time.Hour)
	bad.Branch = "<script>alert(1)</script>"
	servewebSeedSession(t, f, bad)

	page := servewebGet(t, f, cookie, "/sessions")
	pos := func(id string) int { return strings.Index(page, `id="s-`+id+`"`) }
	if pos("sneed") < 0 || pos("sneed") > pos("snew") || pos("snew") > pos("sbad") || pos("sbad") > pos("sold") {
		t.Errorf("order wrong: needs %d, new %d, bad %d, old %d", pos("sneed"), pos("snew"), pos("sbad"), pos("sold"))
	}
	for _, want := range []string{"needs decision", "◆", "◐", "api@main", "opus", "50%", "1m", `<span>Needs you</span><b><a href="/inbox">1</a></b>`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if n := strings.Count(page, "<details>"); n != 1 || !strings.Contains(page, "&lt;b&gt;probe&lt;/b&gt;") {
		t.Errorf("want one collapsed <details> with escaped sub-agent text, got %d", n)
	}
	if strings.Contains(page, "<script>alert") || strings.Contains(page, "<b>probe") {
		t.Error("unescaped agent text in the page")
	}
	if strings.Contains(page, "<form") {
		t.Error("the sessions screen has a write form")
	}
}

func TestServewebTodayScreen(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	ctx := context.Background()
	tk, err := f.st.CreateTask(ctx, model.Task{Title: "<i>run me</i>", Repo: "/r/api", Status: model.TaskReady, CreatedAt: serveT0.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	servewebSeedSession(t, f, model.Session{ID: "slive", State: model.StateWorking, TaskID: tk.ID, UpdatedAt: serveT0, StartedAt: serveT0})
	if _, err = f.st.CreateTask(ctx, model.Task{Title: "next one", Repo: "/r/api", Status: model.TaskReady, CreatedAt: serveT0.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	page := servewebGet(t, f, cookie, "/")
	for _, want := range []string{`<h2>In progress</h2><span class="count">1</span>`, `<h2>Up next</h2><span class="count">1</span>`, `<h2>Done since yesterday</h2><span class="count">0</span>`, "next one", "&lt;i&gt;run me&lt;/i&gt;", `href="/sessions#s-slive"`} {
		if !strings.Contains(page, want) {
			t.Errorf("today lacks %q", want)
		}
	}
	if strings.Contains(page, "<i>run me") || strings.Contains(page, "<form") {
		t.Error("unescaped text or a write form on Today")
	}
	if b := servewebGet(t, f, cookie, "/board"); !strings.Contains(b, "Ready") {
		t.Error("/board is not the board")
	}
}

func TestServewebSessionsSortAndColumns(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	mk := func(id string, cost float64, cwd string) model.Session {
		return model.Session{
			ID: id, State: model.StateIdle, Repo: "/r/api", Branch: "main", Cwd: cwd, Model: "opus",
			CostUSD: cost, CostKnown: true, TmuxSession: "work", TmuxWindow: "2",
			SeenAt: serveT0, StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0.Add(-time.Minute),
		}
	}
	home, _ := os.UserHomeDir()
	servewebSeedSession(t, f, mk("ca", 5, "/r/api/internal/x"))
	servewebSeedSession(t, f, mk("cb", 1, home+"/scratch"))
	ctx := context.Background()
	for id, usd := range map[string]float64{"ca": 5, "cb": 1} {
		if _, err := f.st.Ingest(ctx, store.Reading{SessionID: id, CostUSD: &usd}, serveT0); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.st.CreateDecision(ctx, model.Decision{
		SessionID: "ca", Repo: "/r/api", Question: "q?", Options: []model.Option{{Key: "A", Label: "a"}},
		Recommendation: "A", Reversibility: model.ReversCostly, Mode: model.ModeBlocking, Scope: model.ScopeRepo,
		Status: model.StatusOpen, ArgsHash: "h1", Delivery: model.DeliveryNone, CreatedAt: serveT0,
	}); err != nil {
		t.Fatal(err)
	}

	pos := func(page, id string) int { return strings.Index(page, `id="s-`+id+`"`) }
	desc := servewebGet(t, f, cookie, "/sessions?sort=cost&dir=desc")
	if pos(desc, "ca") < 0 || pos(desc, "ca") > pos(desc, "cb") {
		t.Errorf("cost desc: ca should come before cb")
	}
	asc := servewebGet(t, f, cookie, "/sessions?sort=cost&dir=asc")
	if pos(asc, "cb") > pos(asc, "ca") {
		t.Errorf("cost asc: cb should come before ca")
	}
	if !strings.Contains(asc, `href="/sessions?sort=cost&amp;dir=desc"`) {
		t.Error("the active header does not link to the opposite direction")
	}
	for _, want := range []string{`href="/code/ca"`, `href="/sessions?sort=repo&amp;dir=asc"`, "Decisions", "Sub-agents", "work:2", "~"} {
		if !strings.Contains(desc, want) && !strings.Contains(asc, want) {
			t.Errorf("sessions page lacks %q", want)
		}
	}
	if !strings.Contains(desc, "internal/x") {
		t.Error("the directory is not shown relative to the repository")
	}
	if got := servewebGet(t, f, cookie, "/sessions?sort=bogus"); pos(got, "ca") > pos(got, "cb") {
		t.Error("an unknown sort key should keep the default order")
	}
}

// TestServewebDirAtRepoRoot: a session at its repository's root shows the path, not ".".
func TestServewebDirAtRepoRoot(t *testing.T) {
	if got := servewebDir(model.Session{Repo: "/r/api", Cwd: "/r/api"}); got != "/r/api" {
		t.Errorf("at the root = %q, want /r/api", got)
	}
	if got := servewebDir(model.Session{Repo: "/r/api", Cwd: "/r/api/cmd"}); got != "cmd" {
		t.Errorf("below the root = %q, want cmd", got)
	}
}

// A stopped sub-agent's model, tokens, tool calls and outcome show on /sessions and /session/{id}, escaped.
func TestServewebSubagentDetails(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	s := model.Session{ID: "sx", State: model.StateWorking, Repo: "/r/api", SeenAt: serveT0, StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0}
	servewebSeedSession(t, f, s, "probe")
	ctx := context.Background()
	err := f.st.UpdateSessionTx(ctx, "sx", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
		st := model.SubagentStats{Model: "claude-<i>x</i>", LastTool: "Grep", TokensIn: 12000, TokensOut: 300, ToolCalls: 4, Failed: true}
		return cur, tx.CloseSubagent(ctx, "sx", "k-probe", "Explore", st, serveT0)
	})
	if err != nil {
		t.Fatal(err)
	}
	page := servewebGet(t, f, cookie, "/sessions")
	for _, want := range []string{`<table class="subs">`, `data-s="failed"`, "<td>Explore</td><td>probe</td>", `<td class="n">12k tok</td><td class="n">300 tok</td><td class="n">4</td><td>Grep</td>`} {
		if !strings.Contains(page, want) {
			t.Errorf("/sessions lacks %q", want)
		}
	}
	for _, path := range []string{"/session/sx"} {
		page := servewebGet(t, f, cookie, path)
		for _, want := range []string{"claude-&lt;i&gt;x&lt;/i&gt;", "12k tok in, 300 tok out", "4 tool calls, last Grep", "failed: last tool call errored", "started "} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
		if strings.Contains(page, "<i>x") {
			t.Errorf("%s: unescaped model", path)
		}
	}
}

// MIT-451/454/461/462/398: rows link to Code, ended sessions fold away, waiting
// sessions show their wait, context warns in words, and the new columns show.
func TestServewebSessionsRound4(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	mk := func(id string, st model.State, ago time.Duration, used int) model.Session {
		return model.Session{
			ID: id, State: st, Repo: "/r/api", Branch: "main", Model: "opus", ContextUsed: used, ContextMax: 100,
			SeenAt: serveT0, StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0.Add(-ago),
		}
	}
	servewebSeedSession(t, f, mk("wnew", model.StateWorking, time.Minute, 70))
	servewebSeedSession(t, f, mk("wneed1", model.StateWaiting, 12*time.Minute, 90))
	servewebSeedSession(t, f, mk("wneed2", model.StateNeedsDecision, 30*time.Minute, 10))
	last := mk("wlast", model.StateIdle, 2*time.Minute, 10)
	last.LastUpdate = "<i>Edit</i> main.go"
	servewebSeedSession(t, f, last, "one", "two")
	servewebSeedSession(t, f, mk("zstale", model.StateStale, 5*24*time.Hour, 10))

	page := servewebGet(t, f, cookie, "/sessions")
	pos := func(id string) int { return strings.Index(page, `id="s-`+id+`"`) }
	if pos("wneed2") > pos("wneed1") || pos("wneed1") > pos("wnew") || pos("wnew") > pos("wlast") || pos("wlast") > pos("zstale") {
		t.Errorf("order wrong: %d %d %d %d %d", pos("wneed2"), pos("wneed1"), pos("wnew"), pos("wlast"), pos("zstale"))
	}
	if i := strings.Index(page, "Ended (1)"); i < 0 || i > pos("zstale") || i < pos("wlast") {
		t.Errorf("Ended (1) group missing or misplaced: %d", i)
	}
	for _, want := range []string{`href="/code/wnew"`, "waiting 12m", "waiting 30m", "90% full", "70% high", "Sub-agents", "Last update", "&lt;i&gt;Edit&lt;/i&gt; main.go"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "<i>Edit") {
		t.Error("unescaped last update")
	}
}

func TestServewebModelShort(t *testing.T) {
	for in, want := range map[string]string{
		"claude-opus-5-5":            "opus 5.5",
		"claude-sonnet-4-5-20250929": "sonnet 4.5",
		"claude-haiku-5-5":           "haiku 5.5",
		"opus":                       "opus",
		"gpt-4o":                     "gpt-4o",
		"":                           "",
	} {
		if got := servewebModel(in); got != want {
			t.Errorf("servewebModel(%q) = %q, want %q", in, got, want)
		}
	}
}

// The tmux cell shows the window's index and name from tmux, and keeps the
// stored window id when tmux does not list it (Jump still targets the pane).
func TestServewebTmuxLabel(t *testing.T) {
	s := model.Session{TmuxSession: "curia", TmuxWindow: "@16", Pane: "%7"}
	wins := map[string]tmux.Pane{"@16": {ID: "%7", WindowID: "@16", WindowIndex: 1, WindowName: "cc"}}
	if got := servewebTmux(s, wins); got != "curia:1 cc" {
		t.Errorf("named window = %q, want curia:1 cc", got)
	}
	if got := servewebTmux(s, nil); got != "curia:@16" {
		t.Errorf("no tmux read = %q, want curia:@16", got)
	}
}

func TestServewebSessionsShowTmuxNameAndShortModel(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	f.tm.Panes = []tmux.Pane{{ID: "%7", Session: "curia", WindowID: "@16", WindowIndex: 1, WindowName: "cc"}}
	servewebSeedSession(t, f, model.Session{
		ID: "stm", State: model.StateWorking, Repo: "/r/api", Model: "claude-opus-5-5",
		TmuxSession: "curia", TmuxWindow: "@16", Pane: "%7", UpdatedAt: serveT0, StartedAt: serveT0,
	})
	page := servewebGet(t, f, cookie, "/sessions")
	for _, want := range []string{"curia:1 cc", "opus 5.5"} {
		if !strings.Contains(page, want) {
			t.Errorf("sessions page lacks %q", want)
		}
	}
	if strings.Contains(page, "claude-opus-5-5") || strings.Contains(page, "curia:@16") {
		t.Error("sessions page still shows the raw model id or window id")
	}
}

// MIT-580: an ended app session can be resumed, so the Ended group lists it; an ended terminal
// session stays out.
func TestServewebSessionsListEndedAppSession(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	for _, id := range []string{"appended", "termended"} {
		servewebSeedSession(t, f, model.Session{ID: id, State: model.StateEnded, Repo: "/r/api", UpdatedAt: serveT0, StartedAt: serveT0})
	}
	if err := f.st.SetSessionKind(context.Background(), "appended", model.SessionKindApp); err != nil {
		t.Fatal(err)
	}
	page := servewebGet(t, f, cookie, "/sessions")
	if !strings.Contains(page, `id="s-appended"`) || strings.Contains(page, `id="s-termended"`) || !strings.Contains(page, "Ended (1)") {
		t.Errorf("Ended group wrong:\n%s", page)
	}
}

// MIT-418: live sessions form one group per project, the group holding the most
// urgent session first, then the newest; a column sort drops the headings.
func TestServewebSessionsGroupedByProject(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	mk := func(id, repo, cwd string, st model.State, ago time.Duration) model.Session {
		return model.Session{ID: id, State: st, Repo: repo, Cwd: cwd, SeenAt: serveT0, StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0.Add(-ago)}
	}
	servewebSeedSession(t, f, mk("a1", "/r/web", "", model.StateWorking, time.Minute))
	servewebSeedSession(t, f, mk("a2", "/r/api", "", model.StateWorking, time.Hour))
	servewebSeedSession(t, f, mk("a3", "/r/web", "", model.StateIdle, 2*time.Hour))
	servewebSeedSession(t, f, mk("a4", "", "/x/scratch", model.StateNeedsDecision, 3*time.Hour))
	page := servewebGet(t, f, cookie, "/sessions")
	last := -1
	for _, h := range []string{">scratch <span", "web <span", "api <span"} { // a folder outside a repository shows its name
		i := strings.Index(page, h)
		if i <= last {
			t.Errorf("group %q at %d, want after %d", h, i, last)
		}
		last = i
	}
	if !strings.Contains(page, `<span class="count">2</span></th>`) {
		t.Error("group heading lacks its count")
	}
	if sorted := servewebGet(t, f, cookie, "/sessions?sort=repo&dir=asc"); strings.Contains(sorted, `class="grp"`) {
		t.Error("a sorted table still has group headings")
	}
}

// MIT-566: the Sub-agents column counts the ones running now, not the rows kept.
func TestServewebSubagentsColumnCountsRunning(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	s := model.Session{ID: "sr", State: model.StateWorking, Repo: "/r/api", SeenAt: serveT0, StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0}
	servewebSeedSession(t, f, s, "a", "b", "c")
	ctx := context.Background()
	err := f.st.UpdateSessionTx(ctx, "sr", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
		return cur, tx.CloseSubagent(ctx, "sr", "k-a", "Explore", model.SubagentStats{}, serveT0)
	})
	if err != nil {
		t.Fatal(err)
	}
	page := servewebGet(t, f, cookie, "/sessions")
	if !strings.Contains(page, "2 running · 3 recent sub-agents") {
		t.Errorf("summary wrong; page has %q", page[max(0, strings.Index(page, "<summary>")):][:min(80, len(page))])
	}
}

// A dropped task no longer labels the session that kept its id (T-82, 2026-12-01).
func TestServewebSessionsHideDroppedTask(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	tk, err := f.st.CreateTask(context.Background(), model.Task{Title: "old batch", Repo: "/r/api", Status: model.TaskDropped, CreatedAt: serveT0.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	servewebSeedSession(t, f, model.Session{ID: "s1", State: model.StateIdle, Repo: "/r/api", Branch: "main", TaskID: tk.ID, StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0})
	if b := servewebGet(t, f, cookie, "/sessions"); strings.Contains(b, ">"+tk.ID+"<") {
		t.Errorf("the Overview still shows dropped task %s", tk.ID)
	}
}
