package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// The insights strip at the top of every chart tab: a few findings, each with
// what to do about it. It is computed like a tab (cached, in the background)
// but is not one, so it is not registered.

const chartsStuckTurn = 2 * time.Hour

// chartInsight is one finding and its action.
type chartInsight struct{ Text, Action, Href string }

var chartsInsightsTab = chartTab{Key: "insights", Title: "Insights", Tmpl: "none", Build: insightsBuild}

func insightsBuild(ctx context.Context, w *serveWeb, f chartFilter) (any, error) {
	evSince := f.Now.Add(-modelsEventDays * 24 * time.Hour)
	in := modelsIn{F: f}
	all, err := w.Store.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	for _, s := range all {
		if f.sessionWanted(s) {
			in.Sessions = append(in.Sessions, s)
		}
	}
	if in.Events, err = w.Store.ActivityEvents(ctx, evSince, ""); err != nil {
		return nil, err
	}
	if in.Uses, err = w.Store.SkillUses(ctx, laterOf(f.Since, evSince)); err != nil {
		return nil, err
	}
	return insightsOf(in), nil
}

// insightsOf is at most five findings, most actionable first; none when the window is quiet.
func insightsOf(in modelsIn) []chartInsight {
	live := map[string]bool{}
	for _, s := range in.Sessions {
		live[s.ID] = inWindow(s, in.F)
	}
	var out []chartInsight
	prompts, stuck, loopers := 0, 0, 0
	for id, evs := range in.Events {
		if !live[id] {
			continue
		}
		for _, e := range evs {
			prompts += btoi(e.Kind == model.Notification && e.Note == "permission_prompt")
		}
		for _, t := range flowTurnsIn(id, evs) {
			stuck += btoi(t.dur >= chartsStuckTurn)
		}
		loopers += btoi(len(usage.LoopRuns(evs)) > 0)
	}
	if prompts >= 10 {
		out = append(out, chartInsight{chartsCount(prompts, "permission prompt") + " asked", "Allow edits in Settings", "/settings"})
	}
	_, skills := modelsSkills(in)
	for _, sig := range skills {
		if sig.Missed > 0 {
			out = append(out, chartInsight{fmt.Sprintf("%s: %d of %d", sig.Title, sig.Missed, sig.Did), "Load the skill first", in.F.Href("models")})
		}
	}
	if stuck > 0 {
		out = append(out, chartInsight{chartsCount(stuck, "turn") + " ran over 2 hours", "End them on the Code page", in.F.Href("flow")})
	}
	if loopers > 0 {
		out = append(out, chartInsight{chartsCount(loopers, "session") + " repeated a failing command", "Give the agent another approach", in.F.Href("friction")})
	}
	return out[:min(len(out), 5)]
}
