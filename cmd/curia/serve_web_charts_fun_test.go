package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/store"
)

func TestChartFunTab(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	chartsSeed(t, f.st) // a session in /r/api working 11:00 to 11:10 on the fixture's day
	ctx := context.Background()
	old := serveT0.AddDate(0, 0, -30).Truncate(24 * time.Hour)
	if err := f.st.UpsertRollups(ctx, []store.DayRollup{{Day: old, SessionID: "s-old", Repo: "/r/api", Seconds: map[string]int{"coding": 7200}}}); err != nil {
		t.Fatal(err)
	}
	run, err := f.st.StartAway(ctx, store.ModeScope{All: true}, serveT0.Add(-2*time.Hour), serveT0.Add(time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.st.EndAway(ctx, run.ID, serveT0.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	b := webGetReady(t, f, cookie, "/charts?tab=fun")
	for _, want := range []string{
		"2.0 h, mostly api (daily rollups)", // the year calendar, from a rollup
		"mostly api (live events)",          // today, from the events
		"/timeline?since=7d&amp;day=" + old.Format("2006-01-02"),
		"Away Sat 14 Nov 10:00 to Sat 11:30", // the night shift: an away period, with its session
		"1 session, ",
		`class="replay"`, `type="range"`, `data-label="`, // the replay: a cursor and the cells to read
	} {
		if !strings.Contains(b, want) {
			t.Errorf("/charts?tab=fun lacks %q", want)
		}
	}
}
