package deliver_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

func fixture(name string) string { return mustRead(filepath.Join("testdata", "prompt", name)) }

func workingTarget() model.Session {
	s := idleTarget()
	s.State = model.StateWorking
	return s
}

// A working agent whose input box is empty and shows "esc to interrupt" takes
// the owner's line; a draft, a dialog or an unknown screen queues it instead.
func TestRawOrBusyTypesMidTurnOnlyAtAnEmptyBox(t *testing.T) {
	cases := []struct {
		fixture   string
		wantTyped bool
	}{
		{"lc7-working-agents-listed.txt", true}, // a real capture of a working agent
		{"lc3-busy-running-turn.txt", true},
		{"lc7-working-draft-esc-to-stop.txt", false},
		{"lc2-dialog-permission.txt", false},
		{"lc3-dialog-permission-waiting.txt", false},
		{"lc3-idle-auto-200col.txt", true}, // idle: typed as before
		{"lc3-shell-after-exit.txt", false},
	}
	for _, c := range cases {
		st := openStore(t)
		seedSession(t, st, workingTarget())
		fake := &tmux.Fake{Screen: fixture(c.fixture), Panes: []tmux.Pane{livePane}}
		log, _ := testLog()
		busy, why := deliver.RawOrBusy(context.Background(), st, fake, log, "s1", "do it", now)
		typed := len(sendKeysCalls(fake.Calls)) == 1
		if typed != c.wantTyped || (!typed && !busy) || (typed && why != "") {
			t.Errorf("%s: typed %v busy %v why %q, want typed %v", c.fixture, typed, busy, why, c.wantTyped)
		}
	}
}

// A queued message of the user is typed into a working agent's pane (marked
// delivered by send_keys); an agent's message is not (it waits for the Stop hook).
func TestMessageMidTurnIsForTheUsersOwnMessages(t *testing.T) {
	st := openStore(t)
	seedSession(t, st, workingTarget())
	fake := &tmux.Fake{Screen: fixture("lc7-working-agents-listed.txt"), Panes: []tmux.Pane{livePane}}
	log, _ := testLog()
	m := seedMessage(t, st, "s1", "rebase please")
	out, err := deliver.Message(context.Background(), st, fake, log, m.ID, now)
	if err != nil || out.Message.Status != model.MsgDelivered || out.Message.DeliveredVia != "send_keys" {
		t.Fatalf("outcome %+v err %v", out, err)
	}
	if got := sendKeysCalls(fake.Calls); len(got) != 1 || !slices.ContainsFunc(got, func(s string) bool { return len(s) > 0 }) {
		t.Errorf("SendKeys calls = %q", got)
	}

	st2 := openStore(t)
	seedSession(t, st2, workingTarget())
	fake2 := &tmux.Fake{Screen: fixture("lc7-working-agents-listed.txt"), Panes: []tmux.Pane{livePane}}
	other := seedMessageFrom(t, st2, model.SenderAgent, "s2", "s1", "hello")
	if _, err := deliver.Message(context.Background(), st2, fake2, log, other.ID, now); err != nil {
		t.Fatal(err)
	}
	if got := getMessage(t, st2, other.ID); got.Status != model.MsgQueued || len(sendKeysCalls(fake2.Calls)) != 0 {
		t.Errorf("agent message typed mid-turn: %+v", got)
	}
}
