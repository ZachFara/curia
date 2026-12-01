package main

import (
	"context"
	"time"

	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// costStackData is the cost per day for the last stackDays days, split by
// task or session (by): the day totals, each key's days, and the stackTop
// dearest keys. The web panel and the tmux Charts view both draw from it.
func costStackData(ctx context.Context, st *store.Store, now time.Time, by string) (total []usage.Bucket, per map[string][]usage.Bucket, keys []string, err error) {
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
	total, per, err = usage.CostSplit(cost, taskOf, by, "day", since, now)
	if err != nil {
		return nil, nil, nil, err
	}
	return total, per, usage.TopKeys(per, stackTop), nil
}
