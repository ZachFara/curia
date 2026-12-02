package deliver_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

// MIT-583: the feedback survey over an empty box is dismissed with 0 and the
// message then goes through; if it stays, nothing is typed.
func TestSurveyOverEmptyBoxIsDismissed(t *testing.T) {
	survey := mustRead(filepath.Join("testdata", "prompt", "lc5-survey-idle.txt"))
	for _, c := range []struct {
		name, after string
		typed       bool
	}{
		{"gone", idleScreen, true},
		{"stays", survey, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := openStore(t)
			seedSession(t, st, idleTarget())
			m := seedMessage(t, st, "s1", "use pnpm")
			fake := &tmux.Fake{Screen: survey, PressScreen: c.after, Panes: []tmux.Pane{livePane}}
			log, _ := testLog()
			out, err := deliver.Message(context.Background(), st, fake, log, m.ID, now)
			if err != nil {
				t.Fatal(err)
			}
			if n := countCalls(fake.Calls, "Press %5 0"); n != 1 {
				t.Errorf("0 pressed %d times, want once: %q", n, fake.Calls)
			}
			if typed := len(sendKeysCalls(fake.Calls)) == 1; typed != c.typed {
				t.Errorf("typed = %v, want %v", typed, c.typed)
			}
			if c.typed != (out.Message.Status == model.MsgDelivered) {
				t.Errorf("status = %s", out.Message.Status)
			}
			if !c.typed && !strings.Contains(out.Note, "feedback survey") {
				t.Errorf("note = %q, want the survey note", out.Note)
			}
		})
	}
}

func TestNoSurveyNoDigit(t *testing.T) {
	survey := mustRead(filepath.Join("testdata", "prompt", "lc5-survey-idle.txt"))
	// An agent's own numbered list looks like survey choices but has no "0: Dismiss".
	list := strings.Replace(survey, "1: Bad    2: Fine   3: Good   0: Dismiss", "1: lint   2: test   3: build", 1)
	for name, screen := range map[string]string{"idle": idleScreen, "numbered list": list} {
		t.Run(name, func(t *testing.T) {
			st := openStore(t)
			seedSession(t, st, idleTarget())
			m := seedMessage(t, st, "s1", "use pnpm")
			fake := &tmux.Fake{Screen: screen, Panes: []tmux.Pane{livePane}}
			log, _ := testLog()
			if _, err := deliver.Message(context.Background(), st, fake, log, m.ID, now); err != nil {
				t.Fatal(err)
			}
			if n := countCalls(fake.Calls, "Press"); n != 0 {
				t.Errorf("Press called %d times: %q", n, fake.Calls)
			}
		})
	}
}

func countCalls(calls []string, prefix string) (n int) {
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}
