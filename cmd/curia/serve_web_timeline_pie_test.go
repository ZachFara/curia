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

func TestTimelinePieSharesAddUpToHundred(t *testing.T) {
	lanes := []*servewebLane{
		{Fine: map[string]time.Duration{"editing": 10 * time.Minute, "idle": 10 * time.Minute, "waiting": 10 * time.Minute}},
		{Fine: map[string]time.Duration{"editing": 10 * time.Minute, "reading": 10 * time.Minute, "ci": 10 * time.Minute, "cmd": 10 * time.Minute, "wait-agents": 10 * time.Minute}},
		{Sub: true, Fine: map[string]time.Duration{"editing": 99 * time.Hour}}, // a sub-agent's time is inside its session's
	}
	t.Setenv("HOME", t.TempDir())
	view := loadView("", config.Activity{})
	// 80 minutes: working 30 (37.5%), the others 10 (12.5%): floors give 37+5*12 = 97, the three extra points go to the first ties
	// in the sorted order: largest first, ties by name (idle, running a command, ...).
	got := map[string]int{}
	var order []string
	sum := 0
	for _, s := range tlPieOf(lanes, view).Slices {
		got[s.ID], sum = s.Pct, sum+s.Pct
		order = append(order, s.ID)
	}
	if sum != 100 || got["working"] != 38 || got["idle"] != 13 || got["waiting"] != 12 {
		t.Errorf("shares = %v (sum %d), want working 38, idle 13, waiting 12, summing to 100", got, sum)
	}
	if want := "working idle cmd task ci waiting"; strings.Join(order, " ") != want {
		t.Errorf("order = %v, want %s", order, want)
	}
	if n := len(tlPieOf(nil, view).Slices); n != 0 {
		t.Errorf("no time gave %d slices", n)
	}
}

func TestTimelineProjectFilter(t *testing.T) {
	lanes := []*servewebLane{{Repo: "api"}, {Repo: "web"}, {Repo: "api", Sub: true}, {}}
	if got := tlFilter(lanes, "api"); len(got) != 2 || got[0] != lanes[0] || got[1] != lanes[2] {
		t.Errorf("filter api kept %d lanes", len(got))
	}
	if got := tlProjects(lanes); len(got) != 2 || got[0] != "api" || got[1] != "web" {
		t.Errorf("projects = %v", got)
	}
}

