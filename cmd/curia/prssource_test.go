package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

func TestPRsBarDrawsPhasesOnTheAxis(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	axis := now.Add(-120 * time.Minute)
	phases := []store.PRPhase{
		{Phase: "checks running", Start: axis.Add(60 * time.Minute), End: axis.Add(90 * time.Minute)},
		{Phase: "ready to merge", Start: axis.Add(90 * time.Minute)},
	}
	if got, want := prsBar(phases, axis, now), "      ~~~+++"; got != want {
		t.Errorf("bar = %q, want %q", got, want)
	}
}

// With no task in a repository there is nothing to read from gh and nothing waiting.
func TestPRsSourceEmptyStore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	st := openTestStore(t, filepath.Join(t.TempDir(), "c.db"))
	got, err := prsSource(st)(context.Background(), "")
	if err != nil || len(got.Repos) != 0 || len(got.Waiting) != 0 {
		t.Errorf("data = %+v, err = %v", got, err)
	}
}

// The timeline's agent-time split reads through the web donut's shares; an empty store has none.
func TestTimelinePieSourceEmptyStore(t *testing.T) {
	st := openTestStore(t, filepath.Join(t.TempDir(), "c.db"))
	got, err := timelinePie(st, config.Activity{})(context.Background(), ui.TimelineFilter{Since: clock().Add(-time.Hour)})
	if err != nil || len(got) != 0 {
		t.Errorf("shares = %v, err = %v", got, err)
	}
}
