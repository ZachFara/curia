package main

import (
	"fmt"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/usage"
)

// ticketSessions groups the sessions by the ticket they worked on.
func (d *moneyData) ticketSessions() map[string][]model.Session {
	by := map[string][]model.Session{}
	for _, s := range d.byID {
		if k := sessionTicket(s, d.out.Link); k != "" {
			by[k] = append(by[k], s)
		}
	}
	return by
}

// closedPassing is how many closed tickets the filter lets through (one with a wanted session;
// an unlinked one only when no model or kind is chosen) and the median time from its first
// session to Done, over the cycles tickets that have a session.
func (d *moneyData) closedPassing() (n int, cycle time.Duration, cycles int) {
	by := d.ticketSessions()
	var spans []time.Duration
	for k, at := range d.out.Closed {
		ss := by[k]
		if at.Before(d.f.Since) {
			continue
		}
		if len(ss) == 0 && (d.f.Model != "" || d.f.Kind != "") || len(ss) > 0 && !slices.ContainsFunc(ss, d.f.sessionWanted) {
			continue
		}
		n++
		var start time.Time
		for _, s := range ss {
			if !s.StartedAt.IsZero() && (start.IsZero() || s.StartedAt.Before(start)) {
				start = s.StartedAt
			}
		}
		if !start.IsZero() && at.After(start) {
			spans = append(spans, at.Sub(start))
		}
	}
	if len(spans) == 0 {
		return n, 0, 0
	}
	slices.Sort(spans)
	return n, spans[len(spans)/2], len(spans)
}

// outcomeStages is the spend-to-outcome funnel from commits on main and closed tickets.
func (d *moneyData) outcomeStages(spend float64) []webStage {
	o := d.out
	closed, cycle, cycles := d.closedPassing()
	per := func(n int) string {
		if n == 0 {
			return "none in this window"
		}
		return usage.CostCell(spend/float64(n), true) + " of spend per one"
	}
	top := max(closed, len(o.Merges), 1)
	width := func(n int) int { return max(n*100/top, min(n, 1)) }
	st := []webStage{
		{Label: "Spend, " + d.f.Span(), Value: usage.CostCell(spend, true)}, // dollars: no bar on the count scale below (MIT-640)
		{Label: "Cairn tickets closed", Value: fmt.Sprint(closed), Note: per(closed), Width: width(closed)},
		{Label: "Merges to main", Value: fmt.Sprint(len(o.Merges)), Note: per(len(o.Merges)), Width: width(len(o.Merges))},
		{Label: "Ticket cycle time", Value: "–", Note: "no closed ticket with a session in this window"},
		{Label: "Rework", Value: "–", Note: "no commits on main in this window"},
	}
	if o.CairnWhy != "" {
		st[1].Value, st[1].Note, st[1].Width = "–", o.CairnWhy, 0
		st[3].Note = o.CairnWhy
	}
	if o.GitWhy != "" && o.GitRead == 0 {
		st[2].Value, st[2].Note, st[2].Width = "–", o.GitWhy, 0
	} else if o.GitWhy != "" { // some repositories were counted; name the skipped ones
		st[2].Note += "; " + o.GitWhy
	}
	if o.GitWhy != "" {
		st[4].Note = o.GitWhy
	}
	if cycles > 0 {
		st[3].Value, st[3].Note = usage.ActivityDuration(cycle), fmt.Sprintf("median, first session to Done, over %d tickets", cycles)
	}
	if o.Commits > 0 {
		st[4].Value = fmt.Sprintf("%d%%", o.Rework*100/o.Commits)
		st[4].Note = fmt.Sprintf("%d of %d commits on main fixed or reverted files changed in the 14 days before", o.Rework, o.Commits)
	}
	return st
}
