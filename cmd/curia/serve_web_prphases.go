package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// MIT-399 and MIT-476: the phases each open pull request has been in, recorded each time the PRs
// page reads gh (and by the PR watch), drawn as bars on one time axis, grouped by current phase.

// webPRGroupOrder is the order of the groups; a phase not listed goes last.
var webPRGroupOrder = []string{"checks running", "checks failed", "conflicted", "ready to merge", "open"}

type webPRBar struct {
	X, W, Phase, Dur string // X and W are percentages of the axis
	Current, Wide    bool
}

type webPRPhaseRow struct {
	Repo, Title, URL string
	Number           int
	Bars             []webPRBar
	Since            string // how long it has been in its current phase
}

type webPRGroup struct {
	Phase string
	Rows  []webPRPhaseRow
}

// webPRsRecord notes the phase of every pull request the page read, then reads the history back.
func webPRsRecord(ctx context.Context, st *store.Store, page *webPRsPage, now time.Time) error {
	for _, r := range page.Repos {
		open := r.Open
		if r.ChecksNote != "" { // the open phases are unknown, not "open": record nothing
			open = nil
		}
		for _, p := range append(slices.Clone(open), r.Done...) {
			if err := st.RecordPRPhase(ctx, r.Path, p.Number, p.Phase, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// webPRsGroups lays the open pull requests' phases on one axis, from the oldest recorded start to now.
func webPRsGroups(ctx context.Context, st *store.Store, page *webPRsPage, now time.Time) error {
	hist, axis, err := webPRsHistory(ctx, st, page.Repos, now)
	if err != nil {
		return err
	}
	span := max(now.Sub(axis), time.Minute)
	by := map[string][]webPRPhaseRow{}
	for _, r := range page.Repos {
		for _, p := range r.Open {
			row := webPRPhaseRow{Repo: r.Repo, Title: p.Title, URL: p.URL, Number: p.Number}
			for _, h := range hist[fmt.Sprintf("%s/%d", r.Path, p.Number)] {
				row.Bars = append(row.Bars, webPRBarOf(h, axis, span, now))
			}
			if n := len(row.Bars); n > 0 {
				row.Since = row.Bars[n-1].Dur
			}
			by[p.Phase] = append(by[p.Phase], row)
		}
	}
	for _, ph := range webPRGroupOrder { // an open pull request is always in one of these
		if rows := by[ph]; len(rows) > 0 {
			page.Groups = append(page.Groups, webPRGroup{ph, rows})
		}
	}
	if len(page.Groups) > 0 {
		page.Axis = "from " + usage.ActivityDuration(span) + " ago to now"
	}
	return nil
}

// webPRsHistory reads the recorded phases of every repository, by "path/number", and the earliest start.
func webPRsHistory(ctx context.Context, st *store.Store, repos []webPRRepo, now time.Time) (map[string][]store.PRPhase, time.Time, error) {
	hist, axis := map[string][]store.PRPhase{}, now
	for _, r := range repos {
		ps, err := st.PRPhases(ctx, r.Path)
		if err != nil {
			return nil, axis, err
		}
		for _, p := range ps {
			k := fmt.Sprintf("%s/%d", r.Path, p.Number)
			hist[k] = append(hist[k], p)
			axis = minTime(axis, p.Start)
		}
	}
	return hist, axis, nil
}

func webPRBarOf(h store.PRPhase, axis time.Time, span time.Duration, now time.Time) webPRBar {
	end := h.End
	if end.IsZero() {
		end = now
	}
	w := max(float64(end.Sub(h.Start))/float64(span)*100, 0.8)
	x := min(float64(h.Start.Sub(axis))/float64(span)*100, 100-w)
	d := "under 1m"
	if end.Sub(h.Start) >= time.Minute {
		d = usage.ActivityDuration(end.Sub(h.Start))
	}
	return webPRBar{X: fmt.Sprintf("%.2f%%", x), W: fmt.Sprintf("%.2f%%", w), Phase: h.Phase, Dur: d, Current: h.End.IsZero(), Wide: w >= 10}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
