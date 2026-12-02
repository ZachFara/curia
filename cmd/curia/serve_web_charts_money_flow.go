package main

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The money tab's flow charts: spend to outcome, the plan limit windows,
// spend over time with settings changes marked, and cold cache cost. They
// read the cost rises once (moneyData). Cost is pruned (store.CostKeep, then
// one reading per session for store.BaselineKeep), and each chart says what
// it can cover.

// coldGap is the pause after which a session's prompt cache has expired.
const coldGap = time.Hour

const costKeptNote = "Curia keeps cost in detail for 24 hours; each finished day's cost per session is then kept in the daily rollups. Days before the rollups began share the session's total by tokens (curia rollup-backfill), so they are an estimate."

// moneyData is what the flow charts read, fetched once.
type moneyData struct {
	f     chartFilter
	byID  map[string]model.Session
	rises []model.CostSample // every session's rises over the last max(window, 8 days)
	tasks []model.Task
	out   outcomes // commits on main and closed tickets
}

func (d *moneyData) wanted(c model.CostSample) bool { return d.f.sessionWanted(d.byID[c.SessionID]) }

// spendSince is the spend of the sessions keep accepts since since.
func (d *moneyData) spendSince(since time.Time, keep func(model.Session) bool) (usd float64) {
	for _, c := range d.rises {
		if !c.At.Before(since) && keep(d.byID[c.SessionID]) {
			usd += c.CostUSD
		}
	}
	return usd
}

func moneyFlows(ctx context.Context, w *serveWeb, f chartFilter, v moneyView, out outcomes) (any, error) {
	since := f.Now.Add(-max(f.Window, store.UsageKeep))
	cost, err := w.Store.CostSince(ctx, since)
	if err != nil {
		return nil, err
	}
	rises, err := costWithRollups(ctx, w.Store, usage.CostRises(cost, f.Now), since, f.Now)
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
	d := &moneyData{f: f, byID: map[string]model.Session{}, rises: rises, tasks: tasks}
	for _, s := range sessions {
		d.byID[s.ID] = s
	}
	d.out = out
	if v.Outcome, err = moneyOutcome(ctx, w, d); err != nil {
		return nil, err
	}
	if v.Limits, err = moneyLimits(ctx, w, d); err != nil {
		return nil, err
	}
	revs, err := w.Store.ConfigRevisions(ctx, 200)
	if err != nil {
		return nil, err
	}
	v.Spend = map[string]webSpend{"project": moneySpend(d, "project", revs), "model": moneySpend(d, "model", revs)}
	v.Cold = moneyCold(d, sessions)
	return v, nil
}

// ---- 1. spend to outcome ----

// webStage is one step of spend to outcome: a count, what a unit cost, and a link.
type webStage struct {
	Label, Value, Note, Href string
	Width                    int
}

// webOutcome is the funnel, the cost of work that delivered nothing, and the cost per merge to main by day.
type webOutcome struct {
	Stages    []webStage
	Abandoned webChart
	PerPR     webChart
	Note      string
}

func moneyOutcome(ctx context.Context, w *serveWeb, d *moneyData) (webOutcome, error) {
	// A ticket or task is delivered when Cairn closed it (at any time), Curia marked it done, or a review of it was approved.
	delivered := map[string]bool{}
	for k := range d.out.Closed {
		delivered[k] = true
	}
	for _, t := range d.tasks {
		delivered[t.ID] = delivered[t.ID] || t.Status == model.TaskDone
	}
	revs, err := w.Store.ListReviews(ctx, store.ReviewFilter{Statuses: []model.ReviewStatus{model.ReviewApproved, model.ReviewMerged}})
	if err != nil {
		return webOutcome{}, err
	}
	for _, r := range revs {
		delivered[r.TaskID] = true
	}
	o := webOutcome{
		Stages: d.outcomeStages(d.spendSince(d.f.Since, d.f.sessionWanted)),
		Note:   "Closed tickets are Cairn's Done, by when Cairn last changed them; merges are the commits on each repository's main line. A session belongs to the ticket its prompts or branch name mention.",
	}
	o.Abandoned = d.abandoned(delivered)
	o.PerPR = d.perMerge(d.out.Merges)
	return o, nil
}

