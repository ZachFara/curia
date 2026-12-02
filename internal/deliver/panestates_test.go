package deliver_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

// MIT-595: every known pane state, played from its captured screen through
// deliver.Message, is typed or queued with the right reason. The reason the
// owner sees on Code (WaitReason) is checked against the same screen.
func TestPaneStatesTypedOrQueued(t *testing.T) {
	cases := []struct {
		name, fixture string
		state         model.State
		typed         bool
		note, waitFor string // part of the queued note; part of WaitReason
	}{
		{"idle", "lc3-idle-auto-200col.txt", model.StateIdle, true, "", ""},
		{"mid-turn", "lc3-busy-running-turn.txt", model.StateWorking, true, "", ""},
		{"draft in the box", "lc3-draft-oneline.txt", model.StateIdle, false, "draft", "your draft is in the box"},
		{"feedback survey", "lc5-survey-idle.txt", model.StateIdle, false, "feedback survey", "waiting for the feedback survey"},
		{"permission dialog", "lc2-dialog-permission.txt", model.StateIdle, false, "dialog or menu", "a dialog is open"},
		{"numbered menu", "lc3-menu-rewind.txt", model.StateIdle, false, "dialog or menu", "a dialog is open"},
		{"sub-agents listed", "lc3-agents-listed-main-stopped.txt", model.StateIdle, false, "background", "the agent is busy"},
		{"slash menu open", "lc3-menu-slash.txt", model.StateIdle, false, "draft", "your draft is in the box"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := openStore(t)
			sess := idleTarget()
			sess.State = c.state
			seedSession(t, st, sess)
			m := seedMessage(t, st, "s1", "use pnpm")
			fake := &tmux.Fake{Screen: fixture(c.fixture), Panes: []tmux.Pane{livePane}}
			log, _ := testLog()
			out, err := deliver.Message(context.Background(), st, fake, log, m.ID, now)
			if err != nil {
				t.Fatal(err)
			}
			if typed := len(sendKeysCalls(fake.Calls)) == 1; typed != c.typed {
				t.Fatalf("typed = %v, want %v (note %q)", typed, c.typed, out.Note)
			}
			if c.typed {
				return
			}
			if got := getMessage(t, st, m.ID).Status; got != model.MsgQueued {
				t.Errorf("status = %s, want queued", got)
			}
			if !strings.Contains(out.Note, c.note) {
				t.Errorf("note = %q, want it to say %q", out.Note, c.note)
			}
			if got := deliver.WaitReason(tmux.Capture{Screen: fixture(c.fixture)}); !strings.Contains(got, c.waitFor) {
				t.Errorf("WaitReason = %q, want %q", got, c.waitFor)
			}
		})
	}
}

// MIT-595: a screen deliver cannot classify queues the message, is logged
// once per pane, and its text is saved so it can become a fixture.
func TestUnknownScreenIsLoggedOnceAndSaved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "unknown-screens")
	deliver.SetUnknownScreens(dir)
	t.Cleanup(func() { deliver.SetUnknownScreens("") })
	st := openStore(t)
	seedSession(t, st, idleTarget())
	screen := "some future Claude Code layout\nnobody has seen\n"
	log, buf := testLog()
	for range 2 {
		m := seedMessage(t, st, "s1", "use pnpm")
		fake := &tmux.Fake{Screen: screen, Panes: []tmux.Pane{livePane}}
		out, err := deliver.Message(context.Background(), st, fake, log, m.ID, now)
		if err != nil || !strings.Contains(out.Note, "not recognized") || len(sendKeysCalls(fake.Calls)) != 0 {
			t.Fatalf("note %q err %v", out.Note, err)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("saved files = %v err %v, want one", files, err)
	}
	if b, _ := fs.ReadFile(os.DirFS(dir), files[0].Name()); string(b) != screen {
		t.Errorf("saved %q", b)
	}
	if n := strings.Count(buf.String(), "unknown screen"); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}
}
