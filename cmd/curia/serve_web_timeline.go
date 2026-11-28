package main

import (
	"github.com/ZachFara/curia/internal/store"
)

func init() {
	registerWebScreen(webScreen{
		Name: "timeline", Path: "/timeline", Title: "Timeline", Order: 60, Tmpl: webTmpl("timeline"),
		Page: webTimeline, Panels: map[string]webData{"main": webTimeline},
	})
}

type servewebEvent struct{ At, Who, Kind, Line string }

func webTimeline(w *serveWeb, c *webCtx) (any, error) {
	evs, err := w.Store.Timeline(c.Ctx, store.TimelineQuery{Since: c.Now.Add(-servewebSince), Limit: servewebRowCap})
	var out []servewebEvent
	for _, e := range evs {
		line := servewebText(e.Line, servewebTextLimit)
		if e.Kind == "turn_end" { // the agent's last words come from its transcript
			line = "turn ended"
		}
		out = append(out, servewebEvent{e.At.UTC().Format("01-02 15:04:05"), servewebText(timelineWho(e), 12), servewebText(e.Kind, 30), line})
	}
	return out, err
}
