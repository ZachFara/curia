package store_test

import (
	"context"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func TestAppSessionKindAndDelivery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := open(t, dbPath(t))
	liveSession(t, s, "a1", "", model.StateIdle)
	if got, _, _ := s.GetSession(ctx, "a1"); got.Kind != "" {
		t.Fatalf("default kind = %q", got.Kind)
	}
	if err := s.SetSessionKind(ctx, "a1", model.SessionKindApp); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.GetSession(ctx, "a1"); got.Kind != model.SessionKindApp {
		t.Fatalf("kind = %q", got.Kind)
	}
	m := createMessage(t, s, instruction("go", "a1"))
	if ok, err := s.DeliverApp(ctx, m.ID, t0); err != nil || !ok {
		t.Fatalf("first claim = %v, %v", ok, err)
	}
	if ok, _ := s.DeliverApp(ctx, m.ID, t0); ok {
		t.Error("claimed twice")
	}
	if got, _, _ := s.GetMessage(ctx, m.ID); got.DeliveredVia != "app" {
		t.Errorf("delivered via %q, want app", got.DeliveredVia)
	}
	if err := s.RequeueApp(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.GetMessage(ctx, m.ID); got.Status != model.MsgQueued {
		t.Errorf("after requeue = %s", got.Status)
	}
	if ok, _ := s.DeliverApp(ctx, m.ID, t0); !ok {
		t.Error("not claimable after requeue")
	}
}

func TestSessionEffort(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := open(t, dbPath(t))
	liveSession(t, s, "e1", "", model.StateIdle)
	if got, err := s.SessionEffort(ctx, "e1"); err != nil || got != "" {
		t.Fatalf("default effort = %q, %v", got, err)
	}
	if err := s.SetSessionEffort(ctx, "e1", "high"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.SessionEffort(ctx, "e1"); got != "high" {
		t.Errorf("effort = %q, want high", got)
	}
	if got, err := s.SessionEffort(ctx, "nope"); err != nil || got != "" {
		t.Errorf("unknown session effort = %q, %v", got, err)
	}
}