// abandoned is the window's spend on sessions of a task that was dropped, or that ended without an approved or done task.
func (d *moneyData) abandoned(delivered map[string]bool) webChart {
	status := map[string]model.TaskStatus{}
	for _, t := range d.tasks {
		status[t.ID] = t.Status
	}
	by := map[string]float64{}
	for _, c := range d.rises {
		s := d.byID[c.SessionID]
		key := sessionTicket(s, d.out.Link)
		if c.At.Before(d.f.Since) || !d.f.sessionWanted(s) || key == "" || delivered[key] {
			continue
		}
		if status[key] == model.TaskDropped || s.State == model.StateEnded {
			by[s.ID] += c.CostUSD
		}
	}
	rows := make([]usage.HistRow, 0, len(by))
	var total float64
	for id, v := range by {
		rows = append(rows, usage.HistRow{Key: id, Value: v})
		total += v
	}
	slices.SortFunc(rows, func(a, b usage.HistRow) int { return cmp.Or(cmp.Compare(b.Value, a.Value), cmp.Compare(a.Key, b.Key)) })
	rows = rows[:min(len(rows), 8)]
	ch := webRowsChart("Cost of abandoned work, "+d.f.Span()+": "+usage.CostCell(total, true), rows,
		func(v float64) string { return usage.CostCell(v, true) },
		func(id string) string {
			if s, ok := d.byID[id]; ok {
				return sessionLabelAt(s)
			}
			return shortSessionID(id)
		}, webSessionHref)
	ch.Note = "Spend on sessions whose task was dropped, or that ended before their ticket was closed. Sessions with no ticket (none named in a prompt or branch) are not counted."
	return ch
}

// perMerge is the spend of each day with a merge to main, divided by that day's merges.
func (d *moneyData) perMerge(merged []time.Time) webChart {
	loc := d.f.Now.Location()
	day := func(t time.Time) string { return t.In(loc).Format("2006-01-02") }
	n, spend := map[string]int{}, map[string]float64{}
	for _, t := range merged {
		n[day(t)]++
	}
	for _, c := range d.rises {
		if !c.At.Before(d.f.Since) && d.wanted(c) {
			spend[day(c.At)] += c.CostUSD
		}
	}
	days := make([]string, 0, len(n))
	for k := range n {
		days = append(days, k)
	}
	slices.Sort(days)
	vals := make([]float64, len(days))
	for i, k := range days {
		vals[i] = spend[k] / float64(n[k])
	}
	bars := webBarsOf(days, vals, func(v float64) string { return usage.CostCell(v, true) })
	for i, k := range days {
		bars[i].Note = fmt.Sprintf("%d merged", n[k])
		bars[i].Hover = fmt.Sprintf("%s: %s per merge to main (%s spent, %d merged)", k, bars[i].Value, usage.CostCell(spend[k], true), n[k])
	}
	return webChart{Title: "Cost per merge to main by day, " + d.f.Span(), Note: "Each day's spend divided by that day's merges. " + costKeptNote, Bars: bars}
}

// ---- 2. plan limit windows ----

const limitWindow = 5 * time.Hour

// webLine is one limit window drawn as points (minutes into the window, then 100 minus the percent used).
type webLine struct {
	Points, Title string
	Current       bool
}

type webLimits struct {
	Lines []webLine
	Note  string
}

