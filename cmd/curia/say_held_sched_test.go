package main

import (
	"context"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/store"
)

// MIT-555: a message scheduled from Code is listed in the held-messages view and can be canceled there.
func TestHeldViewListsAndCancelsScheduledMessages(t *testing.T) {
	e, _, _ := schedFixture(t)
	sc := schedAdd(t, e.st, func(s *store.Schedule) { s.Target = "session:a"; s.NextRun = schedNow.Add(30 * 60e9) })
	h := heldSource{st: e.st}
	ctx := context.Background()
	rows, err := h.List(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID != sc.ID || !strings.HasPrefix(rows[0].Why, "scheduled for ") {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	if _, err := h.Send(ctx, sc.ID); err == nil {
		t.Error("Send released a scheduled message")
	}
	if _, err := h.Cancel(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}
	if rows, _ = h.List(ctx); len(rows) != 0 {
		t.Errorf("rows after cancel = %+v", rows)
	}
}
