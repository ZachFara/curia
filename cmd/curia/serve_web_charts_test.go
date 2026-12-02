package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

func TestWebSplitChart(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	it := activityItem{
		s: model.Session{ID: "sess-aaaa-1"}, agent: 10 * time.Minute,
		agents: map[string]usage.ActivityTime{"a1": {Spans: []usage.Span{{Start: t0, End: t0.Add(3 * time.Minute)}}}},
	}
	ch := webSplitChart([]activityItem{it, {s: model.Session{ID: "idle"}}},
		map[string][]model.Subagent{"sess-aaaa-1": {{SubagentStats: model.SubagentStats{TokensIn: 1500, TokensOut: 500}}}},
		map[string]float64{"sess-aaaa-1": 2.5})
	if len(ch.Split) != 1 {
		t.Fatalf("rows = %d, want 1 (the idle free session is skipped)", len(ch.Split))
	}
	r := ch.Split[0]
	if r.N != 1 || r.Subs != usage.ActivityDuration(3*time.Minute) || r.Outer != usage.ActivityDuration(10*time.Minute) || r.Tokens != usage.TokensCell(2000, true) {
		t.Errorf("row = %+v", r)
	}
	var buf bytes.Buffer
	if err := webScreens.byName("charts").tmpl().ExecuteTemplate(&buf, "tab-money", chartTabView{Data: moneyView{Charts: []webChart{ch}}}); err != nil || !strings.Contains(buf.String(), "Sub-agent tokens") {
		t.Errorf("render: %v %s", err, buf.String())
	}
}

