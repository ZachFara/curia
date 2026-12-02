package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// chartsSource reads the tmux Charts view's tabs from the same functions the
// web Charts screen draws from (costStackData, usageHistogram, usage.ModelSplit).
func chartsSource(st *store.Store, now func() time.Time) ui.ChartsSource {
	return func(ctx context.Context, tab int, window time.Duration) (ui.ChartData, error) {
		switch tab {
		case 0:
			return chartsPerDay(ctx, st, now())
		case 1:
			return chartsHist(ctx, st, now(), "task", window)
		case 2:
			return chartsHist(ctx, st, now(), "session", window)
		case 3:
			return chartsModels(ctx, st, now(), window)
		}
		return ui.ChartData{}, fmt.Errorf("no chart %d", tab)
	}
}

func chartsPerDay(ctx context.Context, st *store.Store, now time.Time) (ui.ChartData, error) {
	total, per, keys, err := costStackData(ctx, st, now, "task", nil)
	if err != nil {
		return ui.ChartData{}, err
	}
	d := ui.ChartData{Legend: append(append([]string{}, keys...), "Other")}
	for i, b := range total {
		segs, rest := make([]float64, 0, len(keys)+1), b.Value
		for _, k := range keys {
			segs, rest = append(segs, per[k][i].Value), rest-per[k][i].Value
		}
		d.Rows = append(d.Rows, ui.ChartRow{Label: b.Start.Format("Jan 2"), Text: usage.CostCell(b.Value, true), Value: b.Value, Segs: append(segs, max(rest, 0))})
	}
	return d, nil
}

func chartsHist(ctx context.Context, st *store.Store, now time.Time, by string, window time.Duration) (ui.ChartData, error) {
	h, err := usageHistogram(ctx, st, now, usageHistOpts{By: by, Since: window})
	if err != nil {
		return ui.ChartData{}, err
	}
	name := webTaskName
	if by == "session" {
		sessions, err := st.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
		if err != nil {
			return ui.ChartData{}, err
		}
		byID := map[string]model.Session{}
		for _, s := range sessions {
			byID[s.ID] = s
		}
		name = func(id string) string {
			if s, ok := byID[id]; ok {
				return sessionLabel(s)
			}
			return shortSessionID(id)
		}
	}
	var d ui.ChartData
	for _, r := range h.Rows {
		d.Rows = append(d.Rows, ui.ChartRow{Label: name(r.Key), Text: usage.CostCell(r.Value, true), Value: r.Value})
	}
	return d, nil
}

func chartsModels(ctx context.Context, st *store.Store, now time.Time, window time.Duration) (ui.ChartData, error) {
	cost, err := usageHistogram(ctx, st, now, usageHistOpts{By: "session", Since: window})
	if err != nil {
		return ui.ChartData{}, err
	}
	sessions, err := st.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return ui.ChartData{}, err
	}
	subs, err := st.ListSubagents(ctx)
	if err != nil {
		return ui.ChartData{}, err
	}
	names, usd, tok := usage.ModelSplit(cost.Rows, sessions, subs, now.Add(-window), webModelName)
	d := ui.ChartData{Note: "Sub-agent dollars count under their session's model; only their tokens are recorded."}
	for _, n := range names {
		r := ui.ChartRow{Label: n, Text: usage.CostCell(usd[n], true), Value: usd[n]}
		if tok[n] > 0 {
			r.Note = usage.TokensCell(int(min(tok[n], 1<<31-1)), true) + " in sub-agents"
		}
		d.Rows = append(d.Rows, r)
	}
	return d, nil
}
