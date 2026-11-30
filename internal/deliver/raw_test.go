package deliver_test

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

func TestRawTypesTheTextUnlabelled(t *testing.T) {
	st := openStore(t)
	seedSession(t, st, idleTarget())
	fake := &tmux.Fake{Screen: idleScreen, Panes: []tmux.Pane{livePane}}
	log, _ := testLog()
	if why := deliver.Raw(context.Background(), st, fake, log, "s1", "/model sonnet", now); why != "" {
		t.Fatalf("refused: %s", why)
	}
	if got := sendKeysCalls(fake.Calls); !slices.Equal(got, []string{"SendKeys %5 /model sonnet"}) {
		t.Errorf("SendKeys calls = %q", got)
	}
}

func TestRawRefusesABusyOrMissingAgent(t *testing.T) {
	st := openStore(t)
	s := idleTarget()
	s.State = model.StateWorking
	seedSession(t, st, s)
	fake := &tmux.Fake{Screen: "✻ Cooking… (esc to interrupt)\n", Panes: []tmux.Pane{livePane}}
	log, _ := testLog()
	if why := deliver.Raw(context.Background(), st, fake, log, "s1", "/compact", now); why == "" {
		t.Error("typed into a busy pane")
	}
	if why := deliver.Raw(context.Background(), st, fake, log, "nope", "/compact", now); why == "" {
		t.Error("typed for an unknown session")
	}
	if len(sendKeysCalls(fake.Calls)) != 0 {
		t.Errorf("typed: %q", fake.Calls)
	}
}

func TestInterruptOnlyWhileWorking(t *testing.T) {
	st := openStore(t)
	s := idleTarget()
	seedSession(t, st, s)
	fake := &tmux.Fake{Screen: idleScreen, Panes: []tmux.Pane{livePane}}
	log, _ := testLog()
	if why := deliver.Interrupt(context.Background(), st, fake, log, "s1", now); why == "" {
		t.Error("interrupted an idle agent")
	}
	s.State = model.StateWorking
	seedSession(t, st, s)
	if why := deliver.Interrupt(context.Background(), st, fake, log, "s1", now); why != "" {
		t.Fatalf("refused: %s", why)
	}
	if !slices.Contains(fake.Calls, "Press %5 Escape") {
		t.Errorf("calls = %q", fake.Calls)
	}
}

func TestRawPastesMultilineAndShortText(t *testing.T) {
	st := openStore(t)
	seedSession(t, st, idleTarget())
	fake := &tmux.Fake{Screen: idleScreen, Panes: []tmux.Pane{livePane}}
	log, _ := testLog()
	for _, text := range []string{"one\ntwo", "y"} {
		if why := deliver.Raw(context.Background(), st, fake, log, "s1", text, now); why != "" {
			t.Fatalf("refused %q: %s", text, why)
		}
	}
	if len(sendKeysCalls(fake.Calls)) != 0 || !slices.Contains(fake.Calls, "Paste %5 one\ntwo") || !slices.Contains(fake.Calls, "Paste %5 y") {
		t.Errorf("calls = %q", fake.Calls)
	}
}

const permScreen = " Create file\n hello.txt\n Do you want to create hello.txt?\n ❯ 1. Yes\n   2. Yes, and switch to accept edits for this session (shift+tab)\n   3. No\n\n Esc to cancel · Tab to amend\n"

func TestParseDialogAndChoose(t *testing.T) {
	d, ok := deliver.ParseDialog(permScreen)
	if !ok || d.Question != "Do you want to create hello.txt?" || len(d.Options) != 3 || d.Selected != 1 || d.Options[2] != "No" {
		t.Fatalf("dialog = %+v, %v", d, ok)
	}
	if !slices.Equal(d.Body, []string{"Create file", "hello.txt"}) { // what is approved, not just the question
		t.Errorf("body = %q", d.Body)
	}
	fixture, err := os.ReadFile("testdata/prompt/lc2-dialog-permission.txt")
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := deliver.ParseDialog(string(fixture)); !slices.Equal(d.Body, []string{"Create file", "hello.txt", "1 hi"}) {
		t.Errorf("real dialog body = %q (stops at the top rule, skips dashed rules)", d.Body)
	}
	if _, ok := deliver.ParseDialog("❯ \nnothing"); ok {
		t.Error("parsed a dialog from a prompt")
	}
	st := openStore(t)
	s := idleTarget()
	s.State = model.StateWaiting
	seedSession(t, st, s)
	fake := &tmux.Fake{Screen: permScreen, Panes: []tmux.Pane{livePane}}
	log, _ := testLog()
	if why := deliver.Choose(context.Background(), st, fake, log, "s1", 3, now); why != "" {
		t.Fatalf("refused: %s", why)
	}
	if !slices.Contains(fake.Calls, "Press %5 Down Down Enter") {
		t.Errorf("calls = %q", fake.Calls)
	}
	if why := deliver.Choose(context.Background(), st, fake, log, "s1", 4, now); why == "" {
		t.Error("chose a missing option")
	}
	fake.Screen = idleScreen
	if why := deliver.Choose(context.Background(), st, fake, log, "s1", 1, now); why == "" {
		t.Error("chose with no dialog on the pane")
	}
}