// chartsSeed is one ended session on a task: a $12 cost (a $10 sample, then
// $12 a minute ago) and ten minutes of agent time.
func chartsSeed(t *testing.T, st *store.Store) (task, sid string) {
	t.Helper()
	ctx := context.Background()
	tk, err := st.CreateTask(ctx, model.Task{Title: "Charts task", Repo: "/r/api", Status: model.TaskReady, CreatedAt: serveT0.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	sid = "s-cost-1"
	if err := st.UpsertSession(ctx, model.Session{
		ID: sid, Agent: "claude", State: model.StateEnded, Repo: "/r/api", Branch: "feat/x", TaskID: tk.ID,
		StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ago  time.Duration
		cost float64
	}{{20 * time.Minute, 10}, {time.Minute, 12}} {
		at, cost := serveT0.Add(-c.ago), c.cost
		if _, err := st.Ingest(ctx, store.Reading{SessionID: sid, At: at, CostUSD: &cost}, at); err != nil {
			t.Fatal(err)
		}
	}
	base := serveT0.Add(-time.Hour)
	for _, e := range []struct {
		k   model.EventKind
		sec int
		raw string
	}{
		{model.UserPromptSubmit, 0, `{"prompt":"go"}`},
		{model.PreToolUse, 10, `{"tool_name":"Bash","tool_use_id":"u1","tool_input":{"command":"go test ./..."}}`},
		{model.PostToolUse, 610, `{"tool_name":"Bash","tool_use_id":"u1"}`},
		{model.SessionEnd, 620, `{}`},
	} {
		if err := st.AppendEvent(ctx, model.Event{Kind: e.k, SessionID: sid, At: base.Add(time.Duration(e.sec) * time.Second)}, []byte(e.raw)); err != nil {
			t.Fatal(err)
		}
	}
	return tk.ID, sid
}

func TestChartsShowEachLabelAndValue(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	task, _ := chartsSeed(t, f.st)
	cookie := f.login(f.device("phone"))
	b := webGetReady(t, f, cookie, "/charts")
	for _, want := range []string{"Cost per ticket", "Cost per session", "Agent time per ticket", "Cost per day", task, "api@feat/x", `title="s-cost-1"`, "$12.00", "10m", "<svg"} {
		if !strings.Contains(b, want) {
			t.Errorf("/charts lacks %q", want)
		}
	}
}

func TestChartsEscapeHostileLabels(t *testing.T) {
	// Labels are agent-written text: the page shows them escaped and cleaned.
	hostile := []string{"<script>alert(1)</script>", "red\x1b[31mtext\x07", "bidi \u202eevil\u202c"}
	bars := webBarsOf(hostile, []float64{3, 2, 1}, func(float64) string { return "$1.00" })
	var buf bytes.Buffer
	if err := webScreens.byName("charts").tmpl().ExecuteTemplate(&buf, "tab-money", chartTabView{Data: moneyView{Charts: []webChart{{Title: "Cost per task", Bars: bars}}}}); err != nil {
		t.Fatal(err)
	}
	b := buf.String()
	servewebCheckClean(t, "charts panel", b)
	if !strings.Contains(b, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("hostile label not escaped:\n%s", b)
	}
}

func TestChartsNoTaskBucketReadsNoTask(t *testing.T) {
	if got := webTaskName("-"); got != "No task" {
		t.Errorf("webTaskName(\"-\") = %q, want No task", got)
	}
	if got := webTaskName(""); got != "No task" {
		t.Errorf("webTaskName(\"\") = %q, want No task", got)
	}
}

func TestChartsCostPerDayBySwitch(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	task, sid := chartsSeed(t, f.st)
	cookie := f.login(f.device("phone"))
	byTask := webGetReady(t, f, cookie, "/charts")
	bySess := webGetReady(t, f, cookie, "/charts?by=session")
	for _, want := range []string{"Cost per day", "last 14 days", `href="/charts?tab=money&amp;window=7d&amp;by=session"`, task, `class="k1"`, "$12.00"} {
		if !strings.Contains(byTask, want) {
			t.Errorf("/charts lacks %q", want)
		}
	}
	if !strings.Contains(bySess, sid) || !strings.Contains(bySess, `data-panel="charts/main?by=session"`) {
		t.Errorf("/charts?by=session lacks the session or its panel query")
	}
}

func TestWebCostStackTopFivePlusOther(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	ctx := context.Background()
	for i := 1; i <= 7; i++ {
		sid := fmt.Sprintf("s-top-%d", i)
		if err := f.st.UpsertSession(ctx, model.Session{ID: sid, Agent: "claude", State: model.StateEnded, Repo: "/r/api", Branch: "b", StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0.Add(-time.Minute)}); err != nil {
			t.Fatal(err)
		}
		cost := float64(i)
		if _, err := f.st.Ingest(ctx, store.Reading{SessionID: sid, At: serveT0.Add(-time.Minute), CostUSD: &cost}, serveT0.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	st, err := webCostStack(ctx, f.st, chartFilter{Now: serveT0}, "session")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Legend) != 6 || st.Legend[5].Class != "other" || st.Legend[5].Label != "Other" {
		t.Fatalf("legend = %+v; want five sessions and Other", st.Legend)
	}
	if len(st.Cols) != stackDays {
		t.Fatalf("%d columns; want %d", len(st.Cols), stackDays)
	}
	last := st.Cols[len(st.Cols)-1]
	if last.Total != "$28.00" {
		t.Errorf("today's total = %q; want $28.00", last.Total)
	}
	// Sessions 1 and 2 (3 of 28) are "other": 3/28 of the column is 11 units.
	if got := last.Rects[len(last.Rects)-1]; got.Class != "other" || got.H != 11 {
		t.Errorf("other segment = %+v; want class other, 11 units", got)
	}
	// The filter counts only its sessions: another project has no cost.
	if web, err := webCostStack(ctx, f.st, chartFilter{Now: serveT0, Project: "/r/web"}, "session"); err != nil || len(web.Legend) != 0 || web.Cols[len(web.Cols)-1].Total != "$0.00" {
		t.Errorf("filtered stack = %+v, %v; want no cost", web.Legend, err)
	}
}

func TestWebModelBars(t *testing.T) {
	now := serveT0
	sessions := []model.Session{{ID: "a", Model: "claude-opus-5-5"}, {ID: "b", Model: "claude-sonnet-5-5"}}
	subs := map[string][]model.Subagent{"a": {
		{StartedAt: now.Add(-time.Hour), SubagentStats: model.SubagentStats{Model: "claude-haiku-4-5", TokensIn: 1500, TokensOut: 500}},
		{StartedAt: now.Add(-48 * time.Hour), SubagentStats: model.SubagentStats{Model: "claude-haiku-4-5", TokensIn: 9000}},
	}}
	ch := webModelBars([]usage.HistRow{{Key: "a", Value: 10}, {Key: "b", Value: 3}}, sessions, subs, now.Add(-24*time.Hour))
	if len(ch.Bars) != 3 {
		t.Fatalf("bars = %+v", ch.Bars)
	}
	for i, want := range []string{"Opus 5.5", "Sonnet 5.5", "Haiku 4.5"} {
		if ch.Bars[i].Label != want {
			t.Errorf("bar %d = %q, want %q", i, ch.Bars[i].Label, want)
		}
	}
	if ch.Bars[0].Value != "$10.00" || ch.Bars[2].Value != "not priced" || !strings.Contains(ch.Bars[2].Note, "2.0k tok") {
		t.Errorf("bars = %+v", ch.Bars)
	}
}

func TestChartsUsageRedirects(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	r := f.do(http.MethodGet, "/usage", cookie, nil)
	if r.StatusCode != http.StatusFound || r.Header.Get("Location") != "/charts" {
		t.Errorf("GET /usage = %d, Location %q; want 302 to /charts", r.StatusCode, r.Header.Get("Location"))
	}
}

func TestSessionLabelAtSeparatesSameName(t *testing.T) {
	a := model.Session{ID: "aaaaaaaa", Repo: "/x/curia", Branch: "main", StartedAt: serveT0}
	b := a
	b.StartedAt = serveT0.Add(26 * time.Hour)
	if sessionLabelAt(a) == sessionLabelAt(b) {
		t.Errorf("same label %q", sessionLabelAt(a))
	}
}

// webGetReady fetches a page that fills in the background (/charts, /prs) until it is no longer a placeholder.
func webGetReady(t *testing.T, f *servewebFix, cookie, p string) string {
	t.Helper()
	for range 250 {
		b := servewebGet(t, f, cookie, p)
		if !strings.Contains(b, "Loading charts") && !strings.Contains(b, "data-reload") {
			return b
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("GET %s still loading", p)
	return ""
}

// A cold /charts answers at once with a placeholder, and the background read fills the next fetch.
func TestChartsColdShowsPlaceholderThenData(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	task, _ := chartsSeed(t, f.st)
	cookie := f.login(f.device("phone"))
	if b := servewebGet(t, f, cookie, "/charts"); !strings.Contains(b, "Loading charts") || strings.Contains(b, "Cost per task") {
		t.Errorf("cold /charts is not the placeholder: %s", b)
	}
	if b := webGetReady(t, f, cookie, "/charts"); !strings.Contains(b, task) || !strings.Contains(b, "Updated ") {
		t.Errorf("filled /charts lacks the task or the age line: %s", b)
	}
}
