package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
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
