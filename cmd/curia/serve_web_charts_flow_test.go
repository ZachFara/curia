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

func TestFlowTicksOnMidnights(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	f := chartFilter{Window: 7 * 24 * time.Hour, Since: now.Add(-60 * time.Hour), Now: now}
	var labels []string
	for _, tk := range flowTicks(f) {
		labels = append(labels, tk.Label)
	}
	if got := strings.Join(labels, ","); got != "Nov 30,Dec 1" {
		t.Errorf("ticks = %q, want midnights only", got)
	}
}

func TestChartFlowTaskPathSendBackAndPR(t *testing.T) {
	t0 := serveT0.Add(-5 * time.Hour)
	m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	task := model.Task{ID: "T-1", Status: model.TaskDone, LaunchedAt: t0, UpdatedAt: m(60)}
	rs := []model.Review{
		{TaskID: "T-1", Status: model.ReviewChanges, CreatedAt: m(10), ClosedAt: m(20)},
		{TaskID: "T-1", Status: model.ReviewApproved, ApprovedHow: model.ApprovePR, PRURL: "https://x/o/r/pull/7", CreatedAt: m(40), ClosedAt: m(50)},
	}
	ph := []store.PRPhase{{Number: 7, Phase: "checks running", Start: m(50), End: m(55)}, {Number: 7, Phase: "merged", Start: m(55)}, {Number: 8, Phase: "merged", Start: m(1)}}
	_, end, spans, pts := flowTaskPath(task, nil, rs, ph, serveT0)
	var got []string
	for _, s := range spans {
		got = append(got, s.Phase)
	}
	if want := "working review rework review pr:checks running"; strings.Join(got, " ") != want {
		t.Errorf("phases = %v; want %s", got, want)
	}
	var marks []string
	for _, p := range pts {
		marks = append(marks, p.Kind)
	}
	if strings.Join(marks, " ") != "sent approved merged" || !end.Equal(m(60)) {
		t.Errorf("marks = %v, end %v; want sent approved merged ending at 60m", marks, end)
	}
	if s, _, _, _ := flowTaskPath(model.Task{ID: "T-2"}, nil, nil, nil, serveT0); !s.IsZero() {
		t.Error("a task that never ran has a path")
	}
}

func TestChartFlowTurns(t *testing.T) {
	at := func(s int) time.Time { return serveT0.Add(-time.Hour + time.Duration(s)*time.Second) }
	evs := map[string][]usage.ActivityEvent{"s1": {
		{Kind: model.UserPromptSubmit, At: at(0), Prompt: "big refactor"},
		{Kind: model.Stop, At: at(900)},
		{Kind: model.UserPromptSubmit, At: at(1000)},
		{Kind: model.Stop, At: at(1005)},
		{Kind: model.UserPromptSubmit, At: at(2000)},
		{Kind: model.SessionEnd, At: at(2100)}, // open turn dropped
	}}
	f := parseChartFilter(nil, serveT0)
	out := flowTurnsOf(f, map[string]model.Session{"s1": {ID: "s1", Repo: "/r/api", Branch: "feat/x"}}, evs)
	if len(out.Long) != 1 || out.Long[0].Dur != "15m" || out.Long[0].Href != "/code/s1" || out.Long[0].Prompt != "big refactor" {
		t.Errorf("long = %+v; want the 15m turn linked to s1", out.Long)
	}
	if !strings.HasPrefix(out.Summary, "2 turns;") || !out.Bars[6].Long || out.Bars[6].Value != "1" {
		t.Errorf("summary %q bars %+v", out.Summary, out.Bars)
	}
}

func TestChartFlowBandsAndLoad(t *testing.T) {
	f := parseChartFilter(map[string][]string{"window": {"24h"}}, serveT0)
	s0 := serveT0.Add(-90 * time.Minute)
	items := []activityItem{{t: usage.ActivityTime{Spans: []usage.Span{
		{Start: s0, End: s0.Add(30 * time.Minute), Class: usage.ClassCoding},
		{Start: s0.Add(30 * time.Minute), End: s0.Add(40 * time.Minute), Class: usage.ClassWaitingMe},
	}}}}
	b := flowBandsOf(f, items, nil)
	if b.Step != "hour" || !strings.Contains(b.Finding, "25%") {
		t.Errorf("bands step %q finding %q; want hourly and 25%% waiting on me", b.Step, b.Finding)
	}
	var coding bool
	for _, c := range b.Cols {
		coding = coding || strings.Contains(c.Title, "Coding")
	}
	if !coding {
		t.Error("no column names the coding time")
	}
	byID := map[string]model.Session{"s1": {ID: "s1"}}
	smp := []store.ResourceSample{{SessionID: "s1", At: s0.Add(5 * time.Minute), CPU: 150, RSSMB: 2048}}
	l := flowLoadOf(f, byID, items, smp)
	if l.Empty || !strings.Contains(l.Finding, "1 agents") || !strings.Contains(l.Finding, "150%") || !strings.Contains(l.Finding, "2.0 GB") {
		t.Errorf("load = %+v", l)
	}
}

func TestChartFlowTabPage(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	task, sid := chartsSeed(t, f.st)
	cookie := f.login(f.device("phone"))
	b := webGetReady(t, f, cookie, "/charts?tab=flow&window=24h")
	for _, want := range []string{"How did each task move", task, `href="/code/` + sid + `"`, "Where did agent time go", "Which turns ran long", "kept for 24 hours", `aria-current="page">Flow</a>`} {
		if !strings.Contains(b, want) {
			t.Errorf("/charts?tab=flow lacks %q", want)
		}
	}
	if err := f.st.UpsertSession(context.Background(), model.Session{ID: "s-web", Agent: "claude", State: model.StateEnded, Repo: "/r/web", StartedAt: serveT0.Add(-time.Hour), UpdatedAt: serveT0}); err != nil {
		t.Fatal(err)
	}
	b = webGetReady(t, f, cookie, "/charts?tab=flow&window=24h&project=/r/web")
	if strings.Contains(b, `href="/code/`+sid) {
		t.Error("the project filter did not drop the task")
	}
}