func TestServewebTimelineProjectSelect(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	ctx := context.Background()
	for _, s := range []model.Session{{ID: "a1", Repo: "/r/api", Branch: "main", State: model.StateEnded}, {ID: "a2", Repo: "/r/web", Branch: "main", State: model.StateEnded}} {
		if err := f.st.UpsertSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		for _, e := range []struct { // in order: hooks append events as they happen
			k model.EventKind
			m int
		}{{model.UserPromptSubmit, -30}, {model.SessionEnd, -20}} {
			if err := f.st.AppendEvent(ctx, model.Event{Kind: e.k, SessionID: s.ID, At: serveT0.Add(time.Duration(e.m) * time.Minute)}, []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
		}
	}
	cookie := f.login(f.device("phone"))
	page := servewebGet(t, f, cookie, "/timeline?since=24h&project=web")
	if !strings.Contains(page, ">web@main<") || strings.Contains(page, ">api@main<") {
		t.Error("the web filter does not keep only web lanes")
	}
	for _, want := range []string{`<option selected>web</option>`, `<option>api</option>`, `href="/timeline?project=web&amp;since=6h"`, `data-panel="timeline/main?project=web&amp;since=24h"`, `class="slice k-working"`, "100%"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

// The owner, 2026-12-01: a big category can be left out of the pie only; the rest share 100%.
func TestTimelinePieLeavesOutAState(t *testing.T) {
	lanes := []*servewebLane{{Fine: map[string]time.Duration{"editing": 10 * time.Minute, "wait-turn": 30 * time.Minute}}}
	t.Setenv("HOME", t.TempDir())
	view := loadView("", config.Activity{})
	vs := view.Vs
	if _, err := vs.Apply("Simple", "nopie", "3", "", view.Known); err != nil { // node 3: Waiting on you
		t.Fatal(err)
	}
	v, _ := vs.Find("Simple")
	v = v.Effective(view.Known)
	view = tlView{Name: v.Name, View: v, Res: v.Resolve(), Vs: vs, Known: view.Known}
	pie := tlPieOf(lanes, view)
	if len(pie.Slices) == 0 || pie.Slices[0].ID != "working" || pie.Slices[0].Pct != 100 {
		t.Errorf("slices = %+v, want working at 100%%", pie.Slices)
	}
	if last := pie.Slices[len(pie.Slices)-1]; !last.Off || last.ID != "waiting" || last.Pct != 0 {
		t.Errorf("the left-out bucket is not listed unticked: %+v", last)
	}
	if len(pie.Left) != 1 || pie.Left[0] != "Waiting on you" {
		t.Errorf("left out = %v", pie.Left)
	}
	if lg := tlLegend(pie, view); len(lg) != len(pie.Slices) || lg[len(lg)-1].ID != "waiting" {
		t.Errorf("the legend lost the left-out bucket: %+v", lg)
	}
	if b, shown := view.bucket("wait-turn"); !shown || b != "waiting" {
		t.Errorf("the lanes lost the state: %q %v", b, shown)
	}
}

// The panel refetch, the window links and the project filter keep the view the page shows.
func TestTimelineKeepsTheShownView(t *testing.T) {
	out := servewebLanes{Project: "curia", View: "Everything"}
	tlLinks(&out, tlDefault)
	if !strings.Contains(out.Query, "view=Everything") || !strings.Contains(out.Links[1].Href, "view=Everything") {
		t.Errorf("query %q, links %+v", out.Query, out.Links)
	}
}

// The stacked histogram: two agents editing through slot 0 fill it to 2; a sub-agent counts as an agent too;
// the gap between a lane's spans is not counted (a quiet slot is a short bar, not a full one).
func TestTimelineHistogramStacksAgents(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	view := loadView("", config.Activity{})
	since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	span := 48 * time.Minute // one-minute slots
	edit := func(a, b int) usage.Span {
		return usage.Span{Start: since.Add(time.Duration(a) * time.Minute), End: since.Add(time.Duration(b) * time.Minute), Class: "editing"}
	}
	half := usage.Span{Start: since.Add(3 * time.Minute), End: since.Add(3*time.Minute + 30*time.Second), Class: "editing"}
	lanes := []*servewebLane{
		{spans: []usage.Span{edit(0, 1), edit(2, 3), half}},
		{Sub: true, spans: []usage.Span{edit(0, 1)}, fails: []time.Time{since.Add(30 * time.Second), since.Add(40 * time.Second)}},
		{fails: []time.Time{since.Add(5 * time.Minute)}},
	}
	h := tlHistOf(lanes, view, []string{"working", "idle"}, map[string]string{"working": "Working on it", "idle": "idle"}, since, span)
	if len(h.Bars) != tlHistN || h.Grid[0].Label != "2 agents" {
		t.Fatalf("bars %d, grid %+v", len(h.Bars), h.Grid)
	}
	if b := h.Bars[0]; len(b.Segs) != 1 || b.Segs[0].Bucket != "working" || !strings.Contains(b.Title, "2 agents: Working on it 2.0") {
		t.Errorf("slot 0 = %+v", b)
	}
	if b := h.Bars[1]; len(b.Segs) != 0 || !strings.Contains(b.Title, "0 agents") {
		t.Errorf("slot 1 (the gap) = %+v", b)
	}
	if len(h.Fails) != 2 || h.Fails[0].N != 2 || !strings.Contains(h.Fails[0].Title, "2 failed or interrupted calls") || h.Fails[1].N != 1 {
		t.Errorf("failure marks = %+v", h.Fails)
	}
	if b := h.Bars[3]; len(b.Segs) != 1 || b.Segs[0].H >= tlHistPlot/2-1 || !strings.Contains(b.Title, "Working on it 0.5") {
		t.Errorf("slot 3 (half used) = %+v", b)
	}
}

// The hover card of a group slice lists its states, largest first, as shares of the whole pie.
func TestTimelinePieGroupParts(t *testing.T) {
	rows := []servewebViewRow{{ID: "waiting", Path: "3", Group: true}, {ID: "wait-permission", Name: "permission prompt", Path: "3.0"}, {ID: "wait-turn", Name: "turn ended", Path: "3.3"}, {ID: "editing", Name: "editing", Path: "0.0"}}
	fine := map[string]int64{"wait-permission": 1, "wait-turn": 50, "editing": 149}
	got := tlPieParts(rows, "3.", fine, 200)
	if len(got) != 2 || got[0].Label != "turn ended" || got[0].Pct != "25%" || got[1].Pct != "<1%" {
		t.Errorf("parts = %+v", got)
	}
}
