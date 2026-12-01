package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/decision"
	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/precedent"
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
	registerWebScreen(webScreen{
		Name: "decision", Path: "/decisions/{id}", Title: "Decision", Tmpl: webTmpl("decision"), Page: webDecisionOne,
		Writes: map[string]webWrite{
			"same":   {Prepare: webDecisionSamePrepare, Run: webDecisionSameRun},
			"answer": {Prepare: webDecisionAnswerPrepare, Run: webDecisionAnswerRun},
		},
	})
}

type servewebDecision struct{ ID, Status, Scope, Date, Reuse, Asked, Question, Answer string }

// servewebWaiting is an open decision on the list: the ones that need the owner.
type servewebWaiting struct {
	ID, Mode, Age, Question string
	Blocking                bool
}

type servewebDecisions struct {
	Summary string
	Waiting []servewebWaiting
	Rows    []servewebDecision
	// Reused and AskedAny hide a column that is nothing on every row.
	Reused, AskedAny bool
}

func webDecisions(w *serveWeb, c *webCtx) (any, error) {
	rows, sum, err := w.Store.DecisionLog(c.Ctx, store.DecisionLogQuery{})
	p := servewebDecisions{Summary: ui.DecisionLogSummaryLine(sum)}
	for _, r := range rows[:min(len(rows), servewebRowCap)] {
		p.Rows = append(p.Rows, servewebDecision{
			servewebText(r.ID, 20), servewebText(ui.DecisionLogStatus(r), 30), servewebText(r.Scope, 10), r.CreatedAt.UTC().Format("2006-01-02"),
			ui.DecisionLogReuse(r, c.Now), fmt.Sprint(r.AskedAgain), servewebText(r.Question, servewebTextLimit), servewebText(r.Answer, servewebTextLimit),
		})
	}
	slices.SortStableFunc(p.Rows, func(a, b servewebDecision) int { return cmp.Compare(b2i(b.Status == "open"), b2i(a.Status == "open")) })
	for _, r := range p.Rows {
		p.Reused, p.AskedAny = p.Reused || r.Reuse != "0", p.AskedAny || r.Asked != "0"
	}
	if err != nil {
		return p, err
	}
	open, err := w.Store.ListDecisions(c.Ctx, store.DecisionFilter{Statuses: []model.DecisionStatus{model.StatusOpen}})
	for _, d := range open[:min(len(open), servewebRowCap)] {
		p.Waiting = append(p.Waiting, servewebWaiting{
			ID: servewebText(d.ID, 20), Mode: string(d.Mode), Blocking: d.Mode == model.ModeBlocking, Age: ui.Age(d.CreatedAt, c.Now),
			Question: servewebText(d.Question, servewebTextLimit),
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
	Repo, RepoShort, Session, SessionName    string // RepoShort is Repo cut in the middle; Repo shows on hover
	Question, Context                        string
	Options                                  []webDecisionOption
	Recommendation, Rationale                string
	Answer, AnswerReasoning, AnsweredVia     string
	Created, Answered, Confirmed, Superseded string
	SupersededBy, Precedent                  string
	DiffersFrom, DiffersWhy, Reuse           string
	Assumption                               string
	Open                                     bool
	Related                                  []webDecisionRelated
}

// webDecisionRelated is a past decision on a similar question and its answer.
type webDecisionRelated struct{ ID, Question, Answer string }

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
	if s, ok, gerr := w.Store.GetSession(c.Ctx, d.SessionID); gerr == nil && ok { // a failed read keeps the id
		p.SessionName = sessionLabel(s)
	}
	p.Open = d.Status == model.StatusOpen
	rel, err := relatedDecisions(c.Ctx, w.Store, d)
	for _, r := range rel {
		p.Related = append(p.Related, webDecisionRelated{servewebText(r.ID, 20), servewebText(r.Question, servewebTextLimit), servewebText(r.Answer, servewebTextLimit)})
	}
	return p, err
}

// relatedDecisions is up to three past decisions on a question like d's, in
// d's scope, best first (precedent.Related). The owner reads them; they are
// never applied unseen.
func relatedDecisions(ctx context.Context, st *store.Store, d model.Decision) ([]model.Decision, error) {
	ds, err := st.SearchDecisions(ctx, store.PrecedentQuery{
		Text: d.Question, Repo: d.Repo, TaskID: d.TaskID, SessionID: d.SessionID, ExcludeID: d.ID, Limit: 10,
	})
	return precedent.Related(d.Question, ds), err
}

// webDecisionSameAnswer is open's answer "the same way" as past: the same
// option when open offers that key with that label, else the past answer's
// words as free text.
func webDecisionSameAnswer(open, past model.Decision) model.Answer {
	a := model.Answer{Reasoning: "Same answer as " + past.ID, Via: model.AnsweredSSH}
	same := func(o model.Option) bool { return o.Key == past.AnswerKey }
	i, j := slices.IndexFunc(open.Options, same), slices.IndexFunc(past.Options, same)
	if past.AnswerKey != "" && i >= 0 && j >= 0 && open.Options[i].Label == past.Options[j].Label {
		a.Key = past.AnswerKey
	} else {
		a.Text = past.Answer
	}
	return a
}

// webDecisionSameTickets are the open decision and the decided one the form names.
func webDecisionSameTickets(w *serveWeb, c *webCtx, f url.Values) (open, past model.Decision, err error) {
	open, found, err := w.Store.GetDecision(c.Ctx, f.Get("id"))
	if err == nil && (!found || open.Status != model.StatusOpen) {
		err = errors.New("that decision is not open")
	}
	if err != nil {
		return open, past, err
	}
	past, found, err = w.Store.GetDecision(c.Ctx, f.Get("from"))
	if err == nil && (!found || !decision.IsDecided(past.Status)) {
		err = errors.New("that past decision has no answer")
	}
	if err != nil {
		return open, past, err
	}
	// Only a decision the page offered: one of open's related decisions, in its scope.
	rel, err := relatedDecisions(c.Ctx, w.Store, open)
	if err == nil && !slices.ContainsFunc(rel, func(r model.Decision) bool { return r.ID == past.ID }) {
		err = errors.New("that past decision is not related to this one")
	}
	return open, past, err
}

func webDecisionSamePrepare(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	open, past, err := webDecisionSameTickets(w, c, f)
	if err != nil {
		return "", err
	}
	how := "as your words"
	if a := webDecisionSameAnswer(open, past); a.Key != "" {
		how = "as option " + servewebText(a.Key, 20)
	}
	return "Answer " + servewebText(open.ID, 20) + " with " + servewebText(past.Answer, servewebTextLimit) + ", the same as " + servewebText(past.ID, 20) +
		". The agent gets it " + how + ".", nil
}

func webDecisionSameRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	open, past, err := webDecisionSameTickets(w, c, f)
	if err != nil {
		return "", err
	}
	out, err := deliver.Answer(c.Ctx, w.Store, w.Tmux, w.Log, open.ID, webDecisionSameAnswer(open, past), c.Now)
	if err != nil {
		return "", err
	}
	return servewebText(open.ID+" answered: "+out.Decision.Answer, 300), nil
}

// webDecisionAnswerOf is the answer the form gives for the open decision it names:
// the words when filled (they win), else one of the options. It refuses a decision
// that is no longer open.
func webDecisionAnswerOf(w *serveWeb, c *webCtx, f url.Values) (model.Decision, model.Answer, error) {
	d, found, err := w.Store.GetDecision(c.Ctx, f.Get("id"))
	if err != nil {
		return d, model.Answer{}, err
	}
	if !found || d.Status != model.StatusOpen {
		return d, model.Answer{}, errors.New("that decision is not open")
	}
	a := model.Answer{
		Text: strings.TrimSpace(sanitize.Block(f.Get("text"), webDecisionBytes)), Via: model.AnsweredSSH,
		Reasoning: strings.TrimSpace(sanitize.Block(f.Get("why"), webDecisionBytes)),
	}
	if a.Text != "" {
		return d, a, nil
	}
	if !slices.ContainsFunc(d.Options, func(o model.Option) bool { return o.Key == f.Get("key") }) {
		return d, a, errors.New("pick an option or write an answer")
	}
	a.Key = f.Get("key")
	return d, a, nil
}

func webDecisionAnswerPrepare(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	d, a, err := webDecisionAnswerOf(w, c, f)
	if err != nil {
		return "", err
	}
	if a.Key == "" {
		return "Answer " + servewebText(d.ID, 20) + " with your words: " + servewebText(a.Text, servewebTextLimit) + ". The agent gets it as your words.", nil
	}
	i := slices.IndexFunc(d.Options, func(o model.Option) bool { return o.Key == a.Key })
	return "Answer " + servewebText(d.ID, 20) + " with " + servewebText(a.Key, 20) + ": " + servewebText(d.Options[i].Label, servewebTextLimit) +
		". The agent gets it as option " + servewebText(a.Key, 20) + ".", nil
}

func webDecisionAnswerRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	d, a, err := webDecisionAnswerOf(w, c, f)
	if err != nil {
		return "", err
	}
	out, err := deliver.Answer(c.Ctx, w.Store, w.Tmux, w.Log, d.ID, a, c.Now)
	if err != nil {
		return "", err
	}
	return servewebText(d.ID+" answered: "+out.Decision.Answer, 300), nil
}

