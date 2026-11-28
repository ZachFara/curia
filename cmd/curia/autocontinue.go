package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/transcript"
)

// autoContinueText is the instruction typed into a stopped agent; its
// prefix marks the message as Curia's own retry (it shows in the timeline as
// a delivered message and is how retries are counted).
const autoContinueText = "continue (Curia: automatic retry after an API error)"

// autoContinue types "continue" into each live session whose transcript
// ends in a retryable API error older than the backoff, at most
// agent_retry.max_per_session times per session and once per error
// (A1). deliver.Message types only into a pane seen at the empty prompt.
func (e *monitorEnv) autoContinue(ctx context.Context) error {
	cfg := e.cfg.AgentRetry
	if !cfg.Enabled {
		return nil
	}
	sessions, err := e.st.ListSessions(ctx, store.ListFilter{})
	if err != nil {
		return err
	}
	// shortcut: lists every message once per tick while enabled; index by target if it slows a tick.
	msgs, err := e.st.ListMessages(ctx, store.MessageFilter{})
	if err != nil {
		return err
	}
	now := e.now()
	var errs []error
	for _, s := range sessions {
		if s.State != model.StateIdle && s.State != model.StateWorking || s.TeamRole == model.RoleTeammate {
			continue
		}
		apiErr, ok, terr := dueAPIError(s, now, cfg.Backoff)
		if terr != nil {
			errs = append(errs, terr)
		}
		if !ok {
			continue
		}
		if autoContinueDue(msgs, s.ID, apiErr.At, cfg.MaxPerSession) {
			if err = e.sendContinue(ctx, s, now); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// sendContinue stores the retry message for s and delivers it.
func (e *monitorEnv) sendContinue(ctx context.Context, s model.Session, now time.Time) error {
	// shortcut: two monitors at once could both create the message; one monitor runs at a time.
	m, err := e.st.CreateMessage(ctx, model.Message{
		Text: autoContinueText, Kind: model.KindInstruction, Sender: model.SenderUser, RoutedBy: model.RoutedAddress,
		Status: model.MsgQueued, CreatedAt: now, TargetSession: s.ID, TargetTask: s.TaskID, TargetRepo: s.Repo,
	})
	if err != nil {
		return err
	}
	if _, err = deliver.Message(ctx, e.st, e.tmuxFor(s.Socket), e.log, m.ID, now); err != nil {
		e.log.Warn("monitor: auto-continue delivery failed", "session", s.ID, "err", sanitize.Line(err.Error(), 200))
	}
	return nil
}

// autoContinueDue reports whether session may be retried for the error at
// errAt: fewer than max retries so far, and none since that error (a retry
// still queued counts, so a busy pane is not given a second one).
func autoContinueDue(msgs []model.Message, session string, errAt time.Time, limit int) bool {
	n := 0
	for _, m := range msgs {
		if m.TargetSession != session || !strings.HasPrefix(m.Text, autoContinueText) {
			continue
		}
		if n++; n >= limit || m.CreatedAt.After(errAt) {
			return false
		}
	}
	return true
}

// dueAPIError is s's last-turn API error when it can be retried and the
// backoff has passed.
func dueAPIError(s model.Session, now time.Time, backoff time.Duration) (transcript.APIError, bool, error) {
	e, found, err := transcript.LastAPIError(s.TranscriptPath, 0)
	return e, err == nil && found && e.Retryable() && !now.Before(e.At.Add(backoff)), err
}
