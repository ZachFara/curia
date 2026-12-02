package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The quality tab of /charts: session health, review results, rework, taste match.

func init() {
	registerChartTab(chartTab{Key: "quality", Title: "Quality", Order: 50, Tmpl: "tab-quality", Build: qualityBuild})
}

type qualityView struct {
	Health qHealth
	Review qReview
	Rework qRework
	Taste  qTaste
}

func qualityBuild(ctx context.Context, w *serveWeb, f chartFilter) (any, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	sessions, err := w.Store.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	tasks, err := w.Store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, err
	}
	in := qualityIn{f: f, kinds: cfg.Activity.TaskTypes, sess: map[string]model.Session{}, task: map[string]model.Task{}}
	for _, s := range sessions {
		in.sess[s.ID] = s
	}
	for _, t := range tasks {
		in.task[t.ID] = t
	}
	var v qualityView
	if v.Health, err = qualityHealth(ctx, w, in, cfg.Activity); err != nil {
		return nil, err
	}
	if v.Review, err = qualityReviews(ctx, w, in); err != nil {
		return nil, err
	}
	v.Rework = qualityRework(ctx, v.Review.merged, f.Now)
	v.Taste, err = qualityTaste(ctx, w, in)
	return v, err
}

// qualityIn is what every chart of the tab looks sessions and tasks up in.
type qualityIn struct {
	f     chartFilter
	kinds []string
	sess  map[string]model.Session
	task  map[string]model.Task
}

// who is the project, model and task kind of a piece of work; ok is false when the filter drops it.
func (in qualityIn) who(sessionID, taskID, repo string) (project, mdl, kind string, ok bool) {
	s, t := in.sess[sessionID], in.task[taskID]
	project, mdl = cmp.Or(s.Repo, t.Repo, repo), cmp.Or(s.Model, t.AgentModel)
	kind = usage.ActivityTaskType(cmp.Or(s.Branch, t.Branch), in.kinds)
	f := in.f
	ok = (f.Project == "" || project == f.Project) && (f.Model == "" || mdl == f.Model) && (f.Kind == "" || kind == f.Kind)
	return
}

// ---- session health ----

type qDot struct {
	X, Y, R            float64
	Class, Href, Title string
}

type qTick struct {
	Pos   float64
	Label string
}

type qBad struct{ Label, Grade, Why, Cost, Href string }

type qCount struct {
	Grade string
	N     int
}

type qHealth struct {
	Dots           []qDot
	XTicks, YTicks []qTick
	Bad            []qBad
	Counts         []qCount
	Finding        string
}

type qSession struct {
	ID, Label string
	Grade     string
	Why       []string
	Cost      float64
	Active    time.Duration
	Prompts   int
}

const (
	qW, qH  = 640.0, 300.0
	qL, qB  = 52.0, 30.0
	qMaxBad = 15
	qMaxDot = 12.0
)

func qualityHealth(ctx context.Context, w *serveWeb, in qualityIn, act config.Activity) (qHealth, error) {
	f := in.f
	items, err := activityItems(ctx, w.Store, f.Now, f.Since, activityRulesFor(act.Rules), max(act.IdleCap, time.Minute), act.TaskTypes, activityOpts{})
	if err != nil {
		return qHealth{}, err
	}
	evs, err := w.Store.ActivityEvents(ctx, f.Since, "")
	if err != nil {
		return qHealth{}, err
	}
	cost, err := usageHistogram(ctx, w.Store, f.Now, usageHistOpts{By: "session", Since: f.Window, Keep: f.sessionWanted})
	if err != nil {
		return qHealth{}, err
	}
	// A session older than the event retention has a cost but no events: it is graded on cost alone.
	usd, active, ints, prompts := map[string]float64{}, map[string]time.Duration{}, map[string]int{}, map[string]int{}
	ids := map[string]bool{}
	for _, r := range cost.Rows {
		usd[r.Key], ids[r.Key] = r.Value, true
	}
	for _, it := range items {
		if f.sessionWanted(it.s) {
			active[it.s.ID], ints[it.s.ID], ids[it.s.ID] = it.agent, ownerInterrupts(evs[it.s.ID]), true
		}
	}
	for id := range ids {
		for _, e := range evs[id] {
			if e.Kind == model.UserPromptSubmit && e.Agent == "" && !message.SystemTurn(e.Prompt) {
				prompts[id]++
			}
		}
	}
	rows := make([]qSession, 0, len(ids))
	for id := range ids {
		g, why := usage.SessionSize(usd[id], active[id], prompts[id], ints[id])
		rows = append(rows, qSession{id, qualitySessionLabel(in.sess, id), g, why, usd[id], active[id], prompts[id]})
	}
	return qualityHealthOf(rows), nil
}

