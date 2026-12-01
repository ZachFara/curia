package main

import (
	"context"
	"errors"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// headInfo is what the web header and the tmux UI both show: the items
// needing the owner, the newest of them, today's spend and the current burn.
type headInfo struct {
	Decisions, Reviews int
	Newest             headItem // the newest item needing the owner; Kind is "" when none
	SpendToday, Burn   float64  // dollars, and dollars per hour over usage.BurnWindow
}

// headItem is one decision ("decision", ID, question) or review ("review", ID, task title).
type headItem struct{ Kind, ID, Title string }

// headData reads the counts and the spend. A failed read leaves its part
// empty and is joined into the error: a header must never break a page.
func headData(ctx context.Context, st *store.Store, now time.Time) (headInfo, error) {
	var h headInfo
	var at time.Time
	ds, derr := st.ListDecisions(ctx, store.DecisionFilter{Statuses: []model.DecisionStatus{model.StatusOpen}})
	if h.Decisions = len(ds); h.Decisions > 0 {
		last := ds[len(ds)-1]
		h.Newest, at = headItem{"decision", last.ID, last.Question}, last.CreatedAt
	}
	rs, rerr := st.ListReviews(ctx, store.ReviewFilter{Statuses: []model.ReviewStatus{model.ReviewPending}})
	for _, r := range rs { // same rule as the Review list: a dropped task's review is not shown
		if t, found, terr := st.GetTask(ctx, r.TaskID); terr == nil && found && t.Status != model.TaskDropped {
			h.Reviews++
			if r.CreatedAt.After(at) {
				h.Newest, at = headItem{"review", r.ID, t.Title}, r.CreatedAt
			}
		}
	}
	var serr error
	h.SpendToday, h.Burn, serr = headSpend(ctx, st, now)
	return h, errors.Join(derr, rerr, serr)
}

// headSpend is today's spend (since local midnight) and the burn of the last
// BurnWindow in dollars per hour, from the same samples as Charts.
func headSpend(ctx context.Context, st *store.Store, now time.Time) (today, burn float64, err error) {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	h, err := usageHistogram(ctx, st, now, usageHistOpts{By: "task", Since: max(now.Sub(midnight), time.Minute)})
	if err != nil {
		return 0, 0, err
	}
	for _, r := range h.Rows {
		today += r.Value
	}
	cost, err := st.CostSince(ctx, now.Add(-usage.BurnWindow))
	if err != nil {
		return 0, 0, err
	}
	for _, v := range usage.Burns(cost, now) {
		burn += v
	}
	return today, burn, nil
}
