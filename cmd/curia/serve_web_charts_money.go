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

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// The money tab: the cost and agent-time histograms of curia usage and curia
// time, drawn as bars, under the page's filter (docs/web-app.md).

func init() {
	registerChartTab(chartTab{Key: "money", Title: "Money", Order: 30, Tmpl: "tab-money", Build: moneyBuild})
}

// webChart is one chart: a title and a bar per row.
type webChart struct {
	Title     string
	Note      string // one line under the title, e.g. what the figures leave out
	Bars      []webBar
	Split     []webSplitRow // set on the cost-split section, which is a table
	SplitSubs bool          // some session had sub-agents: else their three columns are hidden
}

// moneyView is the tab: the bar charts, then the cost-per-day panel split
// both ways (the template shows the one the page's ?by= names).
type moneyView struct {
	Charts            []webChart
	ByTask, BySession webStack
	Outcome           webOutcome
	Limits            webLimits
	Spend             map[string]webSpend // by "project" or "model"
	Cold              webCold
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
	Title string // the segment's name and cost, for the hover text
}

// webBar is a row's label and value as text, and its width (0 to 100) in the SVG.
type webBar struct {
	Label, Value string
	Width        int
	Title        string // the id behind a name, for the hover text
	Note         string // a second, muted figure under the value
	Hover        string // the row's exact value, for the hover text
	Href         string // where a click goes; "" is no link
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
		out[i].Hover = out[i].Label + ": " + out[i].Value
	}
	return out
}

// webRowsChart draws one bar per row, labeled by name(key); the key is the hover text
// and href(key), when set and not empty, is where a click goes.
func webRowsChart(title string, rows []usage.HistRow, format func(float64) string, name func(string) string, href func(string) string) webChart {
	rows = slices.DeleteFunc(slices.Clone(rows), func(r usage.HistRow) bool { return r.Value <= 0 }) // a zero row is no bar
	labels, vals := make([]string, len(rows)), make([]float64, len(rows))
	for i, r := range rows {
		labels[i], vals[i] = name(r.Key), r.Value
	}
	bars := webBarsOf(labels, vals, format)
	for i := range bars {
		bars[i].Title = rows[i].Key
		if href != nil {
			bars[i].Href = href(rows[i].Key)
		}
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

// moneyBuild is the bar charts and, after them, the cost split by agent.
// Both read the same activity items, built once.
func moneyBuild(ctx context.Context, w *serveWeb, f chartFilter) (any, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	if _, err = usage.NewActivityRules(cfg.Activity.Rules); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	items, err := activityItems(ctx, w.Store, f.Now, f.Since, activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes, activityOpts{})
	if err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(it activityItem) bool { return !f.sessionWanted(it.s) })
	sessions, err := w.Store.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	out, err := loadOutcomes(ctx, w.Store, f, sessions)
	if err != nil {
		return nil, err
	}
	d, err := webBarCharts(ctx, w, f, sessions, items, out)
	if err != nil {
		return nil, err
	}
	split, err := webCostSplit(ctx, w, f, items)
	if err != nil {
		return nil, err
	}
	models, err := webModelChart(ctx, w, f)
	if err != nil {
		return nil, err
	}
	d.Charts = slices.Insert(d.Charts, 2, models) // after cost per session
	d.Charts = append(d.Charts, split)
	return moneyFlows(ctx, w, f, d, out)
}

// webModelChart is the cost per model over the window. A session's cost is
// the statusline's whole-session figure and sub-agent dollars are not
// recorded, so dollars go to the session's model and sub-agent tokens to the
// sub-agent's own model (a model that only sub-agents used reads $0.00).
func webModelChart(ctx context.Context, w *serveWeb, f chartFilter) (webChart, error) {
	cost, err := usageHistogram(ctx, w.Store, f.Now, usageHistOpts{By: "session", Since: f.Window, Keep: f.sessionWanted})
	if err != nil {
		return webChart{}, err
	}
	sessions, err := w.Store.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return webChart{}, err
	}
	subs, err := w.Store.ListSubagents(ctx)
	if err != nil {
		return webChart{}, err
	}
	byID := map[string]model.Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	maps.DeleteFunc(subs, func(id string, _ []model.Subagent) bool { return !f.sessionWanted(byID[id]) })
	ch := webModelBars(cost.Rows, sessions, subs, f.Since)
	ch.Title += ", " + f.Span()
	return ch, nil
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
	return webChart{Title: "Cost per model", Note: "Sub-agent dollars count under their session's model; Curia records only their tokens.", Bars: bars}
}

