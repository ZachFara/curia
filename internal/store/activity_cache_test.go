package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestActivityEventsReadsOnlyNewRowsAndCopies(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	t0 := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	add := func(sid string, sec int) {
		t.Helper()
		ev := model.Event{Kind: model.PreToolUse, SessionID: sid, At: t0.Add(time.Duration(sec) * time.Second)}
		if err := s.AppendEvent(ctx, ev, []byte(`{"tool_name":"Read"}`)); err != nil {
			t.Fatal(err)
		}
	}
	add("a", 0)
	add("b", 1)
	first, err := s.ActivityEvents(ctx, t0, "")
	if err != nil || len(first["a"]) != 1 || len(first["b"]) != 1 {
		t.Fatalf("first = %v, %v", first, err)
	}
	first["a"][0].Tool = "mutated"
	add("a", 2)
	got, err := s.ActivityEvents(ctx, t0, "")
	if err != nil || len(got["a"]) != 2 || got["a"][0].Tool != "Read" {
		t.Fatalf("second = %+v, %v (new row missing or slice shared)", got["a"], err)
	}
	if only, _ := s.ActivityEvents(ctx, t0.Add(time.Second), "a"); len(only) != 1 || len(only["a"]) != 1 {
		t.Errorf("since and session filter = %v", only)
	}
	if older, _ := s.ActivityEvents(ctx, t0.Add(-time.Hour), ""); len(older["a"]) != 2 {
		t.Errorf("earlier since = %v", older)
	}
	if n, err := s.PruneEvents(ctx, t0.Add(time.Second), 10); err != nil || n != 1 {
		t.Fatalf("prune = %d, %v", n, err)
	}
	if pruned, _ := s.ActivityEvents(ctx, t0.Add(-time.Hour), ""); len(pruned["a"]) != 1 {
		t.Errorf("after prune = %v", pruned)
	}
}
