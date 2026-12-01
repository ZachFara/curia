package main

import (
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestServewebCtxLevel(t *testing.T) {
	w := &serveWeb{}
	for _, tc := range []struct {
		pct         float64
		class, word string
	}{{-1, "", ""}, {69, "", ""}, {70, "warn", "high"}, {89, "warn", "high"}, {90, "crit", "full"}, {100, "crit", "full"}, {101, "", ""}} {
		if c, wd := w.servewebCtxLevel(tc.pct); c != tc.class || wd != tc.word {
			t.Errorf("%v: got %q %q", tc.pct, c, wd)
		}
	}
	w.CtxWarn, w.CtxCrit = 50, 60
	if c, _ := w.servewebCtxLevel(55); c != "warn" {
		t.Errorf("custom thresholds ignored: %q", c)
	}
}

func TestServewebNeedsYouLongestWaitFirst(t *testing.T) {
	mk := func(id string, st model.State, ago time.Duration) model.Session {
		return model.Session{ID: id, State: st, UpdatedAt: serveT0.Add(-ago)}
	}
	got := servewebOrder([]model.Session{
		mk("w1", model.StateWorking, time.Minute), mk("n10", model.StateWaiting, 10*time.Minute), mk("n90", model.StateNeedsDecision, 90*time.Minute),
	})
	if got[0].ID != "n90" || got[1].ID != "n10" || got[2].ID != "w1" {
		t.Errorf("order = %s %s %s", got[0].ID, got[1].ID, got[2].ID)
	}
}
