package main

import (
	"context"
	"path/filepath"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// timelinePie is the tmux timeline's agent-time split: the web donut's shares (tlPieOf) of the lanes
// in the filter's window, for the filter's repository when it names one.
func timelinePie(st *store.Store, act config.Activity) ui.TimelinePieFunc {
	return func(ctx context.Context, f ui.TimelineFilter) ([]ui.PieShare, error) {
		now := clock()
		lanes, _, err := tlBuild(ctx, st, act, now, now.Sub(f.Since))
		if err != nil {
			return nil, err
		}
		if f.Repo != "" {
			lanes = tlFilter(lanes, filepath.Base(f.Repo))
		}
		for _, l := range lanes {
			tlDraw(l, now.Add(-now.Sub(f.Since)), now.Sub(f.Since)) // fills each lane's time by state
		}
		var out []ui.PieShare
		for _, s := range tlPieOf(lanes, loadView(f.View, act)).Slices {
			if !s.Zero {
				out = append(out, ui.PieShare{Label: s.Label, Pct: s.Pct})
			}
		}
		return out, nil
	}
}

// timelineViewNames are the views v cycles through, and the one in use.
func timelineViewNames() ([]string, string) {
	vs, _ := usage.LoadViews(viewsPath())
	return vs.Names(), vs.Show("").Name
}
