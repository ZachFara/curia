package store_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

func TestRollupsUpsertReadAndSurvivePrune(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	d1, d2 := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	rows := []store.DayRollup{
		{Day: d2, SessionID: "b", Repo: strings.Repeat("r", 500), Seconds: map[string]int{"testing": 5}, ToolCalls: 3},
		{
			Day: d1, SessionID: "a", Model: "opus", Kind: "feat", Seconds: map[string]int{"coding": 60, "waiting on me": 30}, WaitPermission: 10,
			ToolCalls: 7, FailedCalls: 2, FailingCommands: 1, Interrupts: 1, OwnerPrompts: 4, PermissionPrompts: 2, IdlePrompts: 3, SubagentsStarted: 1, CostUSD: 1.25,
		},
	}
	if err := s.UpsertRollups(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertRollups(ctx, rows); err != nil { // the same rows again change nothing
		t.Fatal(err)
	}
	got, err := s.Rollups(ctx, d1, d2.Add(24*time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatalf("Rollups = %+v, %v; want two rows", got, err)
	}
	if !reflect.DeepEqual(got[0], rows[1]) || got[1].SessionID != "b" || utf8.RuneCountInString(got[1].Repo) != 300 {
		t.Errorf("rows = %+v; want a first, equal to what was written, and b's repo cut to 300", got)
	}
	if only, _ := s.Rollups(ctx, d2, d2.Add(24*time.Hour)); len(only) != 1 || only[0].SessionID != "b" {
		t.Errorf("one day = %+v", only)
	}
	// Events go with the prune, the rolled-up days stay.
	if err = s.AppendEvent(ctx, model.Event{Kind: model.Stop, SessionID: "a", At: d1}, nil); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PruneEvents(ctx, d2, 10); err != nil || n != 1 {
		t.Fatalf("prune = %d, %v", n, err)
	}
	if again, _ := s.Rollups(ctx, d1, d2.Add(24*time.Hour)); len(again) != 2 {
		t.Errorf("after the prune %+v, want both days", again)
	}
}

func TestBackfillRollupsFillsGapsAndNeverReplaces(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	d1, d2, d3 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	if err := s.UpsertRollups(ctx, []store.DayRollup{
		{Day: d1, SessionID: "a", ToolCalls: 9, CostUSD: 2},                           // measured: stays whole
		{Day: d2, SessionID: "a", ToolCalls: 9, Seconds: map[string]int{"coding": 5}}, // no cost yet: only the cost is set
	}); err != nil {
		t.Fatal(err)
	}
	back := []store.DayRollup{{Day: d1, SessionID: "a", ToolCalls: 1, CostUSD: 7}, {Day: d2, SessionID: "a", ToolCalls: 1, CostUSD: 3}, {Day: d3, SessionID: "a", ToolCalls: 1, CostUSD: 4}}
	for range 2 { // twice: the same rows
		if err := s.BackfillRollups(ctx, back); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Rollups(ctx, d1, d3.Add(24*time.Hour))
	if err != nil || len(got) != 3 {
		t.Fatalf("Rollups = %+v, %v; want 3 rows", got, err)
	}
	if got[0].CostUSD != 2 || got[0].ToolCalls != 9 || got[1].CostUSD != 3 || got[1].ToolCalls != 9 || got[1].Seconds["coding"] != 5 || got[2].CostUSD != 4 || got[2].ToolCalls != 1 {
		t.Errorf("rows = %+v", got)
	}
}

func TestRollupFromSkipsTheOldestEventDayAndRecomputesStoredDays(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	if _, ok, err := s.RollupFrom(ctx); err != nil || ok {
		t.Fatalf("no events: ok = %v, %v", ok, err)
	}
	if err := s.AppendEvent(ctx, model.Event{Kind: model.Stop, SessionID: "a", At: time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)}, nil); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	if from, ok, err := s.RollupFrom(ctx); err != nil || !ok || !from.Equal(want) {
		t.Errorf("from = %v, %v, %v; want %v (a prune may have cut into the oldest day)", from, ok, err, want)
	}
	if err := s.UpsertRollups(ctx, []store.DayRollup{{Day: time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC), SessionID: "a"}}); err != nil {
		t.Fatal(err)
	}
	if from, _, err := s.RollupFrom(ctx); err != nil || !from.Equal(want) {
		t.Errorf("from = %v, %v; want %v: a stored day whose events are kept is recomputed", from, err, want)
	}
}