// qualitySessionLabel names a session as the other pages do, never by its raw id.
func qualitySessionLabel(sess map[string]model.Session, id string) string {
	if s, ok := sess[id]; ok {
		if s.Repo == "" && s.Cwd != "" { // no repo: the folder it ran in beats "session 13a54792"
			s.Repo = s.Cwd
		}
		return sessionLabelAt(s)
	}
	return shortSessionID(id)
}

// qualityHealthOf lays the graded sessions out as a scatter (x active time, y cost, dot size owner messages)
// on square-root axes, so a few huge sessions do not squash the rest.
func qualityHealthOf(rows []qSession) qHealth {
	var h qHealth
	slices.SortFunc(rows, func(a, b qSession) int { return cmp.Or(cmp.Compare(b.Cost, a.Cost), cmp.Compare(a.ID, b.ID)) })
	maxX, maxY, n := time.Minute, 1.0, map[string]int{}
	for _, r := range rows {
		maxX, maxY = max(maxX, r.Active), max(maxY, r.Cost)
		n[r.Grade]++
	}
	for _, g := range usage.SizeGrades {
		h.Counts = append(h.Counts, qCount{g, n[g]})
	}
	px := func(d time.Duration) float64 { return qL + math.Sqrt(float64(d)/float64(maxX))*(qW-qL-40) } // 40: room for the last tick's label
	py := func(c float64) float64 { return qH - qB - math.Sqrt(c/maxY)*(qH-qB-14) }
	for _, r := range rows {
		cls := "ok"
		href := "/code/" + url.PathEscape(r.ID)
		if usage.SizeUnhealthy(r.Grade) {
			cls = map[string]string{"L": "warn", "XL": "bad"}[r.Grade]
			h.Bad = append(h.Bad, qBad{servewebText(r.Label, 40), r.Grade, strings.Join(r.Why, "; "), usage.CostCell(r.Cost, true), href})
		}
		title := fmt.Sprintf("%s: size %s, $%.2f, %s active, %d owner messages", r.Label, r.Grade, r.Cost, usage.ActivityDuration(r.Active), r.Prompts)
		if len(r.Why) > 0 {
			title += "\n" + strings.Join(r.Why, "\n")
		}
		h.Dots = append(h.Dots, qDot{px(r.Active), py(r.Cost), 3 + min(float64(r.Prompts), qMaxDot-3), cls, href, servewebText(title, 400)})
	}
	for _, p := range []float64{0, .0625, .25, 1} { // square-root axis: ticks at 0, 1/4, 1/2 and all of the span
		h.XTicks = append(h.XTicks, qTick{px(time.Duration(p * float64(maxX))), usage.ActivityDuration(time.Duration(p * float64(maxX)))})
		h.YTicks = append(h.YTicks, qTick{py(p * maxY), fmt.Sprintf("$%.0f", p*maxY)})
	}
	h.Bad = h.Bad[:min(len(h.Bad), qMaxBad)]
	if len(rows) > 0 {
		h.Finding = fmt.Sprintf("%d of %d sessions were large (L or XL).", n["L"]+n["XL"], len(rows))
	}
	return h
}

// qMinN is how many reviews or merges a Quality panel needs before it draws charts.
const qMinN = 3

// ---- review results ----

type qReview struct {
	Groups  []qGroup // by model, project, task kind
	Back    []qBack  // newest sent-back reviews
	Finding string
	Few     string // fewer than 3 closed reviews: one muted line instead of the charts
	merged  []qMerged
}

