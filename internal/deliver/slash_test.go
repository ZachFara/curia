package deliver_test

import (
	"context"
	"testing"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
)

// MIT-558: a slash command is typed at an idle agent that lists its own
// sub-agents, and is held (busy) while it works, drafts or shows a dialog.
func TestSlashOrBusy(t *testing.T) {
	cases := []struct {
		fixture   string
		state     model.State
		wantTyped bool
	}{
		{"lc3-agents-listed-main-stopped.txt", model.StateIdle, true},
		{"lc7-working-agents-listed.txt", model.StateWorking, false},
		{"mit547-idle-agents-listed-draft.txt", model.StateIdle, false},
		{"lc2-dialog-permission.txt", model.StateIdle, false},
	}
	for _, c := range cases {
		st := openStore(t)
		sess := idleTarget()
		sess.State = c.state
		sess.SubagentsActive = 1
		seedSession(t, st, sess)
		if err := st.UpdateSessionTx(context.Background(), "s1", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
			return cur, tx.OpenSubagent(context.Background(), "s1", "a1", "general-purpose", "d", now)
		}); err != nil {
			t.Fatal(err)
		}
		fake := &tmux.Fake{Screen: fixture(c.fixture), Panes: []tmux.Pane{livePane}}
		log, _ := testLog()
		busy, why := deliver.SlashOrBusy(context.Background(), st, fake, log, "s1", "/cost-lens", now)
		typed := len(sendKeysCalls(fake.Calls)) == 1
		if typed != c.wantTyped || (!typed && !busy) || (typed && why != "") {
			t.Errorf("%s: typed %v busy %v why %q, want typed %v", c.fixture, typed, busy, why, c.wantTyped)
		}
	}
}