func moneyLimits(ctx context.Context, w *serveWeb, d *moneyData) (webLimits, error) {
	now := d.f.Now
	samples, err := w.Store.UsageSince(ctx, now.Add(-store.UsageKeep))
	if err != nil {
		return webLimits{}, err
	}
	by := map[time.Time][]model.UsageSample{}
	for _, s := range samples {
		if s.Window == model.WindowFiveHour && !s.ResetsAt.IsZero() {
			by[s.ResetsAt] = append(by[s.ResetsAt], s)
		}
	}
	ends := make([]time.Time, 0, len(by))
	for e := range by {
		ends = append(ends, e)
	}
	slices.SortFunc(ends, func(a, b time.Time) int { return a.Compare(b) })
	out := webLimits{Note: "Each line is one 5-hour limit window (percent of the limit used). The limit is the top edge. Window spend counts every project and is known only for the last 24 hours, because cost is not kept in detail longer."}
	loc := now.Location()
	for _, e := range ends {
		if len(by[e]) < 2 {
			continue
		}
		start := e.Add(-limitWindow)
		var pts []string
		peak := 0.0
		for _, s := range by[e] {
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", s.At.Sub(start).Minutes(), 100-min(s.UsedPct, 100)))
			peak = max(peak, s.UsedPct)
		}
		title := fmt.Sprintf("%s to %s: %.0f%% of the limit used", start.In(loc).Format("Jan 2 15:04"), e.In(loc).Format("15:04"), peak)
		if !start.Before(now.Add(-store.CostKeep)) {
			spend := d.spendSince(start, func(model.Session) bool { return true }) - d.spendSince(e, func(model.Session) bool { return true })
			title += ", " + usage.CostCell(spend, true) + " spent"
		} else {
			title += ", spend no longer kept"
		}
		out.Lines = append(out.Lines, webLine{Points: strings.Join(pts, " "), Title: title, Current: e.After(now)})
	}
	return out, nil
}

// ---- 3. spend over time by project or model ----

// webMark is a settings change drawn as a vertical line at x.
type webMark struct {
	X     int
	Title string
}

// webSpend is the stacked spend per day, split by project or model.
type webSpend struct {
	By     string
	Links  []servewebWindowLink
	Legend []webSeg
	Cols   []webCol
	Marks  []webMark
	W      int // the drawing's width in SVG units
	Note   string
}

func moneySpend(d *moneyData, by string, revs []store.ConfigRevision) webSpend {
	f := d.f
	since := f.Since
	name := func(s model.Session) string {
		if by == "model" {
			return webModelName(s.Model)
		}
		if s.Repo == "" {
			return "No project"
		}
		return ui.RepoName(s.Repo)
	}
	var all []usage.Bucket
	pts := map[string][]usage.Bucket{}
	for _, c := range d.rises {
		if c.At.Before(since) || !d.wanted(c) {
			continue
		}
		k := name(d.byID[c.SessionID])
		pts[k] = append(pts[k], usage.Bucket{Start: c.At, Value: c.CostUSD})
		all = append(all, usage.Bucket{Start: c.At, Value: c.CostUSD})
	}
	out := webSpend{By: by, Note: costKeptNote}
	total, err := usage.PointSeries(all, "day", since, f.Now)
	if err != nil {
		return out
	}
	per := map[string][]usage.Bucket{}
	for k, p := range pts {
		per[k], _ = usage.PointSeries(p, "day", since, f.Now)
	}
	keys := usage.TopKeys(per, stackTop)
	classes, legend := webStackLegend(keys, len(per) > len(keys))
	out.Legend, out.Cols, out.W = legend, webStackCols(total, per, keys, classes), len(total)*10
	step := (len(total) + 13) / 14
	for i := range out.Cols {
		if i%step != 0 {
			out.Cols[i].Label = ""
		}
	}
	out.Marks = spendMarks(total, revs, f.Now.Location())
	for _, o := range []string{"project", "model"} {
		out.Links = append(out.Links, servewebWindowLink{"by " + o, f.Href("money") + "&spend=" + o, o == by})
	}
	return out
}

// spendMarks is one mark per day (a column of total) with a settings change, hovering what changed.
func spendMarks(total []usage.Bucket, revs []store.ConfigRevision, loc *time.Location) []webMark {
	byDay := map[int][]string{}
	for _, r := range slices.Backward(revs) { // oldest first
		i := slices.IndexFunc(total, func(b usage.Bucket) bool { return !r.At.Before(b.Start) && r.At.Before(b.Start.AddDate(0, 0, 1)) })
		if i < 0 {
			continue
		}
		what := r.Key + ": " + servewebText(r.Old, 30) + " to " + servewebText(r.New, 30)
		if r.Key == "*" {
			what = "settings file edited"
		}
		byDay[i] = append(byDay[i], r.At.In(loc).Format("15:04")+" "+r.Actor+", "+what)
	}
	var out []webMark
	for i, l := range byDay {
		out = append(out, webMark{X: i*10 + 4, Title: total[i].Start.In(loc).Format("Jan 2") + " settings changed: " + strings.Join(l, "; ")})
	}
	slices.SortFunc(out, func(a, b webMark) int { return cmp.Compare(a.X, b.X) })
	return out
}