func webDecisionView(d model.Decision, reuse int, last time.Time, asked int, now time.Time) webDecisionPage {
	p := webDecisionPage{
		ID: servewebText(d.ID, 20), Status: servewebText(string(d.Status), 30), Mode: string(d.Mode),
		Reversibility: string(d.Reversibility), Scope: string(d.Scope), Repo: servewebText(d.Repo, servewebTextLimit),
		Session: servewebText(d.SessionID, 20), Question: sanitize.Block(d.Question, webDecisionBytes),
		Context: sanitize.Block(d.Context, webDecisionBytes), Recommendation: servewebText(d.Recommendation, 40),
		Rationale: sanitize.Block(d.Rationale, webDecisionBytes), Answer: sanitize.Block(d.Answer, webDecisionBytes),
		AnswerReasoning: sanitize.Block(d.AnswerReasoning, webDecisionBytes), AnsweredVia: string(d.AnsweredVia),
		Created: webWhen(d.CreatedAt), Answered: webWhen(d.AnsweredAt), Confirmed: webWhen(d.ConfirmedAt),
		Superseded: webWhen(d.SupersededAt), SupersededBy: servewebText(d.SupersededBy, 20),
		Precedent: servewebText(d.PrecedentOf, 20), DiffersFrom: servewebText(d.DiffersFrom, 20),
		DiffersWhy: sanitize.Block(d.DiffersWhy, webDecisionBytes), Assumption: sanitize.Block(d.Assumption, webDecisionBytes),
		Reuse: fmt.Sprintf("reused %d", reuse),
	}
	p.RepoShort = servewebMiddle(p.Repo, 20)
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

// servewebMiddle keeps the first and last keep runes of s around an ellipsis,
// so a long project path shows its start and its end.
func servewebMiddle(s string, keep int) string {
	r := []rune(s)
	if len(r) <= 2*keep+1 {
		return s
	}
	return string(r[:keep]) + "…" + string(r[len(r)-keep:])
}

// webWhen is a timestamp for a page, empty when unset.
func webWhen(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04")
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
