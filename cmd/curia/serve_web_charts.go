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
	"github.com/ZachFara/curia/internal/usage"
)

// The charts screen: the cost and agent-time histograms of curia usage and
// curia time, drawn as bars (docs/web-app.md). It replaces /usage, which
// redirects here.

func init() {
	registerWebScreen(webScreen{
		Name: "charts", Path: "/charts", Title: "Charts", Order: 50, Tmpl: webTmpl("charts"), Assets: []string{"charts.css", "timeline.css"},
		Page: webCharts, Panels: map[string]webData{"main": webCharts},
	})
}

// webChart is one chart: a title and a bar per row.
type webChart struct {
	Title     string
	Note      string // one line under the title, e.g. what the figures leave out
	Bars      []webBar
	Split     []webSplitRow // set on the cost-split section, which is a table
	SplitSubs bool          // some session had sub-agents: else their three columns are hidden
}

// webChartsView is the page: the bar charts, then the cost-per-day panel.
type webChartsView struct {
	Charts []webChart
	Stack  webStack
}

// The cost-per-day panel: one column per day, the top stackTop tasks or
// sessions as segments and the rest as "other".
const (
	stackDays = 14
	stackTop  = 5
)

var stackClasses = []string{"k1", "k2", "k3", "k4", "k5"}

// webStack is the cost-per-day panel: its switch, its legend and its columns.
type webStack struct {
	By     string
	Links  []servewebWindowLink
	Query  string // "?by=session" for the session split, so a refresh keeps it
	Legend []webSeg
	Cols   []webCol
}

// webSeg is one segment's CSS class (k1 to k5, or other) and name.
type webSeg struct{ Class, Label string }

// webCol is one day: its axis label, its name and total, and its segments
// drawn at x (each column is ten SVG units wide).
type webCol struct {
	Label, Name, Total string
	X                  int
	Rects              []webRect
}

// webRect is one segment in 0 to 100 SVG units, y counted from the top.
type webRect struct {
	Y, H  int
	Class string
}

// webBar is a row's label and value as text, and its width (0 to 100) in the SVG.
type webBar struct {
	Label, Value string
	Width        int
	Title        string // the id behind a name, for the hover text
	Note         string // a second, muted figure under the value
}

// webBarsOf scales the values so the largest fills 100 units; a positive
// value gets at least one.
func webBarsOf(labels []string, vals []float64, format func(float64) string) []webBar {
	top := 0.0
	for _, v := range vals {
		top = max(top, v)
	}
	out := make([]webBar, len(vals))
	for i, v := range vals {
		n := 0
		if top > 0 && v > 0 {
			n = max(int(math.Round(v/top*100)), 1)
		}
		out[i] = webBar{Label: servewebText(labels[i], servewebTextLimit), Value: format(v), Width: n}
	}
	return out
}

// webRowsChart draws one bar per row, labeled by name(key); the key is the hover text.
func webRowsChart(title string, rows []usage.HistRow, format func(float64) string, name func(string) string) webChart {
	labels, vals := make([]string, len(rows)), make([]float64, len(rows))
	for i, r := range rows {
		labels[i], vals[i] = name(r.Key), r.Value
	}
	bars := webBarsOf(labels, vals, format)
	for i := range bars {
		bars[i].Title = rows[i].Key
	}
	return webChart{Title: title, Bars: bars}
}

// webTaskName names a task bucket: the usage rows key a session with no task by "-" (or "").
func webTaskName(key string) string {
	if key == "" || key == "-" {
		return "No task"
	}
	return key
}

// webCharts is the bar charts and, after them, the cost split by agent.
func webCharts(w *serveWeb, c *webCtx) (any, error) {
	d, err := webBarCharts(w, c)
	if err != nil {
		return nil, err
	}
	split, err := webCostSplit(w, c)
	if err != nil {
		return nil, err
	}
	models, err := webModelChart(w, c)
	if err != nil {
		return nil, err
	}
	d.Charts = slices.Insert(d.Charts, 2, models) // after cost per session
	d.Charts = append(d.Charts, split)
	return d, nil
}

// webModelChart is the cost per model over the last day. A session's cost is
// the statusline's whole-session figure and sub-agent dollars are not
// recorded, so dollars go to the session's model and sub-agent tokens to the
// sub-agent's own model (a model that only sub-agents used reads $0.00).
func webModelChart(w *serveWeb, c *webCtx) (webChart, error) {
	since := c.Now.Add(-24 * time.Hour)
	cost, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "session", Since: 24 * time.Hour})
	if err != nil {
		return webChart{}, err
	}
	sessions, err := w.Store.ListSessions(c.Ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return webChart{}, err
	}
	subs, err := w.Store.ListSubagents(c.Ctx)
	if err != nil {
		return webChart{}, err
	}
	return webModelBars(cost.Rows, sessions, subs, since), nil
}

