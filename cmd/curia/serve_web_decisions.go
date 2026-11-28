package main

import (
	"fmt"

	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

func init() {
	registerWebScreen(webScreen{
		Name: "decisions", Path: "/decisions", Title: "Decisions", Order: 70, Tmpl: webTmpl("decisions"),
		Page: webDecisions, Panels: map[string]webData{"main": webDecisions},
	})
}

type servewebDecision struct{ ID, Status, Scope, Date, Reuse, Asked, Question, Answer string }

type servewebDecisions struct {
	Summary string
	Rows    []servewebDecision
}

func webDecisions(w *serveWeb, c *webCtx) (any, error) {
	rows, sum, err := w.Store.DecisionLog(c.Ctx, store.DecisionLogQuery{})
	p := servewebDecisions{Summary: ui.DecisionLogSummaryLine(sum)}
	for _, r := range rows[:min(len(rows), servewebRowCap)] {
		p.Rows = append(p.Rows, servewebDecision{
			servewebText(r.ID, 20), servewebText(ui.DecisionLogStatus(r), 30), servewebText(r.Scope, 10), r.CreatedAt.UTC().Format("2006-01-02"),
			ui.DecisionLogReuse(r, c.Now), fmt.Sprint(r.AskedAgain), servewebText(r.Question, servewebTextLimit), servewebText(r.Answer, 60),
		})
	}
	return p, err
}
