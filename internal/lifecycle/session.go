package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/tmux"
)

// SpawnSession opens a window in the tmux session of message m's repository,
// at the repository's main checkout, and runs curia launch with the message
// id there: no task, no worktree. The prompt is the message's text, which
// launch reads from the store, so no text reaches tmux. With wait > 0 it
// waits for the agent's first hook (a new session in that pane); a pane
// that closed meanwhile is an error. The pane is returned whenever a window
// was opened, even with an error.
func SpawnSession(ctx context.Context, st *store.Store, tm tmux.Client, m model.Message, wait time.Duration) (tmux.Pane, model.Session, error) {
	if err := gitops.CheckRepo(ctx, m.TargetRepo); err != nil {
		return tmux.Pane{}, model.Session{}, err
	}
	bin, err := SpawnBin()
	if err != nil {
		return tmux.Pane{}, model.Session{}, fmt.Errorf("find the curia binary: %w", err)
	}
	start := Clock()
	pane, err := tm.NewWindow(ctx, tmux.WindowSpec{
		Session: task.SessionName(m.TargetRepo), Name: m.ID, Dir: m.TargetRepo, Command: []string{bin, "launch", m.ID},
	})
	if err != nil {
		return tmux.Pane{}, model.Session{}, fmt.Errorf("open the window: %w", err)
	}
	if wait <= 0 {
		return pane, model.Session{}, nil
	}
	for deadline := start.Add(wait); ctx.Err() == nil; SpawnSleep(SpawnPoll) {
		sessions, lerr := st.ListSessions(ctx, store.ListFilter{})
		if lerr != nil {
			return pane, model.Session{}, lerr
		}
		if i := slices.IndexFunc(sessions, func(s model.Session) bool { return s.Pane == pane.ID && !s.StartedAt.Before(start) }); i >= 0 {
			return pane, sessions[i], nil
		}
		if !Clock().Before(deadline) {
			break
		}
	}
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), SubprocessTimeout)
	defer cancel()
	panes, err := tm.ListPanes(tctx)
	if err != nil || slices.ContainsFunc(panes, func(p tmux.Pane) bool { return p.ID == pane.ID }) {
		return pane, model.Session{}, nil
	}
	return pane, model.Session{}, fmt.Errorf("the agent in %s exited before it reported, and its window closed. "+
		"If Claude Code does not trust %s yet, run claude there once and accept its trust dialog",
		SpawnPaneName(pane), sanitize.Line(m.TargetRepo, 300))
}
