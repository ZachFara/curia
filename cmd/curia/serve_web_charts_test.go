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
		agents: map[string][]usage.Span{"a1": {{Start: t0, End: t0.Add(3 * time.Minute)}}},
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
	if err := webScreens.byName("charts").tmpl.ExecuteTemplate(&buf, "panel-main", webView{Data: webChartsView{Charts: []webChart{ch}}}); err != nil || !strings.Contains(buf.String(), "Sub-agent tokens") {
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
		{model.PostToolUse, 10, `{"tool_name":"Bash","tool_use_id":"u1"}`},
		{model.Stop, 20, `{}`},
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
	r := f.do(http.MethodGet, "/charts", cookie, nil)
	b := servewebBody(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /charts = %d", r.StatusCode)
	}
	for _, want := range []string{"Cost per task", "Cost per session", "Agent time per task", "Cost per day", task, "api@feat/x", `title="s-cost-1"`, "$12.00", "10m", "<svg"} {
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
	if err := webScreens.byName("charts").tmpl.ExecuteTemplate(&buf, "panel-main", webView{Data: webChartsView{Charts: []webChart{{Title: "Cost per task", Bars: bars}}}}); err != nil {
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
	byTask := servewebBody(t, f.do(http.MethodGet, "/charts", cookie, nil))
	bySess := servewebBody(t, f.do(http.MethodGet, "/charts?by=session", cookie, nil))
	for _, want := range []string{"Cost per day", "last 14 days", `href="/charts?by=session"`, task, `class="k1"`, "$12.00"} {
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
	st, err := webCostStack(ctx, f.st, serveT0, "session")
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
}

func TestChartsUsageRedirects(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	r := f.do(http.MethodGet, "/usage", cookie, nil)
	if r.StatusCode != http.StatusFound || r.Header.Get("Location") != "/charts" {
		t.Errorf("GET /usage = %d, Location %q; want 302 to /charts", r.StatusCode, r.Header.Get("Location"))
	}
}
