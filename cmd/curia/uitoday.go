package main

import (
	"context"
	"errors"

	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

// uiTodaySource is the tmux UI's Today view over the data the web page uses
// (todayData). Only the away card is shown: the gap card is per web device.
type uiTodaySource struct {
	st      *store.Store
	refused error // the user-only guard's refusal; dismissing marks the card seen
}

func (s uiTodaySource) Today(ctx context.Context) (ui.TodayData, error) {
	now := clock()
	info, err := todayData(ctx, s.st, now)
	d := ui.TodayData{Running: info.Working, InProgress: info.Lists.inProgress, UpNext: info.Lists.upNext, Done: info.Lists.doneSince}
	card, cerr := todayAwayCard(ctx, s.st)
	if card != nil {
		d.Card = &ui.TodayCard{ID: card.ID, Text: card.Text}
	}
	return d, errors.Join(err, cerr)
}

func (s uiTodaySource) Dismiss(ctx context.Context, _ string) error {
	if s.refused != nil {
		return s.refused
	}
	run, ok, err := s.st.UnshownAway(ctx)
	if err != nil || !ok {
		return err
	}
	return s.st.MarkAwayShown(ctx, run.ID, clock())
}
