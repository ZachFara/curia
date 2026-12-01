package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// prsBarCells is the width of a merge-phase bar in the tmux PRs view.
const prsBarCells = 12

// prsPhaseMark is the cell of each phase; a cell before the pull request was seen is blank.
var prsPhaseMark = map[string]string{"checks running": "~", "checks failed": "x", "conflicted": "!", "ready to merge": "+", "open": "-"}

// prsBar draws the phases on the axis (the web page's bars) as text, one cell per slice of time.
func prsBar(phases []store.PRPhase, axis, now time.Time) string {
	span := max(now.Sub(axis), time.Minute)
	var b strings.Builder
	for i := range prsBarCells {
		at := axis.Add(span * time.Duration(2*i+1) / (2 * prsBarCells))
		mark := " "
		for _, p := range phases {
			if !p.Start.After(at) && (p.End.IsZero() || p.End.After(at)) {
				if m, ok := prsPhaseMark[p.Phase]; ok {
					mark = m
				}
			}
		}
		b.WriteString(mark)
	}
	return b.String()
}

// prsSource reads the PRs view's data from the same functions as the web PRs page.
func prsSource(st *store.Store) ui.PRsSource {
	return func(ctx context.Context, project string) (ui.PRsData, error) {
		now := clock()
		all, err := prsRepos(ctx, st)
		if err != nil {
			return ui.PRsData{}, err
		}
		opts, project, repos := webPRsProjects(all, project)
		out := ui.PRsData{}
		for _, o := range opts {
			out.Projects = append(out.Projects, o.Value)
		}
		fetched := prsFetchAll(ctx, repos, now)
		costs, err := webTaskCosts(ctx, st, now)
		if err != nil {
			return out, err
		}
		taskOf, err := prsTaskOfURL(ctx, st)
		if err != nil {
			return out, err
		}
		if err = prsRecord(ctx, st, fetched, now); err != nil {
			return out, err
		}
		hist, axis, err := webPRsHistory(ctx, st, fetched, now)
		if err != nil {
			return out, err
		}
		for _, r := range fetched {
			out.Repos = append(out.Repos, prsRepoRow(r, costs, taskOf, hist, axis, now))
		}
		pairs, err := prsPending(ctx, st, project)
		for _, k := range pairs {
			out.Waiting = append(out.Waiting, ui.PRWaiting{
				Task: k.Task.ID, Title: k.Task.Title, Review: k.Review.ID,
				Tests: reviewsTestsText(k.Review), Cost: costs[k.Task.ID],
			})
		}
		return out, err
	}
}

// prsRepoRow is one repository's rows; an open pull request gets its phase bar and the time in its current phase.
func prsRepoRow(r webPRRepo, costs, taskOf map[string]string, hist map[string][]store.PRPhase, axis, now time.Time) ui.PRRepo {
	row := ui.PRRepo{Name: r.Repo, Note: r.Note}
	for _, p := range r.Open {
		it, phases := prItem(p, costs, taskOf), hist[fmt.Sprintf("%s/%d", r.Path, p.Number)]
		it.Bar = prsBar(phases, axis, now)
		if n := len(phases); n > 0 {
			it.Since = usage.ActivityDuration(now.Sub(phases[n-1].Start))
		}
		row.Open = append(row.Open, it)
	}
	for _, p := range r.Done {
		row.Done = append(row.Done, prItem(p, costs, taskOf))
	}
	return row
}

func prItem(p webPR, costs, taskOf map[string]string) ui.PRItem {
	return ui.PRItem{
		Number: p.Number, Title: p.Title, State: p.State, Review: p.Review, Checks: p.Summary,
		Phase: p.Phase, Cost: costs[taskOf[p.URL]],
	}
}
