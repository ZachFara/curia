package store_test

import (
	"context"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

// MIT-558: a held slash command is typed by the monitor alone; the Stop hook
// and check_messages never hand it to the agent as text.
func TestHeldCommandIsNeverHandedToTheAgent(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	liveSession(t, s, "s1", "%3", model.StateIdle)
	c := instruction("/cost-lens", "s1")
	c.Kind = model.KindCommand
	cmd := createMessage(t, s, c)
	if got := stopClaim(t, s, "s1", tClaim, 4000); len(got) != 0 {
		t.Errorf("Stop claimed %v", messageIDs(got))
	}
	if got, err := s.CheckMessages(ctx, "s1", tClaim); err != nil || len(got) != 0 {
		t.Errorf("CheckMessages = %v, %v; want none", messageIDs(got), err)
	}
	assertMessageStatus(t, s, cmd.ID, model.MsgQueued, "")
	if err := s.DeliverCommand(ctx, cmd.ID, tClaim); err != nil {
		t.Fatal(err)
	}
	if m := assertMessageStatus(t, s, cmd.ID, model.MsgDelivered, model.ViaSendKeys); m.ConfirmedAt.IsZero() {
		t.Error("a typed command stays unconfirmed, so a later check would hand it over")
	}
	if got, _ := s.CheckMessages(ctx, "s1", tClaim); len(got) != 0 {
		t.Errorf("CheckMessages returned the typed command: %v", messageIDs(got))
	}
}
