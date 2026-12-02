package main

import (
	"context"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// costStackData is the cost per day for the last stackDays days, split by
// task or session (by): the day totals, each key's days, and the stackTop
// dearest keys. The web panel and the tmux Charts view both draw from it.
// keep, when set, counts only the sessions it accepts.
func costStackData(ctx context.Context, st *store.Store, now time.Time, by string, keep func(model.Session) bool) (total []usage.Bucket, per map[string][]usage.Bucket, keys []string, err error) {
	since := now.Add(-(stackDays - 1) * 24 * time.Hour) // today and the 13 days before it, the first partly
	cost, err := st.CostSince(ctx, since)
	if err != nil {
		return nil, nil, nil, err
	}
	sessions, err := st.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, nil, nil, err
	}
	taskOf := map[string]string{}
	for _, s := range sessions {
		taskOf[s.ID] = s.TaskID
	}
	rises, err := costWithRollups(ctx, st, usage.CostRises(costKept(cost, sessions, keep), now), since, now)
	if err != nil {
		return nil, nil, nil, err
	}
	total, per, err = usage.CostSplitRises(rises, taskOf, by, "day", since, now)
	if err != nil {
		return nil, nil, nil, err
	}
	return total, per, usage.TopKeys(per, stackTop), nil
}

// costKept drops the samples of the sessions keep refuses (an unknown session
// is a zero Session); a nil keep keeps them all.
func costKept(cost []model.CostSample, sessions []model.Session, keep func(model.Session) bool) []model.CostSample {
	if keep == nil {
		return cost
	}
	byID := make(map[string]model.Session, len(sessions))
	for _, s := range sessions {
		byID[s.ID] = s
	}
	return slices.DeleteFunc(cost, func(c model.CostSample) bool { return !keep(byID[c.SessionID]) })
}
