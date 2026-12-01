package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/ui"
)

// heldSource is the dashboard's ui.HeldSource: the held messages of the web
// Say page (sayHeldMessages), sent or canceled through the say source's own
// Release and Undo. refused is the user guard's refusal, which stops a send.
type heldSource struct {
	st      *store.Store
	say     *saySource
	refused error
}

// newHeldSource builds the source the way `curia ui` builds the say source.
func newHeldSource(st *store.Store, tm tmux.Client, logger *slog.Logger, cfg config.Config, refused error) heldSource {
	return heldSource{st: st, say: sayNewSource(st, tm, logger, cfg, decideVia()), refused: refused}
}

func (h heldSource) List(ctx context.Context) ([]ui.HeldRow, error) {
	now := clock()
	held, err := sayHeldMessages(ctx, h.st, now)
	if err != nil {
		return nil, err
	}
	labels := map[string]string{}
	if cands, _, cerr := sayCandidates(ctx, h.st, now); cerr == nil {
		for _, c := range cands {
			labels[c.Ref] = c.Label
		}
	}
	out := make([]ui.HeldRow, len(held))
	for i, m := range held {
		ref := sayHeldRef(m)
		target := labels[ref]
		if target == "" {
			target = ref
		}
		out[i] = ui.HeldRow{ID: m.ID, Target: sanitize.Line(target, 120), Text: sanitize.Line(m.Text, message.MaxText), Why: sayHeldWhy(m)}
	}
	// MIT-555: messages scheduled from the Code composer wait here too (S-n; cancel only).
	list, err := h.st.ListSchedules(ctx, 200)
	for _, sc := range list {
		if sc.Status == "active" && strings.HasPrefix(sc.Target, "session:") {
			out = append(out, ui.HeldRow{ID: sc.ID, Target: sanitize.Line(sc.Target, 120), Text: sanitize.Line(sc.Text, message.MaxText), Why: "scheduled for " + sc.NextRun.Local().Format("15:04")})
		}
	}
	return out, err
}

func (h heldSource) Send(ctx context.Context, id string) (string, error) {
	if h.refused != nil {
		return "", h.refused
	}
	if scheduleID(id) {
		return "", errors.New(id + " is scheduled: it sends at its time; cancel it to stop it")
	}
	out, err := h.say.Release(context.WithoutCancel(ctx), id)
	if err != nil {
		return "", err
	}
	return sayOutcomeLine(out), nil
}

func (h heldSource) Cancel(ctx context.Context, id string) (string, error) {
	if scheduleID(id) {
		if err := h.st.UpdateScheduleStatus(ctx, id, []string{"active"}, "canceled", time.Time{}); err != nil {
			return "", err
		}
		return id + " canceled", nil
	}
	if err := h.say.Undo(ctx, id); err != nil {
		return "", err
	}
	return id + " canceled", nil
}
