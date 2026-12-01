package main

import (
	"context"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// MIT-561: between full ticks a waiting message is rechecked every fast interval, so it goes in within
// seconds of the box clearing instead of at the next 10 s tick.
func TestWaitTickRechecksAWaitingMessageBetweenTicks(t *testing.T) {
	e, _, _ := schedFixture(t, readSession("a", model.StateIdle, "%1"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := e.st.CreateMessage(ctx, model.Message{
		Text: "hi", Kind: model.KindInstruction, Sender: model.SenderUser, TargetSession: "a",
		RoutedBy: model.RoutedManual, Status: model.MsgQueued, CreatedAt: at(11, 0),
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { e.waitTick(ctx, 300*time.Millisecond, 10*time.Millisecond); close(done) }()
	waiting := func() int {
		ms, _ := e.st.ListMessages(context.Background(), store.MessageFilter{Statuses: []model.MessageStatus{model.MsgQueued}})
		return len(ms)
	}
	<-done // the full tick (300 ms) sends nothing, so only the 10 ms rechecks can deliver; canceling mid-typing would requeue
	if n := waiting(); n != 0 {
		t.Fatalf("%d still queued after the fast recheck", n)
	}
}
