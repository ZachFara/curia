package main

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"
)

// longRunners are the sessions whose agent time in the window is above the 95th
// percentile of all sessions' (MIT-634): one overnight run can set the scale of a
// whole chart. A failed read hides none.
func (w *serveWeb) longRunners(ctx context.Context, f chartFilter) map[string]bool {
	act := w.Activity
	items, err := activityItems(ctx, w.Store, f.Now, f.Since, activityRulesFor(act.Rules), max(cmp.Or(act.IdleCap, 15*time.Minute), time.Minute), act.TaskTypes, activityOpts{})
	if err != nil {
		return nil
	}
	return longRunnersOf(items)
}

func longRunnersOf(items []activityItem) map[string]bool {
	if len(items) == 0 {
		return nil
	}
	ds := make([]time.Duration, len(items))
	for i, it := range items {
		ds[i] = it.agent
	}
	slices.Sort(ds)
	cut := ds[int(math.Ceil(0.95*float64(len(ds))))-1]
	out := map[string]bool{}
	for _, it := range items {
		if it.agent > cut {
			out[it.s.ID] = true
		}
	}
	return out
}
