package main

import (
	"context"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// costWithRollups gives the cost rises of since..now a history past the cost samples (24 hours in detail, one
// total per session after): a finished (day, session) with a rolled-up cost counts once, at noon of its UTC day,
// instead of its sample rises, which pile an old session's whole total on its last day.
func costWithRollups(ctx context.Context, st *store.Store, rises []model.CostSample, since, now time.Time) ([]model.CostSample, error) {
	rolls, err := st.Rollups(ctx, since, now.UTC().Truncate(oneDay))
	if err != nil {
		return nil, err
	}
	rolled := map[string]bool{}
	var out []model.CostSample
	for _, r := range rolls {
		if r.CostUSD > 0 {
			rolled[store.RollupKey(r.Day, r.SessionID)] = true
			out = append(out, model.CostSample{At: r.Day.Add(oneDay / 2), SessionID: r.SessionID, CostUSD: r.CostUSD})
		}
	}
	for _, c := range rises {
		if !rolled[store.RollupKey(c.At, c.SessionID)] {
			out = append(out, c)
		}
	}
	return out, nil
}
