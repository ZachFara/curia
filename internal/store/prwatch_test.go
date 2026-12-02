package store_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordPRPhaseEndsTheCurrentOneAndPrunes(t *testing.T) {
	t.Parallel()
	s := open(t, filepath.Join(t.TempDir(), "c.db"))
	ctx := context.Background()
	begin := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	for i, ph := range []string{"checks running", "checks running", "ready to merge"} {
		if err := s.RecordPRPhase(ctx, "/r", 7, ph, begin.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.PRPhases(ctx, "/r")
	if err != nil || len(got) != 2 {
		t.Fatalf("phases = %v, %v, want 2 (a repeat adds none)", got, err)
	}
	if got[0].Phase != "checks running" || !got[0].End.Equal(begin.Add(2*time.Minute)) || !got[1].End.IsZero() {
		t.Errorf("phases = %+v", got)
	}
	if err = s.RecordPRPhase(ctx, "/r", 8, "open", begin.Add(40*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.PRPhases(ctx, "/r"); len(got) != 1 || got[0].Number != 8 {
		t.Errorf("after the retention = %+v, want only PR 8", got)
	}
}

func TestPRWatchClaimIsOnce(t *testing.T) {
	t.Parallel()
	s := open(t, filepath.Join(t.TempDir(), "c.db"))
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	if ok, err := s.PRWatchClaim(ctx, "T-1", "conflict", now); err != nil || !ok {
		t.Fatalf("first claim = %v, %v", ok, err)
	}
	if ok, err := s.PRWatchClaim(ctx, "T-1", "conflict", now); err != nil || ok {
		t.Fatalf("second claim = %v, %v, want lost", ok, err)
	}
	if ok, _ := s.PRWatchClaim(ctx, "T-2", "conflict", now); !ok {
		t.Error("another task's key was refused")
	}
	seen, err := s.PRWatchSeen(ctx, "T-1")
	if err != nil || !seen["conflict"] || len(seen) != 1 {
		t.Fatalf("seen = %v, %v", seen, err)
	}
	if err = s.PRWatchForget(ctx, "T-1", "conflict"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.PRWatchClaim(ctx, "T-1", "conflict", now); !ok {
		t.Error("a forgotten key could not be claimed again")
	}
}
