package store_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestPRWatchClaimIsOnce(t *testing.T) {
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
