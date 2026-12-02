package store_test

import (
	"context"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func TestMarkSessionEnded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := open(t, dbPath(t))
	liveSession(t, s, "e1", "%1", model.StateIdle)
	if ok, err := s.MarkSessionEnded(ctx, "e1", "stopped_by_owner", t0); err != nil || !ok {
		t.Fatalf("first = %v, %v", ok, err)
	}
	got, _, _ := s.GetSession(ctx, "e1")
	if got.State != model.StateEnded || got.EndReason != "stopped_by_owner" {
		t.Errorf("session = %s %q", got.State, got.EndReason)
	}
	if ok, _ := s.MarkSessionEnded(ctx, "e1", "again", t0); ok {
		t.Error("an ended session was marked twice")
	}
	if ok, err := s.MarkSessionEnded(ctx, "nope", "x", t0); ok || err != nil {
		t.Errorf("missing = %v, %v", ok, err)
	}
}
