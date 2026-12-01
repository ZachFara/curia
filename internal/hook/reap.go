package hook

import (
	"context"
	"time"

	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/transcript"
)

// subagentQuiet is how long a sub-agent's transcript may stand still, while
// its parent session moves on, before the sub-agent counts as finished.
const subagentQuiet = 10 * time.Minute

// ReapSubagents is the one rule for "this sub-agent is not running": besides
// SubagentStop and Claude Code's task list (handled as the hooks arrive), a
// running row finishes when its transcript's last tool call is
// SubagentHandback, or when the transcript has been quiet for ten minutes
// while its parent session was updated after it. The finish is stored, so it
// sticks. Web pages and the dashboard call it before they list sessions.
func ReapSubagents(ctx context.Context, st *store.Store, now time.Time) error {
	subs, err := st.ListSubagents(ctx)
	if err != nil || len(subs) == 0 {
		return err
	}
	sessions, err := st.ListSessions(ctx, store.ListFilter{})
	if err != nil {
		return err
	}
	for _, s := range sessions {
		for _, sub := range subs[s.ID] {
			path := transcript.SubagentPath(s.TranscriptPath, sub.FileID())
			if !sub.Running || path == "" {
				continue
			}
			live, _ := transcript.Live(path) // an unreadable file reaps nothing
			quiet := !live.Mod.IsZero() && now.Sub(live.Mod) >= subagentQuiet && s.UpdatedAt.After(live.Mod)
			if live.Tool != "SubagentHandback" && !quiet {
				continue
			}
			if err := st.FinishSubagent(ctx, s.ID, sub.Key, now); err != nil {
				return err
			}
		}
	}
	return nil
}
