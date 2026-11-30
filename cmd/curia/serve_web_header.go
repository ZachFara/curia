package main

import (
	"fmt"
	"net/url"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// The header's live part (MIT-452, MIT-464): count badges on the Decisions and
// Review tabs, the total needing the owner (on <body data-needs>, which the Mac
// app reads through app.js), and today's spend with the current burn. The
// layout renders it inline; the "header/bar" panel refreshes it on each beat.

func init() {
	registerWebScreen(webScreen{
		Name: "header", Path: "/header", Title: "Header", Tmpl: `{{define "body"}}{{template "panel-bar" .}}{{end}}`,
		Page: webHeadData, Panels: map[string]webData{"bar": webHeadData},
	})
}

// webHead is what the layout shows on every page.
type webHead struct {
	Needs  int
	Title  string         // newest item needing the owner, sanitized
	Path   string         // that item's page: a click on its notification opens it
	Badges map[string]int // nav path -> count; absent when zero
	Spend  string         // "$90.00 today · $12.00/h now"
}

func webHeadData(w *serveWeb, c *webCtx) (any, error) { return w.head(c), nil }

// head reads the counts and the spend. A failed read leaves its part empty: the
// header must never break a page.
func (w *serveWeb) head(c *webCtx) webHead {
	h := webHead{Badges: map[string]int{}}
	var at time.Time
	ds, err := w.Store.ListDecisions(c.Ctx, store.DecisionFilter{Statuses: []model.DecisionStatus{model.StatusOpen}})
	if err != nil {
		w.Log.Warn("serve: web header decisions", "err", err)
	}
	if len(ds) > 0 {
		h.Badges["/decisions"] = len(ds)
		last := ds[len(ds)-1]
		h.Title, h.Path, at = servewebText(last.Question, servewebTextLimit), "/decisions/"+url.PathEscape(last.ID), last.CreatedAt
	}
	rs, err := w.Store.ListReviews(c.Ctx, store.ReviewFilter{Statuses: []model.ReviewStatus{model.ReviewPending}})
	if err != nil {
		w.Log.Warn("serve: web header reviews", "err", err)
	}
	for _, r := range rs { // same rule as the Review list: a dropped task's review is not shown
		if t, found, terr := w.Store.GetTask(c.Ctx, r.TaskID); terr == nil && found && t.Status != model.TaskDropped {
			h.Badges["/review"]++
			if r.CreatedAt.After(at) {
				h.Title, h.Path, at = "Review: "+servewebText(t.Title, servewebTextLimit), "/review/"+url.PathEscape(r.ID), r.CreatedAt
			}
		}
	}
	h.Needs = h.Badges["/decisions"] + h.Badges["/review"]
	h.Spend = w.headSpend(c)
	return h
}

// headSpend is today's spend (since local midnight) and the burn of the last
// BurnWindow in dollars per hour, from the same samples as Charts.
func (w *serveWeb) headSpend(c *webCtx) string {
	midnight := time.Date(c.Now.Year(), c.Now.Month(), c.Now.Day(), 0, 0, 0, 0, c.Now.Location())
	h, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "task", Since: max(c.Now.Sub(midnight), time.Minute)})
	if err != nil {
		w.Log.Warn("serve: web header spend", "err", err)
		return ""
	}
	today := 0.0
	for _, r := range h.Rows {
		today += r.Value
	}
	cost, err := w.Store.CostSince(c.Ctx, c.Now.Add(-usage.BurnWindow))
	if err != nil {
		w.Log.Warn("serve: web header burn", "err", err)
		return ""
	}
	burn := 0.0
	for _, v := range usage.Burns(cost, c.Now) {
		burn += v
	}
	if today == 0 && burn == 0 {
		return "" // nothing spent: no item
	}
	return fmt.Sprintf("%s today · %s/h now", usage.CostCell(today, true), usage.CostCell(burn, true))
}
