package main

import (
	"fmt"
	"net/url"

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
	d, err := headData(c.Ctx, w.Store, c.Now)
	if err != nil {
		w.Log.Warn("serve: web header", "err", err)
	}
	if d.Decisions > 0 {
		h.Badges["/decisions"] = d.Decisions
	}
	if d.Reviews > 0 {
		h.Badges["/review"] = d.Reviews
	}
	switch n := d.Newest; n.Kind {
	case "decision":
		h.Title, h.Path = servewebText(n.Title, servewebTextLimit), "/decisions/"+url.PathEscape(n.ID)
	case "review":
		h.Title, h.Path = "Review: "+servewebText(n.Title, servewebTextLimit), "/review/"+url.PathEscape(n.ID)
	}
	h.Needs = d.Decisions + d.Reviews
	if items, ierr := w.inboxItems(c, false); ierr == nil && len(items) > 0 {
		h.Badges["/inbox"] = len(items)
	}
	if d.SpendToday != 0 || d.Burn != 0 { // nothing spent: no item
		h.Spend = fmt.Sprintf("%s today · %s/h now", usage.CostCell(d.SpendToday, true), usage.CostCell(d.Burn, true))
	}
	return h
}
