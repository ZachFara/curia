package main

import (
	"context"
	"time"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
)

// flushMessages is the active delivery of queued messages: a message is
// otherwise handed over only at its agent's next Stop, which an agent that
// sits idle after its turn never reaches. Each tick it tries the oldest
// queued instruction of every live session, once, through deliver.Message
// (the one guarded typing path: an idle prompt, or a working agent whose
// input box is empty with nothing open); a refusal leaves it queued for the
// Stop hook. Runs at the monitor's tick (resources.interval, 10 s
// by default) and every 2 s in between (waitTick).
func (e *monitorEnv) flushMessages(ctx context.Context) error {
	queued, err := e.st.ListMessages(ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgQueued}})
	if err != nil {
		return err
	}
	tried := map[string]bool{}
	for _, m := range queued {
		if m.Kind == model.KindCommand {
			e.flushCommand(ctx, m)
			continue
		}
		if m.Kind != model.KindInstruction || m.TargetSession == "" || tried[m.TargetSession] {
			continue
		}
		tried[m.TargetSession] = true // oldest first, one message per session per tick
		s, found, err := e.st.GetSession(ctx, m.TargetSession)
		if err != nil || !found || s.Pane == "" || s.Kind == model.SessionKindApp || s.State == model.StateEnded || s.State == model.StateStale {
			continue
		}
		out, err := deliver.Message(ctx, e.st, e.tmuxFor(s.Socket), e.log, m.ID, e.now())
		if err != nil {
			e.log.Warn("monitor: queued message delivery failed", "message", m.ID, "err", sanitize.Line(err.Error(), 200))
			continue
		}
		// Every retry leaves a line: a claim refusal logs nowhere else.
		e.log.Debug("monitor: flush retry", "message", m.ID, "session", s.ID, "state", string(s.State), "typed", out.Note == "", "why", sanitize.Line(out.Note, 200))
	}
	return nil
}

// monitorFastRecheck is how often a waiting message is retried between full ticks (MIT-561).
const monitorFastRecheck = 2 * time.Second

// waitTick sleeps until the next full tick (every away) and, each fast, retries the queued messages. With
// nothing queued the retry is one store query; only a waiting message costs a capture-pane.
func (e *monitorEnv) waitTick(ctx context.Context, every, fast time.Duration) {
	end := time.NewTimer(every)
	defer end.Stop()
	fastTick := time.NewTicker(fast)
	defer fastTick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-end.C:
			return
		case <-fastTick.C:
			jctx, cancel := context.WithTimeout(ctx, monitorJobTimeout)
			if err := e.flushMessages(jctx); err != nil && ctx.Err() == nil {
				e.log.Warn("monitor: fast recheck failed", "err", sanitize.Line(err.Error(), 300))
			}
			cancel()
		}
	}
}

// flushCommand types the held slash command m when its agent is idle with an
// empty box (deliver.Raw: the pane check is the guard) and marks it delivered
// at once, so it is typed once. A refusal leaves it held for the next tick.
// Only this job types a command; the Stop hook and check_messages never do.
func (e *monitorEnv) flushCommand(ctx context.Context, m model.Message) {
	s, found, err := e.st.GetSession(ctx, m.TargetSession)
	if err != nil || !found || s.Pane == "" || s.Kind == model.SessionKindApp || s.State == model.StateEnded || s.State == model.StateStale {
		return
	}
	if why := deliver.Raw(ctx, e.st, e.tmuxFor(s.Socket), e.log, s.ID, m.Text, e.now()); why != "" {
		e.log.Debug("monitor: held command not typed", "message", m.ID, "session", s.ID, "why", sanitize.Line(why, 200))
		return
	}
	if err := e.st.DeliverCommand(ctx, m.ID, e.now()); err != nil {
		e.log.Warn("monitor: could not mark a typed command delivered", "message", m.ID, "err", sanitize.Line(err.Error(), 200))
	}
}
