package main

import (
	"context"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// A queued message is left alone while a dialog is open, typed on the first
// tick after the pane is at the prompt, and only the oldest per session.
func TestFlushMessagesTypesWhenThePaneCanTakeIt(t *testing.T) {
	e, _, fake := schedFixture(t, readSession("a", model.StateIdle, "%1"))
	ctx := context.Background()
	for _, text := range []string{"first", "second"} {
		if _, err := e.st.CreateMessage(ctx, model.Message{
			Text: text, Kind: model.KindInstruction, Sender: model.SenderUser, TargetSession: "a",
			RoutedBy: model.RoutedManual, Status: model.MsgQueued, CreatedAt: at(11, 0),
		}); err != nil {
			t.Fatal(err)
		}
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
	if err := e.flushMessages(ctx); err != nil {
		t.Fatal(err)
	}
	got := sendKeys(fake.Calls)
	if len(got) != 1 || !strings.Contains(got[0], "first") {
		t.Fatalf("typed %q, want only the oldest message", got)
	}
	ms, _ := e.st.ListMessages(ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgQueued}})
	if len(ms) != 1 || ms[0].Text != "second" {
		t.Errorf("still queued = %+v, want only the second", ms)
	}
}

func sendKeys(calls []string) []string {
	var out []string
	for _, c := range calls {
		if strings.HasPrefix(c, "SendKeys ") {
			out = append(out, c)
		}
	}
	return out
}

// MIT-556: an idle agent with a sub-agent running, a draft in its prompt for
// two ticks, then an empty prompt: the user's message is typed on the third.
func TestFlushMessagesRetriesEveryTickUntilTyped(t *testing.T) {
	s := readSession("a", model.StateIdle, "%1")
	s.SubagentsActive = 1
	e, _, fake := schedFixture(t, s)
	ctx := context.Background()
	if _, err := e.st.CreateMessage(ctx, model.Message{
		Text: "hello", Kind: model.KindInstruction, Sender: model.SenderUser, TargetSession: "a",
		RoutedBy: model.RoutedManual, Status: model.MsgQueued, CreatedAt: at(11, 0),
	}); err != nil {
		t.Fatal(err)
	}
	idle := fake.Screen
	fake.Screen = strings.Replace(idle, "auto mode on", "Esc to cancel", 1)
	for range 2 {
		if err := e.flushMessages(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := sendKeys(fake.Calls); len(got) != 0 {
		t.Fatalf("typed while the pane was refusing: %q", got)
	}
	fake.Screen = idle
	if err := e.flushMessages(ctx); err != nil {
		t.Fatal(err)
	}
	if got := sendKeys(fake.Calls); len(got) != 1 || !strings.Contains(got[0], "hello") {
		t.Fatalf("typed %q on the third tick, want the message", got)
	}
}
