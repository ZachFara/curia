package main

import (
	"path/filepath"
	"strings"

	"github.com/ZachFara/curia/internal/task"
)

func init() {
	registerWebScreen(webScreen{
		Name: "today", Path: "/", Title: "Today", Order: 10, Tmpl: webTmpl("today"),
		Page: webToday, Panels: map[string]webData{"main": webToday},
	})
}

type servewebTodayRow struct{ ID, Title, Repo, Status, Href string }

type servewebTodaySection struct {
	Heading string
	Rows    []servewebTodayRow
}

// webToday shows the three lists of `curia task today`, built by the same
// taskTodayOf; a row links to its pull request, else to its session.
func webToday(w *serveWeb, c *webCtx) (any, error) {
	cards, err := taskCards(c.Ctx, w.Store, c.Now)
	l := taskTodayOf(cards, c.Now.Add(-servewebSince))
	var out []servewebTodaySection
	for _, s := range []struct {
		head  string
		cards []task.Card
	}{{"In progress", l.inProgress}, {"Up next", l.upNext}, {"Done since yesterday", l.doneSince}} {
		sec := servewebTodaySection{Heading: s.head}
		for _, k := range s.cards[:min(len(s.cards), servewebColumnCap)] {
			href := ""
			if u := k.Review.PRURL; strings.HasPrefix(u, "https://") {
				href = servewebText(u, 300)
			} else if len(k.Sessions) > 0 {
				href = "/sessions#s-" + servewebText(k.Sessions[0].ID, 80)
			}
			sec.Rows = append(sec.Rows, servewebTodayRow{
				servewebText(k.Task.ID, 20), servewebText(k.Task.Title, servewebTextLimit),
				servewebText(filepath.Base(k.Task.Repo), 40), string(k.Status), href,
			})
		}
		out = append(out, sec)
	}
	return out, err
}
