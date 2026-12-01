package ui

import (
	"context"
	"strings"
	"testing"
	"time"
)

// v cycles the agent-time view through the web View menu's presets and reads the split again for each.
func TestTimelineViewKeyCyclesPresets(t *testing.T) {
	var got []string
	pie := func(_ context.Context, f TimelineFilter) ([]PieShare, error) {
		got = append(got, f.View)
		return []PieShare{{"working on it", 100}}, nil
	}
	m := NewTimeline(kindFake, func() time.Time { return timelineT0 }).WithPie(pie)
	tm := timelinePump(m, m.Init())
	tm, c := timelineKey(tm, "g")
	tm = timelinePump(tm, c)
	for _, label := range []string{"Kinds of work", "Kinds of waiting", "Everything", "Simple"} {
		tm, c = timelineKey(tm, "v")
		tm = timelinePump(tm, c)
		if !strings.Contains(tm.View(), "agent time: "+label) {
			t.Errorf("after v the view is not %q:\n%s", label, tm.View())
		}
	}
	if want := "Simple,Kinds of work,Kinds of waiting,Everything,Simple"; strings.Join(got, ",") != want {
		t.Errorf("views read = %q, want %q", got, want)
	}
}
