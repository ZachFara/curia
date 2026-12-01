package main

import (
	"context"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// MIT-558: a held slash command waits while the pane refuses, is typed on the
// first tick the box is empty, and is then delivered (never typed twice).
func TestFlushTypesAHeldCommandWhenIdle(t *testing.T) {
	e, _, fake := schedFixture(t, readSession("a", model.StateIdle, "%1"))
	ctx := context.Background()
	if _, err := e.st.CreateMessage(ctx, model.Message{
		Text: "/cost-lens", Kind: model.KindCommand, Sender: model.SenderUser, TargetSession: "a",
		RoutedBy: model.RoutedManual, Status: model.MsgQueued, CreatedAt: at(11, 0),
	}); err != nil {
		t.Fatal(err)
	}
	idle := fake.Screen
	fake.Screen = strings.Replace(idle, "auto mode on", "Esc to cancel", 1)
	if err := e.flushMessages(ctx); err != nil {
		t.Fatal(err)
	}
	if got := sendKeys(fake.Calls); len(got) != 0 {
		t.Fatalf("typed into a pane with a dialog open: %q", got)
	}
	fake.Screen = idle
	for range 2 {
		if err := e.flushMessages(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := sendKeys(fake.Calls); len(got) != 1 || !strings.Contains(got[0], "/cost-lens") || strings.Contains(got[0], "curia") {
		t.Fatalf("typed %q, want the bare command once", got)
	}
	ms, _ := e.st.ListMessages(ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgQueued}})
	if len(ms) != 0 {
		t.Errorf("still queued: %+v", ms)
	}
}