func webModelBars(cost []usage.HistRow, sessions []model.Session, subs map[string][]model.Subagent, since time.Time) webChart {
	names, usd, tok := usage.ModelSplit(cost, sessions, subs, since, webModelName)
	vals := make([]float64, len(names))
	for i, n := range names {
		vals[i] = usd[n]
	}
	bars := webBarsOf(names, vals, func(v float64) string { return usage.CostCell(v, true) })
	for i, n := range names {
		if tok[n] > 0 && vals[i] == 0 {
			bars[i].Value = "not priced"
		}
		if tok[n] > 0 {
			bars[i].Note = usage.TokensCell(int(min(tok[n], 1<<31-1)), true) + " in sub-agents"
		}
	}
	return webChart{Title: "Cost per model, last 24 hours", Note: "Sub-agent dollars count under their session's model; Curia records only their tokens.", Bars: bars}
}

// webModelName is a model id as a short name ("Opus 5.5"); no id reads "Unknown".
func webModelName(id string) string {
	if id == "" {
		return "Unknown"
	}
	n := servewebModel(id)
	return strings.ToUpper(n[:1]) + n[1:]
}

func webBarCharts(w *serveWeb, c *webCtx) (webChartsView, error) {
	cfg, err := loadConfig()
	if err != nil {
		return webChartsView{}, err
	}
	if _, err = usage.NewActivityRules(cfg.Activity.Rules); err != nil {
		return webChartsView{}, fmt.Errorf("config: %w", err)
	}
	const day = 24 * time.Hour // curia usage and curia time default to a day
	usd := func(v float64) string { return usage.CostCell(v, true) }
	sessions, err := w.Store.ListSessions(c.Ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return webChartsView{}, err
	}
	byID := map[string]model.Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	sessName := func(id string) string {
		if s, ok := byID[id]; ok {
			return sessionLabelAt(s)
		}
		return shortSessionID(id)
	}
	taskCost, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "task", Since: day})
	if err != nil {
		return webChartsView{}, err
	}
	sessCost, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "session", Since: day})
	if err != nil {
		return webChartsView{}, err
	}
	daily, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "task", Over: "day", Since: 7 * day})
	if err != nil {
		return webChartsView{}, err
	}
	act, err := activityBuild(c.Ctx, w.Store, c.Now, activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes, activityOpts{Since: day, By: "task"})
	if err != nil {
		return webChartsView{}, err
	}
	timeRows := make([]usage.HistRow, len(act.Rows))
	for i, r := range act.Rows {
		timeRows[i] = usage.HistRow{Key: r.Key, Value: r.AgentSecs}
	}
	dayLabels, dayVals := webSpendDays(daily.Buckets)
	stack, err := webCostPerDay(w, c)
	if err != nil {
		return webChartsView{}, err
	}
	return webChartsView{Charts: []webChart{
		webRowsChart("Cost per task, last 24 hours", taskCost.Rows, usd, webTaskName),
		webRowsChart("Cost per session, last 24 hours", sessCost.Rows, usd, sessName),
		webRowsChart("Agent time per task, last 24 hours", timeRows, func(v float64) string {
			return usage.ActivityDuration(time.Duration(v * float64(time.Second)))
		}, webTaskName),
		{Title: "Cost per day, last 7 days", Bars: webBarsOf(dayLabels, dayVals, usd)},
	}, Stack: stack}, nil
}

// webSpendDays labels the days with spend; a day with none is not a bar.
func webSpendDays(bs []usage.Bucket) (labels []string, vals []float64) {
	for _, b := range bs {
		if b.Value > 0 {
			labels, vals = append(labels, b.Start.Format("2006-01-02")), append(vals, b.Value)
		}
	}
	return labels, vals
}

// webCostPerDay builds the cost-per-day panel, split by the ?by= query.
func webCostPerDay(w *serveWeb, c *webCtx) (webStack, error) {
	by := "task"
	if c.Query.Get("by") == "session" {
		by = "session"
	}
	return webCostStack(c.Ctx, w.Store, c.Now, by)
}

// webCostStack builds the cost-per-day panel for the last stackDays days,
// split by task or session (by).
func webCostStack(ctx context.Context, st *store.Store, now time.Time, by string) (webStack, error) {
	total, per, keys, err := costStackData(ctx, st, now, by)
	if err != nil {
		return webStack{}, err
	}
	classes, legend := slices.Clone(stackClasses[:len(keys)]), make([]webSeg, 0, len(keys)+1)
	for i, k := range keys {
		legend = append(legend, webSeg{stackClasses[i], servewebText(k, servewebTextLimit)})
	}
	if len(per) > len(keys) {
		classes, legend = append(classes, "other"), append(legend, webSeg{"other", "Other"})
	} else {
		classes = append(classes, "other")
	}
	out := webStack{By: by, Query: "?by=" + by, Legend: legend, Cols: webStackCols(total, per, keys, classes)}
	for _, o := range []string{"task", "session"} {
		out.Links = append(out.Links, servewebWindowLink{"by " + o, "/charts?by=" + o, o == by})
	}
	return out, nil
}

