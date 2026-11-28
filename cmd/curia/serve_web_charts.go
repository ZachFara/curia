package main

import (
	"fmt"
	"math"
	"time"

	"github.com/ZachFara/curia/internal/usage"
)

// The charts screen: the cost and agent-time histograms of curia usage and
// curia time, drawn as bars (docs/web-app.md). It replaces /usage, which
// redirects here.

func init() {
	registerWebScreen(webScreen{
		Name: "charts", Path: "/charts", Title: "Charts", Order: 50, Tmpl: webTmpl("charts"), Assets: []string{"charts.css"},
		Page: webCharts, Panels: map[string]webData{"main": webCharts},
	})
}

// webChart is one chart: a title and a bar per row.
type webChart struct {
	Title string
	Bars  []webBar
}

// webBar is a row's label and value as text, and its width (0 to 100) in the SVG.
type webBar struct {
	Label, Value string
	Width        int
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

func webRowsChart(title string, rows []usage.HistRow, format func(float64) string) webChart {
	labels, vals := make([]string, len(rows)), make([]float64, len(rows))
	for i, r := range rows {
		labels[i], vals[i] = r.Key, r.Value
	}
	return webChart{Title: title, Bars: webBarsOf(labels, vals, format)}
}

func webCharts(w *serveWeb, c *webCtx) (any, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	if _, err = usage.NewActivityRules(cfg.Activity.Rules); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	const day = 24 * time.Hour // curia usage and curia time default to a day
	usd := func(v float64) string { return usage.CostCell(v, true) }
	taskCost, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "task", Since: day})
	if err != nil {
		return nil, err
	}
	sessCost, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "session", Since: day})
	if err != nil {
		return nil, err
	}
	daily, err := usageHistogram(c.Ctx, w.Store, c.Now, usageHistOpts{By: "task", Over: "day", Since: 7 * day})
	if err != nil {
		return nil, err
	}
	act, err := activityBuild(c.Ctx, w.Store, c.Now, activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes, activityOpts{Since: day, By: "task"})
	if err != nil {
		return nil, err
	}
	timeRows := make([]usage.HistRow, len(act.Rows))
	for i, r := range act.Rows {
		timeRows[i] = usage.HistRow{Key: r.Key, Value: r.AgentSecs}
	}
	dayLabels, dayVals := make([]string, len(daily.Buckets)), make([]float64, len(daily.Buckets))
	for i, b := range daily.Buckets {
		dayLabels[i], dayVals[i] = b.Start.Format("2006-01-02"), b.Value
	}
	return []webChart{
		webRowsChart("Cost per task, last 24 hours", taskCost.Rows, usd),
		webRowsChart("Cost per session, last 24 hours", sessCost.Rows, usd),
		webRowsChart("Agent time per task, last 24 hours", timeRows, func(v float64) string {
			return usage.ActivityDuration(time.Duration(v * float64(time.Second)))
		}),
		{Title: "Cost per day, last 7 days", Bars: webBarsOf(dayLabels, dayVals, usd)},
	}, nil
}