type qGroup struct {
	Name string
	Rows []qRow
}

type qRow struct {
	Label, Href      string
	Approved, Back   int
	ApprovedW, BackW float64 // percent of the widest row
}

type qBack struct{ Label, Note, Href string }

// qMerged is a merged review the rework chart measures.
type qMerged struct {
	Repo, Model, Head string
	From, At          time.Time
}

func qualityReviews(ctx context.Context, w *serveWeb, in qualityIn) (qReview, error) {
	rs, err := w.Store.ListReviews(ctx, store.ReviewFilter{})
	if err != nil {
		return qReview{}, err
	}
	var out qReview
	by := [3]map[string]*qRow{{}, {}, {}}
	for _, r := range slices.Backward(rs) { // newest first
		back := r.Status == model.ReviewChanges
		if !back && r.Status != model.ReviewApproved && r.Status != model.ReviewMerged || r.ClosedAt.Before(in.f.Since) {
			continue
		}
		t := in.task[r.TaskID]
		project, mdl, kind, ok := in.who(r.SessionID, r.TaskID, t.Repo)
		if !ok {
			continue
		}
		out.add(r, t, by, [3][2]string{{mdl, webModelName(mdl)}, {project, servewebText(ui.RepoName(project), 40)}, {kind, cmp.Or(kind, "other")}}, back)
	}
	var ap, bk int
	for i, name := range []string{"By model", "By project", "By task kind"} {
		g := qGroupOf(name, by[i])
		if i == 0 {
			for _, r := range g.Rows {
				ap, bk = ap+r.Approved, bk+r.Back
			}
		}
		out.Groups = append(out.Groups, g)
	}
	if n := ap + bk; n > 0 && n < qMinN {
		out.Few = fmt.Sprintf("%d of %d reviews were sent back. Too few to chart: it needs %d.", bk, n, qMinN)
	} else if n > 0 {
		out.Finding = fmt.Sprintf("%d of %d reviews were sent back (%d%%).", bk, ap+bk, 100*bk/(ap+bk))
	}
	return out, nil
}

// qTally counts one review in a row, making the row when r is nil.
func qTally(r *qRow, label string, back bool) *qRow {
	if r == nil {
		r = &qRow{Label: label, Href: "/review"}
	}
	if back {
		r.Back++
	} else {
		r.Approved++
	}
	return r
}

// qGroupOf is the rows, busiest first, with bar widths relative to the busiest.
func qGroupOf(name string, m map[string]*qRow) qGroup {
	g := qGroup{Name: name}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		g.Rows = append(g.Rows, *m[k])
	}
	slices.SortStableFunc(g.Rows, func(a, b qRow) int { return cmp.Compare(b.Approved+b.Back, a.Approved+a.Back) })
	widest := 1
	for _, r := range g.Rows {
		widest = max(widest, r.Approved+r.Back)
	}
	for j := range g.Rows {
		g.Rows[j].ApprovedW = 100 * float64(g.Rows[j].Approved) / float64(widest)
		g.Rows[j].BackW = 100 * float64(g.Rows[j].Back) / float64(widest)
	}
	return g
}

// ---- taste match ----

type qTaste struct {
	Topics  []qTopic
	Weeks   []string // column labels, newest last
	Finding string
}

type qTopic struct {
	Name        string
	Total, Over int
	Rate        int // percent overruled
	Cells       []qCell
	Hint        bool   // overruled often: suggest a rule
	HintHref    string // the newest overruled decision
	newest      time.Time
}

type qCell struct {
	Total, Over int
	Title       string
	Level       int // 0 = no decisions (empty cell), else 1..4 by overrule share
}

const (
	qWeeks     = 8
	qHintOver  = 3
	qHintRate  = 40
	qTopicsMax = 12
)

// tasteOverruled reports that the owner chose differently from the recommendation.
func tasteOverruled(d model.Decision) bool {
	return d.Status == model.StatusOverridden || d.AnswerKey != "" && d.Recommendation != "" && d.AnswerKey != d.Recommendation
}

