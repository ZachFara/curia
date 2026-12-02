package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/usage"
)

// MIT-643: the money bars drop zero rows, show whole dollars in the hover, name a session without
// its tmux pane, and keep a partly failed git read counted.
func TestMoneyBarPolish(t *testing.T) {
	ch := webRowsChart("x", []usage.HistRow{{Key: "a", Value: 2}, {Key: "b", Value: 0}}, func(float64) string { return "$2" }, func(k string) string { return k }, nil)
	if len(ch.Bars) != 1 || ch.Bars[0].Label != "a" {
		t.Errorf("zero row kept: %+v", ch.Bars)
	}
	if h := ch.Bars[0].Hover; h != "a: $2" {
		t.Errorf("hover = %q, want no raw float", h)
	}
	s := model.Session{ID: "abcdef123456", Repo: "/x/taskapp", Branch: "local/p4-int", TmuxWindow: "@30 · No", StartedAt: serveT0}
	if got := sessionLabelAt(s); strings.Contains(got, "@30") || !strings.HasSuffix(got, serveT0.Local().Format("Jan 2 15:04")) {
		t.Errorf("session label %q: want no pane and the start date last", got)
	}
	d := &moneyData{out: outcomes{Merges: []time.Time{serveT0, serveT0}, GitRead: 2, GitWhy: "git log failed for MaghzDovom"}}
	st := d.outcomeStages(10)
	if st[2].Value != "2" || !strings.Contains(st[2].Note, "git log failed for MaghzDovom") {
		t.Errorf("partly failed git read: merges %q / %q", st[2].Value, st[2].Note)
	}
}

// Cost and agent time per ticket: sessions add up by the ticket they worked on, with its Cairn title.
func TestTicketRowsAndNames(t *testing.T) {
	byID := map[string]model.Session{"a": {ID: "a", TaskID: "T-1"}, "b": {ID: "b", Branch: "fix/mit-7-x"}, "c": {ID: "c"}}
	got := ticketRows(map[string]float64{"a": 1, "b": 2, "c": 4}, byID, nil)
	want := []usage.HistRow{{Key: "", Value: 4}, {Key: "MIT-7", Value: 2}, {Key: "T-1", Value: 1}}
	if !slices.Equal(got, want) {
		t.Errorf("ticketRows = %+v, want %+v", got, want)
	}
	name := ticketName(map[string]string{"MIT-7": "Fix thing"})
	if name("MIT-7") != "MIT-7 Fix thing" || name("T-1") != "T-1" || name("") != "No ticket" {
		t.Errorf("ticket names: %q %q %q", name("MIT-7"), name("T-1"), name(""))
	}
}

// A dropped task's session is abandoned cost; a limit window, a settings change and a pause show up.
func TestChartsMoneyFlows(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	ctx := context.Background()
	chartsSeed(t, f.st)
	dead, err := f.st.CreateTask(ctx, model.Task{Title: "Dead end", Repo: "/r/api", Status: model.TaskDropped, CreatedAt: serveT0.Add(-2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	sid := "s-dead-1"
	if err := f.st.UpsertSession(ctx, model.Session{ID: sid, Agent: "claude", State: model.StateEnded, Repo: "/r/api", TaskID: dead.ID, StartedAt: serveT0.Add(-3 * time.Hour), UpdatedAt: serveT0.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	reset := serveT0.Add(2 * time.Hour)
	for _, c := range []struct {
		ago  time.Duration
		cost float64
		pct  float64
	}{{150 * time.Minute, 3, 10}, {20 * time.Minute, 7, 40}} { // a 2.5 hour pause between replies
		at, cost := serveT0.Add(-c.ago), c.cost
		r := store.Reading{SessionID: sid, At: at, CostUSD: &cost, Limits: []model.UsageSample{{Window: model.WindowFiveHour, UsedPct: c.pct, ResetsAt: reset}}}
		if _, err := f.st.Ingest(ctx, r, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.st.AddConfigRevision(ctx, store.ConfigRevision{At: serveT0.Add(-time.Hour), Actor: "cli", Key: "web.palette", Old: "a", New: "b"}); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	b := webGetReady(t, f, cookie, "/charts?tab=money")
	for _, want := range []string{
		"Spend to outcome", `href="/prs"`, "Cost of abandoned work", "$7.00", `href="/code/s-dead-1"`,
		"40% of the limit used", `class="now"`, "web.palette: a to b", "Spend on the first reply after a long pause", "after pauses at",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("/charts?tab=money lacks %q", want)
		}
	}
	if m := webGetReady(t, f, cookie, "/charts?tab=money&spend=model"); !strings.Contains(m, "Spend by model") {
		t.Errorf("spend=model switch missing")
	}
}

// Cost per ticket names local tasks and imported Cairn tickets too, not only the Done tickets Cairn listed.
func TestTicketTitlesIncludeCuriaTasks(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t, t.TempDir()+"/c.db")
	tk, err := st.CreateTask(ctx, task.Normalize(model.Task{Title: "Local work", Repo: "/r", BaseBranch: "main", Status: model.TaskReady, CreatedAt: serveT0}))
	if err != nil {
		t.Fatal(err)
	}
	imp, err := st.CreateTask(ctx, task.Normalize(model.Task{Title: "Imported", Repo: "/r", BaseBranch: "main", Status: model.TaskReady, SourceRef: "MIT-9", CreatedAt: serveT0}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ticketTitles(ctx, st, map[string]string{"MIT-1": "Done one", "MIT-9": "Cairn title"})
	if err != nil {
		t.Fatal(err)
	}
	if got[tk.ID] != "Local work" || got[imp.ID] != "Imported" || got["MIT-1"] != "Done one" || got["MIT-9"] != "Cairn title" {
		t.Errorf("titles = %v", got)
	}
}