// ---- 4. cold cache cost ----

// webCold is the sessions whose cache would be rebuilt now, and the spend that followed past pauses.
type webCold struct {
	Risk, Pauses webChart
}

func moneyCold(d *moneyData, sessions []model.Session) webCold {
	f := d.f
	var risk []usage.HistRow
	tok := map[string]int64{}
	for _, s := range sessions {
		// A session quiet for a day is not running: its end was never recorded.
		if s.State != model.StateEnded && s.CacheRecacheTokens > 0 && f.sessionWanted(s) && s.UpdatedAt.After(f.Now.Add(-store.CostKeep)) {
			risk, tok[s.ID] = append(risk, usage.HistRow{Key: s.ID, Value: float64(s.CacheRecacheTokens)}), s.CacheRecacheTokens
		}
	}
	slices.SortFunc(risk, func(a, b usage.HistRow) int { return cmp.Or(cmp.Compare(b.Value, a.Value), cmp.Compare(a.Key, b.Key)) })
	label := func(id string) string {
		if s, ok := d.byID[id]; ok {
			return sessionLabelAt(s)
		}
		return shortSessionID(id)
	}
	c := webCold{Risk: webRowsChart("Cache a cold start would rebuild now", risk[:min(len(risk), 8)],
		func(v float64) string { return usage.TokensCell(int(min(v, math.MaxInt32)), true) }, label, webSessionHref)}
	c.Risk.Note = "Tokens each running session would re-read if its cache went cold. Curia keeps no price list, so this is tokens, not dollars."
	c.Pauses = d.pauses(label)
	return c
}

// pauses finds, per session, the rises that came after a pause of coldGap or more: the first reply with a cold cache.
func (d *moneyData) pauses(label func(string) string) webChart {
	type agg struct {
		usd  float64
		when []string
	}
	by := map[string]*agg{}
	detail := d.f.Now.Add(-store.CostKeep)
	loc := d.f.Now.Location()
	for i := 1; i < len(d.rises); i++ {
		p, c := d.rises[i-1], d.rises[i]
		if p.SessionID != c.SessionID || p.At.Before(detail) || c.At.Sub(p.At) < coldGap || !d.wanted(c) || c.At.Before(d.f.Since) {
			continue
		}
		if by[c.SessionID] == nil {
			by[c.SessionID] = &agg{}
		}
		a := by[c.SessionID]
		a.usd, a.when = a.usd+c.CostUSD, append(a.when, c.At.In(loc).Format("Jan 2 15:04"))
	}
	rows := make([]usage.HistRow, 0, len(by))
	var total float64
	for id, a := range by {
		if a.usd >= 0.005 { // a reply that cost nothing rebuilt nothing
			rows, total = append(rows, usage.HistRow{Key: id, Value: a.usd}), total+a.usd
		}
	}
	slices.SortFunc(rows, func(a, b usage.HistRow) int { return cmp.Or(cmp.Compare(b.Value, a.Value), cmp.Compare(a.Key, b.Key)) })
	ch := webRowsChart("Spend on the first reply after a long pause, last 24 hours: "+usage.CostCell(total, true), rows[:min(len(rows), 8)],
		func(v float64) string { return usage.CostCell(v, true) }, label, webSessionHref)
	for i := range ch.Bars {
		a := by[rows[i].Key]
		ch.Bars[i].Note = chartsCount(len(a.when), "pause")
		ch.Bars[i].Hover += ", after pauses at " + strings.Join(a.when, ", ")
	}
	ch.Note = "After a pause of an hour or more the cache has expired, so the next reply re-reads the whole conversation. This is that reply's whole cost (an upper bound on the rebuild), and it can only look at the last 24 hours, the span cost is kept in detail."
	return ch
}
