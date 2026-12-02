package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/store"
)

func TestProjectDescriptionKeepsTrackerAndUpdates(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx, at := context.Background(), time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, ok, err := s.GetProject(ctx, "/r/app"); ok || err != nil {
		t.Fatalf("empty store: ok=%v err=%v", ok, err)
	}
	if err := s.SetProjectDescription(ctx, "/r/app", "first", at); err != nil {
		t.Fatal(err)
	}
	p, _, _ := s.GetProject(ctx, "/r/app")
	if p.Name != "app" || p.Description != "first" || p.Tracker != "none" {
		t.Fatalf("new project = %+v", p)
	}
	p.Tracker, p.TrackerKey = "cairn", "app"
	if err := s.SaveProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectDescription(ctx, "/r/app", "second", at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	p, _, _ = s.GetProject(ctx, "/r/app")
	if p.Description != "second" || p.Tracker != "cairn" || p.TrackerKey != "app" || !p.UpdatedAt.Equal(at.Add(time.Hour)) {
		t.Errorf("after re-save = %+v", p)
	}
	if err := s.SaveProject(ctx, store.Project{Repo: "/r/x", Name: "x", Tracker: "bogus", UpdatedAt: at}); err == nil {
		t.Error("an unknown tracker was stored")
	}
}

func TestPlanSessionMark(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	if ok, _ := s.IsPlanSession(ctx, "S1"); ok {
		t.Fatal("unmarked session is a plan session")
	}
	for range 2 { // marking twice is fine
		if err := s.MarkPlanSession(ctx, "S1", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if ok, _ := s.IsPlanSession(ctx, "S1"); !ok {
		t.Error("marked session is not a plan session")
	}
	if ok, _ := s.IsPlanSession(ctx, "S2"); ok {
		t.Error("another session is a plan session")
	}
}