// webModelName is a model id as a short name ("Opus 5.5"); no id reads "Unknown".
func webModelName(id string) string {
	if id == "" {
		return "Unknown"
	}
	n := servewebModel(id)
	return strings.ToUpper(n[:1]) + n[1:]
}

// ticketRows adds the per-session values up by the ticket each session worked on ("" is no ticket),
// largest first.
func ticketRows(vals map[string]float64, byID map[string]model.Session, link map[string]string) []usage.HistRow {
	sum := map[string]float64{}
	for id, v := range vals {
		sum[sessionTicket(byID[id], link)] += v
	}
	rows := make([]usage.HistRow, 0, len(sum))
	for k, v := range sum {
		rows = append(rows, usage.HistRow{Key: k, Value: v})
	}
	slices.SortFunc(rows, func(a, b usage.HistRow) int { return cmp.Or(cmp.Compare(b.Value, a.Value), cmp.Compare(a.Key, b.Key)) })
	return rows
}

// ticketName names a ticket bar: its key, with its Cairn title when one was read.
func ticketName(titles map[string]string) func(string) string {
	return func(key string) string {
		if key == "" {
			return "No ticket"
		}
		if t := titles[key]; t != "" {
			return key + " " + t
		}
		return key
	}
}

// ticketTitles is the Cairn titles read for Done tickets plus every Curia task's title, under its T-id and
// under the Cairn key it was imported from, so open tickets and local tasks are named too.
func ticketTitles(ctx context.Context, st *store.Store, cairn map[string]string) (map[string]string, error) {
	tasks, err := st.ListTasks(ctx, store.TaskFilter{})
	titles := maps.Clone(cairn)
	if titles == nil {
		titles = map[string]string{}
	}
	for _, t := range tasks {
		titles[t.ID] = t.Title
		if t.SourceRef != "" && titles[t.SourceRef] == "" {
			titles[t.SourceRef] = t.Title
		}
	}
	return titles, err
}

func webBarCharts(ctx context.Context, w *serveWeb, f chartFilter, sessions []model.Session, items []activityItem, out outcomes) (moneyView, error) {
	usd := func(v float64) string { return usage.CostCell(v, true) }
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
	hist := func(by, over string) (*usage.Hist, error) {
		return usageHistogram(ctx, w.Store, f.Now, usageHistOpts{By: by, Over: over, Since: f.Window, Keep: f.sessionWanted})
	}
	sessCost, err := hist("session", "")
	if err != nil {
		return moneyView{}, err
	}
	daily, err := hist("task", "day")
	if err != nil {
		return moneyView{}, err
	}
	cost, agent := map[string]float64{}, map[string]float64{}
	for _, r := range sessCost.Rows {
		cost[r.Key] = r.Value
	}
	for _, it := range items {
		agent[it.s.ID] = it.agent.Seconds()
	}
	dayLabels, dayVals := webSpendDays(daily.Buckets)
	byTask, err := webCostStack(ctx, w.Store, f, "task")
	if err != nil {
		return moneyView{}, err
	}
	bySession, err := webCostStack(ctx, w.Store, f, "session")
	if err != nil {
		return moneyView{}, err
	}
	span := ", " + f.Span()
	titles, err := ticketTitles(ctx, w.Store, out.Titles)
	if err != nil {
		return moneyView{}, err
	}
	toTicket, name := webTicketHref(sessions, out.Link), ticketName(titles)
	return moneyView{Charts: []webChart{
		webRowsChart("Cost per ticket"+span, ticketRows(cost, byID, out.Link), usd, name, toTicket),
		webRowsChart("Cost per session"+span, sessCost.Rows, usd, sessName, webSessionHref),
		webRowsChart("Agent time per ticket"+span, ticketRows(agent, byID, out.Link), func(v float64) string {
			return usage.ActivityDuration(time.Duration(v * float64(time.Second)))
		}, name, toTicket),
		{Title: "Cost per day" + span, Bars: webBarsOf(dayLabels, dayVals, usd)},
	}, ByTask: byTask, BySession: bySession}, nil
}

// webTicketHref names where a ticket's bar goes: its newest session, or nowhere for no ticket.
func webTicketHref(sessions []model.Session, link map[string]string) func(string) string {
	last := map[string]model.Session{}
	for _, s := range sessions {
		k := sessionTicket(s, link)
		if o, ok := last[k]; k != "" && (!ok || s.StartedAt.After(o.StartedAt)) {
			last[k] = s
		}
	}
	return func(id string) string {
		if s, ok := last[id]; ok {
			return webSessionHref(s.ID)
		}
		return ""
	}
}

