package main

import (
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/decision"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

// webDecisionBytes bounds the ticket text on the decision page (decision 0045).
const webDecisionBytes = 8 << 10

func init() {
	registerWebScreen(webScreen{
		Name: "decisions", Path: "/decisions", Title: "Decisions", Order: 70, Tmpl: webTmpl("decisions"),
		Page: webDecisions, Panels: map[string]webData{"main": webDecisions},
	})
	// No nav entry: one decision, reached from the decisions list.
	registerWebScreen(webScreen{Name: "decision", Path: "/decisions/{id}", Title: "Decision", Tmpl: webTmpl("decision"), Page: webDecisionOne})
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

type webDecisionOption struct {
	Key, Label, Tradeoffs string
	Recommended           bool
}

// webDecisionPage is the decision screen. Ticket text is sanitized with
// sanitize.Block (line breaks kept, bounded), and the template escapes it.
type webDecisionPage struct {
	Missing                                  string // why there is nothing to show
	ID, Status, Mode, Reversibility, Scope   string
	Repo, Session, SessionName               string
	Question, Context                        string
	Options                                  []webDecisionOption
	Recommendation, Rationale                string
	Answer, AnswerReasoning, AnsweredVia     string
	Created, Answered, Confirmed, Superseded string
	SupersededBy, Precedent                  string
	DiffersFrom, DiffersWhy, Reuse           string
	Assumption                               string
}

func webDecisionOne(w *serveWeb, c *webCtx) (any, error) {
	if !decision.ValidID(c.Param) {
		return webDecisionPage{Missing: "not a decision id"}, nil
	}
	d, found, err := w.Store.GetDecision(c.Ctx, c.Param)
	if err != nil {
		return nil, err
	}
	if !found {
		return webDecisionPage{Missing: "no such decision"}, nil
	}
	reuse, last, asked, err := w.Store.DecisionUse(c.Ctx, d.ID)
	if err != nil {
		return nil, err
	}
	p := webDecisionView(d, reuse, last, asked, c.Now)
	p.SessionName = shortSessionID(d.SessionID)
	if s, ok, err := w.Store.GetSession(c.Ctx, d.SessionID); err == nil && ok { // a failed read keeps the id
		p.SessionName = sessionLabel(s)
	}
	return p, nil
}

func webDecisionView(d model.Decision, reuse int, last time.Time, asked int, now time.Time) webDecisionPage {
	p := webDecisionPage{
		ID: servewebText(d.ID, 20), Status: servewebText(string(d.Status), 30), Mode: string(d.Mode),
		Reversibility: string(d.Reversibility), Scope: string(d.Scope), Repo: servewebText(d.Repo, servewebTextLimit),
		Session: servewebText(d.SessionID, 20), Question: sanitize.Block(d.Question, webDecisionBytes),
		Context: sanitize.Block(d.Context, webDecisionBytes), Recommendation: servewebText(d.Recommendation, 40),
		Rationale: sanitize.Block(d.Rationale, webDecisionBytes), Answer: servewebText(d.Answer, servewebTextLimit),
		AnswerReasoning: sanitize.Block(d.AnswerReasoning, webDecisionBytes), AnsweredVia: string(d.AnsweredVia),
		Created: webWhen(d.CreatedAt), Answered: webWhen(d.AnsweredAt), Confirmed: webWhen(d.ConfirmedAt),
		Superseded: webWhen(d.SupersededAt), SupersededBy: servewebText(d.SupersededBy, 20),
		Precedent: servewebText(d.PrecedentOf, 20), DiffersFrom: servewebText(d.DiffersFrom, 20),
		DiffersWhy: sanitize.Block(d.DiffersWhy, webDecisionBytes), Assumption: sanitize.Block(d.Assumption, webDecisionBytes),
		Reuse: fmt.Sprintf("reused %d", reuse),
	}
	if reuse > 0 {
		p.Reuse += " (last " + ui.Age(last, now) + " ago)"
	}
	p.Reuse += fmt.Sprintf("; asked again %d times", asked)
	for _, o := range d.Options {
		p.Options = append(p.Options, webDecisionOption{
			Key: servewebText(o.Key, 20), Label: servewebText(o.Label, servewebTextLimit),
			Tradeoffs: servewebText(o.Tradeoffs, servewebTextLimit), Recommended: o.Key == d.Recommendation,
		})
	}
	return p
}

// webWhen is a timestamp for a page, empty when unset.
func webWhen(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04")
}
