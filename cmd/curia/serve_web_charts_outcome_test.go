package main

import (
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestSessionTicket(t *testing.T) {
	link := map[string]string{"s2": "MIT-7"}
	for _, c := range []struct {
		s    model.Session
		want string
	}{
		{model.Session{ID: "s1", TaskID: "T-1", Branch: "fix/mit-9-x"}, "T-1"},
		{model.Session{ID: "s2", Branch: "fix/mit-9-x"}, "MIT-7"},
		{model.Session{ID: "s3", Branch: "fix/mit-635-outcomes"}, "MIT-635"},
		{model.Session{ID: "s4", Branch: "main"}, ""},
	} {
		if got := sessionTicket(c.s, link); got != c.want {
			t.Errorf("sessionTicket(%s) = %q, want %q", c.s.ID, got, c.want)
		}
	}
}

// Closed tickets, merges to main, cycle time and rework fill the funnel; a source that failed says why.
func TestOutcomeStages(t *testing.T) {
	now := serveT0
	d := &moneyData{
		f:    chartFilter{Now: now, Since: now.Add(-7 * 24 * time.Hour), Window: 7 * 24 * time.Hour},
		byID: map[string]model.Session{"s": {ID: "s", Branch: "feat/mit-5-a", StartedAt: now.Add(-5 * time.Hour)}},
		out: outcomes{
			Closed:  map[string]time.Time{"MIT-5": now.Add(-2 * time.Hour), "MIT-6": now.Add(-time.Hour), "MIT-1": now.Add(-30 * 24 * time.Hour)},
			Merges:  []time.Time{now, now, now, now},
			Commits: 8, Rework: 2,
		},
	}
	st := d.outcomeStages(100)
	want := map[string][2]string{
		"Cairn tickets closed": {"2", "$50.00 of spend per one"},
		"Merges to main":       {"4", "$25.00 of spend per one"},
		"Ticket cycle time":    {"3h 00m", "median, first session to Done, over 1 tickets"},
		"Rework":               {"25%", "2 of 8 commits on main fixed or reverted files changed in the 14 days before"},
	}
	for _, s := range st[1:] {
		w := want[s.Label]
		if s.Value != w[0] || !strings.HasPrefix(s.Note, w[1]) {
			t.Errorf("%s = %q / %q, want %q / %q", s.Label, s.Value, s.Note, w[0], w[1])
		}
	}
	d.out.CairnWhy, d.out.GitWhy = "no cairn", "no git"
	st = d.outcomeStages(100)
	if st[1].Value != "–" || st[1].Note != "no cairn" || st[2].Value != "–" || st[2].Note != "no git" {
		t.Errorf("failed sources not explained: %+v", st)
	}
}

// A task still marked running whose sessions all ended stops at the last of them, not at now.
func TestFlowStaleRunningTaskEnds(t *testing.T) {
	now := serveT0
	last := now.Add(-3 * time.Hour)
	task := model.Task{ID: "t", Status: model.TaskRunning, StartedAt: now.Add(-5 * time.Hour)}
	ss := []model.Session{{ID: "s", TaskID: "t", State: model.StateEnded, StartedAt: now.Add(-5 * time.Hour), UpdatedAt: last}}
	_, end, _, _ := flowTaskPath(task, ss, nil, nil, now)
	if !end.Equal(last) {
		t.Errorf("stale task ends %v, want %v", end, last)
	}
	ss[0].State = model.StateWorking
	if _, end, _, _ = flowTaskPath(task, ss, nil, nil, now); !end.Equal(now) {
		t.Errorf("live task ends %v, want now", end)
	}
}