// webStackCols draws one column per day: the keys' segments from the bottom,
// then "other" (the day's total less the keys), all scaled to the busiest day.
func webStackCols(total []usage.Bucket, per map[string][]usage.Bucket, keys []string, classes []string) []webCol {
	top := 0.0
	for _, b := range total {
		top = max(top, b.Value)
	}
	cols := make([]webCol, len(total))
	for i, b := range total {
		vals, rest := make([]float64, 0, len(keys)+1), b.Value
		for _, k := range keys {
			vals = append(vals, per[k][i].Value)
			rest -= per[k][i].Value
		}
		vals = append(vals, max(rest, 0))
		cols[i] = webCol{Label: b.Start.Format("2"), Name: b.Start.Format("Jan 2"), Total: usage.CostCell(b.Value, true), X: i * 10, Rects: webStackRects(vals, top, classes)}
	}
	return cols
}

// webStackRects stacks the values in 0 to 100 units, each scaled to top; a
// positive value gets at least one unit, and the stack never passes 100.
func webStackRects(vals []float64, top float64, classes []string) []webRect {
	var out []webRect
	cum := 0
	for i, v := range vals {
		h := 0
		if top > 0 && v > 0 {
			h = min(max(int(math.Round(v/top*100)), 1), 100-cum)
		}
		if h == 0 {
			continue
		}
		out = append(out, webRect{Y: 100 - cum - h, H: h, Class: classes[i]})
		cum += h
	}
	return out
}

// webSplitRow is one session of the cost split: its cost and its agent time
// divided between the outer agent and its sub-agents.
type webSplitRow struct {
	Label, Title, Cost, Outer, Subs, Tokens string
	N                                       int // sub-agents that ran
}

// webCostSplit is "Cost per session" split by agent over the last day. A
// sub-agent's own dollars are not recorded (the statusline cost is the whole
// session's), so the cost is shown once and the split is time and tokens.
func webCostSplit(w *serveWeb, c *webCtx) (webChart, error) {
	const day = 24 * time.Hour
	cfg, err := loadConfig()
	if err != nil {
		return webChart{}, err
	}
	cost, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "session", Since: day})
	if err != nil {
		return webChart{}, err
	}
	paid := map[string]float64{}
	for _, r := range cost.Rows {
		paid[r.Key] = r.Value
	}
	items, err := activityItems(c.Ctx, w.Store, c.Now, c.Now.Add(-day), activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes, activityOpts{})
	if err != nil {
		return webChart{}, err
	}
	rows, err := w.Store.ListSubagents(c.Ctx)
	if err != nil {
		return webChart{}, err
	}
	return webSplitChart(items, rows, paid), nil
}

// webSplitChart makes one row per session with cost or agent time, dearest first.
func webSplitChart(items []activityItem, subs map[string][]model.Subagent, paid map[string]float64) webChart {
	type row struct {
		webSplitRow
		usd float64
	}
	var out []row
	for _, it := range items {
		var sub time.Duration
		for _, at := range it.agents {
			for _, s := range at.Spans {
				sub += s.End.Sub(s.Start)
			}
		}
		var tok int64
		for _, r := range subs[it.s.ID] {
			tok += r.TokensIn + r.TokensOut
		}
		if paid[it.s.ID] == 0 && it.agent == 0 && sub == 0 {
			continue
		}
		out = append(out, row{webSplitRow{
			Label: sessionLabelAt(it.s), Title: it.s.ID, Cost: usage.CostCell(paid[it.s.ID], true),
			Outer: usage.ActivityDuration(it.agent), Subs: usage.ActivityDuration(sub),
			Tokens: usage.TokensCell(int(min(tok, 1<<31-1)), true), N: len(it.agents),
		}, paid[it.s.ID]})
	}
	slices.SortStableFunc(out, func(a, b row) int { return cmp.Compare(b.usd, a.usd) })
	ch := webChart{Title: "Cost per session by agent, last 24 hours"}
	for _, r := range out {
		ch.Split = append(ch.Split, r.webSplitRow)
		ch.SplitSubs = ch.SplitSubs || r.N > 0 || !tlZero(r.Subs) || !tlZero(r.Tokens)
	}
	return ch
}