func qualityTaste(ctx context.Context, w *serveWeb, in qualityIn) (qTaste, error) {
	ds, err := w.Store.ListDecisions(ctx, store.DecisionFilter{Statuses: []model.DecisionStatus{model.StatusAnswered, model.StatusConfirmed, model.StatusOverridden}})
	if err != nil {
		return qTaste{}, err
	}
	var kept []model.Decision
	for _, d := range ds {
		if _, _, _, ok := in.who(d.SessionID, d.TaskID, d.Repo); ok && d.Recommendation != "" && !d.AnsweredAt.Before(in.f.Since) {
			kept = append(kept, d)
		}
	}
	return tasteOf(kept, in.f.Now), nil
}

// tasteOf counts the decisions per tag and week (the last qWeeks).
func tasteOf(ds []model.Decision, now time.Time) qTaste {
	var t qTaste
	topics := map[string]*qTopic{}
	for i := qWeeks - 1; i >= 0; i-- {
		t.Weeks = append(t.Weeks, now.AddDate(0, 0, -7*i).Format("Jan 2"))
	}
	var over int
	for _, d := range ds {
		bad := tasteOverruled(d)
		over += btoi(bad)
		tags := d.Tags
		if len(tags) == 0 {
			tags = []string{"untagged"}
		}
		for _, tag := range tags {
			if topics[tag] == nil {
				topics[tag] = &qTopic{Name: tag, Cells: make([]qCell, qWeeks)}
			}
			topics[tag].add(d, bad, qWeeks-1-int(now.Sub(d.AnsweredAt)/(7*24*time.Hour)))
		}
	}
	for _, p := range topics {
		p.finish(t.Weeks)
		t.Topics = append(t.Topics, *p)
	}
	slices.SortFunc(t.Topics, func(a, b qTopic) int {
		return cmp.Or(cmp.Compare(b.Over, a.Over), cmp.Compare(b.Rate, a.Rate), cmp.Compare(a.Name, b.Name))
	})
	t.Topics = t.Topics[:min(len(t.Topics), qTopicsMax)]
	if len(ds) > 0 {
		t.Finding = fmt.Sprintf("You chose differently from the recommendation in %d of %d decisions (%d%%).", over, len(ds), 100*over/len(ds))
	}
	return t
}

// add counts a decision answered wk weeks into the table (out of range: only the totals).
func (p *qTopic) add(d model.Decision, bad bool, wk int) {
	p.Total++
	if bad {
		p.Over++
		if d.AnsweredAt.After(p.newest) {
			p.newest, p.HintHref = d.AnsweredAt, "/decisions/"+url.PathEscape(d.ID)
		}
	}
	if wk >= 0 && wk < qWeeks {
		p.Cells[wk].Total++
		p.Cells[wk].Over += btoi(bad)
	}
}

func (p *qTopic) finish(weeks []string) {
	p.Rate = 100 * p.Over / p.Total
	p.Hint = p.Over >= qHintOver && p.Rate >= qHintRate
	for i := range p.Cells {
		c := &p.Cells[i]
		c.Title = fmt.Sprintf("%s, week of %s: %d decisions, %d overruled", p.Name, weeks[i], c.Total, c.Over)
		if c.Total > 0 {
			c.Level = 1 + 3*c.Over/c.Total
		}
	}
}

// add counts one closed review in the three groupings (model, project, kind) and the lists.
func (o *qReview) add(r model.Review, t model.Task, by [3]map[string]*qRow, keys [3][2]string, back bool) {
	for i, kl := range keys {
		by[i][kl[0]] = qTally(by[i][kl[0]], kl[1], back)
	}
	if back && len(o.Back) < qMaxBad {
		o.Back = append(o.Back, qBack{servewebText(r.TaskID+" "+t.Title, 60), servewebText(reviewsFirstLine(r.Notes), 100), "/review/" + url.PathEscape(r.ID)})
	}
	if project := keys[1][0]; r.Status == model.ReviewMerged && r.Head != "" && project != "" {
		o.merged = append(o.merged, qMerged{project, keys[0][0], r.Head, cmp.Or(t.LaunchedAt, r.CreatedAt), r.ClosedAt})
	}
}
