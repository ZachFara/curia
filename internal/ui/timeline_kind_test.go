package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func kindFake(_ context.Context, _ TimelineFilter, _ model.TimelineEvent, _ int) ([]model.TimelineEvent, error) {
	return []model.TimelineEvent{
		{At: timelineT0, Kind: "turn_end", Ref: "1", Line: "ended one"},
		{At: timelineT0.Add(-time.Minute), Kind: "answered", Ref: "2", Line: "answered one"},
		{At: timelineT0.Add(-2 * time.Minute), Kind: "turn_end", Ref: "3", Line: "ended two"},
	}, nil
}

// f cycles the kind of the events shown, through each kind read and back to all.
func TestTimelineKindFilterCycles(t *testing.T) {
	m := NewTimeline(kindFake, func() time.Time { return timelineT0 })
	tm := timelinePump(m, m.Init())
	tm, _ = timelineKey(tm, "f") // answered
	out := tm.View()
	if !strings.Contains(out, "kind answered") || !strings.Contains(out, "answered one") || strings.Contains(out, "ended one") {
		t.Errorf("answered only:\n%s", out)
	}
	tm, _ = timelineKey(tm, "f") // turn_end
	if out = tm.View(); strings.Contains(out, "answered one") || !strings.Contains(out, "ended two") {
		t.Errorf("turn_end only:\n%s", out)
	}
	tm, _ = timelineKey(tm, "f") // all again
	if out = tm.View(); !strings.Contains(out, "answered one") || strings.Contains(out, "0s kind ") {
		t.Errorf("all kinds:\n%s", out)
	}
}

// g shows the split of agent time read through the pie source, and g again hides it.
func TestTimelineAgentTimeSplit(t *testing.T) {
	var got TimelineFilter
	pie := func(_ context.Context, f TimelineFilter) ([]PieShare, error) {
		got = f
		return []PieShare{{"working on it", 60}, {"idle", 40}}, nil
	}
	m := NewTimeline(kindFake, func() time.Time { return timelineT0 }).WithPie(pie)
	tm := timelinePump(m, m.Init())
	tm, c := timelineKey(tm, "g")
	tm = timelinePump(tm, c)
	out := tm.View()
	if !strings.Contains(out, "working on it") || !strings.Contains(out, " 60% ############") || !strings.Contains(out, "idle") {
		t.Errorf("split:\n%s", out)
	}
	if want := timelineT0.Add(-24 * time.Hour); !got.Since.Equal(want) {
		t.Errorf("pie read since %v, want %v", got.Since, want)
	}
	tm, _ = timelineKey(tm, "g")
	if strings.Contains(tm.View(), "working on it") {
		t.Errorf("g again left the split shown")
	}
}
