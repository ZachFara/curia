package main

import (
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/usage"
)

// Thinking time is its own band, not part of "Other".
func TestFlowThinkingHasItsOwnBand(t *testing.T) {
	if g := flowGroups[flowGroupOf(usage.ClassThinking)]; g.Key != "thinking" || g.K != "thinking" {
		t.Errorf("thinking landed in %+v; want its own band", g)
	}
	if g := flowGroups[flowGroupOf(usage.ClassOther)]; g.Key != "other" {
		t.Errorf("other landed in %+v", g)
	}
}

// A day's bar is centered on its label: the grid cell of day i centers at (i+0.5)*10.
func TestStackColumnsCenterOnDayLabels(t *testing.T) {
	var total []usage.Bucket
	for i := range 3 {
		total = append(total, usage.Bucket{Start: serveT0.AddDate(0, 0, i), Value: 1})
	}
	cols := webStackCols(total, nil, nil, []string{"other"})
	for i, c := range cols {
		if c.X+4 != i*10+5 {
			t.Errorf("day %d: bar center %d, want %d", i, c.X+4, i*10+5)
		}
	}
}

// Dollars do not share the count scale: the spend row has no bar.
func TestSpendToOutcomeSpendHasNoBar(t *testing.T) {
	d := &moneyData{f: parseChartFilter(nil, serveT0), out: outcomes{Closed: map[string]time.Time{"MIT-1": serveT0}, Merges: []time.Time{serveT0}}}
	st := d.outcomeStages(12)
	if st[0].Width != 0 || st[2].Width != 100 {
		t.Errorf("widths spend %d, merges %d; want 0 and 100", st[0].Width, st[2].Width)
	}
}

// The last x tick of the scatter keeps its label inside the viewBox.
func TestQualityScatterLastTickFits(t *testing.T) {
	h := qualityHealthOf([]qSession{{ID: "s1", Grade: "XL", Cost: 5, Active: 25 * time.Hour}, {ID: "s2", Grade: "XS", Cost: 1, Active: time.Hour}})
	if last := h.XTicks[len(h.XTicks)-1].Pos; last > qW-30 {
		t.Errorf("last tick at %v, past the room its label needs", last)
	}
}

// A session is named like the other pages, never by its raw id.
func TestQualitySessionLabelIsNotRawID(t *testing.T) {
	const id = "f62f8f8d-574c-4444-8888-000000000000"
	if got := qualitySessionLabel(nil, id); got != "f62f8f8d" {
		t.Errorf("unknown session labeled %q; want its short id", got)
	}
	s := model.Session{ID: id, Repo: "/r/api", TaskID: "T-1", StartedAt: serveT0}
	if got := qualitySessionLabel(map[string]model.Session{id: s}, id); got != sessionLabelAt(s) {
		t.Errorf("known session labeled %q; want %q", got, sessionLabelAt(s))
	}
}