// webSessionHref is a session's page; a session id is a path segment.
func webSessionHref(id string) string { return "/code/" + url.PathEscape(id) }

// webSpendDays labels the days with spend; a day with none is not a bar.
func webSpendDays(bs []usage.Bucket) (labels []string, vals []float64) {
	for _, b := range bs {
		if b.Value > 0 {
			labels, vals = append(labels, b.Start.Format("2006-01-02")), append(vals, b.Value)
		}
	}
	return labels, vals
}

// webCostStack builds the cost-per-day panel for the last stackDays days of
// the sessions f wants, split by task or session (by).
func webCostStack(ctx context.Context, st *store.Store, f chartFilter, by string) (webStack, error) {
	total, per, keys, err := costStackData(ctx, st, f.Now, by, f.sessionWanted)
	if err != nil {
		return webStack{}, err
	}
	classes, legend := webStackLegend(keys, len(per) > len(keys))
	out := webStack{By: by, Legend: legend, Cols: webStackCols(total, per, keys, classes)}
	for _, o := range []string{"task", "session"} {
		out.Links = append(out.Links, servewebWindowLink{"by " + o, f.Href("money") + "&by=" + o, o == by})
	}
	return out, nil
}

// webStackLegend is the segment classes (one per key, then other) and the legend, which names other only when some cost is in it.
func webStackLegend(keys []string, hasOther bool) ([]string, []webSeg) {
	classes, legend := slices.Clone(stackClasses[:len(keys)]), make([]webSeg, 0, len(keys)+1)
	for i, k := range keys {
		legend = append(legend, webSeg{stackClasses[i], servewebText(k, servewebTextLimit)})
	}
	if hasOther {
		legend = append(legend, webSeg{"other", "Other"})
	}
	return append(classes, "other"), legend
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
		cols[i] = webCol{Label: b.Start.Format("2"), Name: b.Start.Format("Jan 2"), Total: usage.CostCell(b.Value, true), X: i*10 + 1, Rects: webStackRects(vals, top, classes, append(slices.Clone(keys), "Other"))}
	}
	return cols
}

// webStackRects stacks the values in 0 to 100 units, each scaled to top; a
// positive value gets at least one unit, and the stack never passes 100.
func webStackRects(vals []float64, top float64, classes, names []string) []webRect {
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
		out = append(out, webRect{Y: 100 - cum - h, H: h, Class: classes[i], Title: servewebText(names[i], servewebTextLimit) + ": " + usage.CostCell(v, true)})
		cum += h
	}
	return out
}

// webSplitRow is one session of the cost split: its cost and its agent time
// divided between the outer agent and its sub-agents.
type webSplitRow struct {
	Label, Title, Href, Cost, Outer, Subs, Tokens string
	N                                             int // sub-agents that ran
}

// webCostSplit is "Cost per session" split by agent over the window. A
// sub-agent's own dollars are not recorded (the statusline cost is the whole
// session's), so the cost is shown once and the split is time and tokens.
func webCostSplit(ctx context.Context, w *serveWeb, f chartFilter, items []activityItem) (webChart, error) {
	cost, err := usageHistogram(ctx, w.Store, f.Now, usageHistOpts{By: "session", Since: f.Window, Keep: f.sessionWanted})
	if err != nil {
		return webChart{}, err
	}
	paid := map[string]float64{}
	for _, r := range cost.Rows {
		paid[r.Key] = r.Value
	}
	rows, err := w.Store.ListSubagents(ctx)
	if err != nil {
		return webChart{}, err
	}
	ch := webSplitChart(items, rows, paid)
	ch.Title += ", " + f.Span()
	return ch, nil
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
			Label: sessionLabelAt(it.s), Title: it.s.ID, Href: webSessionHref(it.s.ID), Cost: usage.CostCell(paid[it.s.ID], true),
			Outer: usage.ActivityDuration(it.agent), Subs: usage.ActivityDuration(sub),
			Tokens: usage.TokensCell(int(min(tok, 1<<31-1)), true), N: len(it.agents),
		}, paid[it.s.ID]})
	}
	slices.SortStableFunc(out, func(a, b row) int { return cmp.Compare(b.usd, a.usd) })
	ch := webChart{Title: "Cost per session by agent"}
	for _, r := range out {
		ch.Split = append(ch.Split, r.webSplitRow)
		ch.SplitSubs = ch.SplitSubs || r.N > 0 || !tlZero(r.Subs) || !tlZero(r.Tokens)
	}
	return ch
}
