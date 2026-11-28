package main

import (
	"fmt"

	"github.com/ZachFara/curia/internal/fleet"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

func init() {
	registerWebScreen(webScreen{
		Name: "sessions", Path: "/sessions", Title: "Sessions", Order: 20, Tmpl: webTmpl("sessions"),
		Page: webSessions, Panels: map[string]webData{"main": webSessions},
	})
}

type servewebSub struct{ Glyph, Label, Type, Desc, Age string }

type servewebSessionRow struct {
	ID, Glyph, State, Repo, Task, Model, Context, Cost, Age string
	Subs                                                    []servewebSub
}

type servewebSessions struct {
	Needs, Review, Working int
	Rows                   []servewebSessionRow
}

// webSessions lists the live sessions in the dashboard's order (fleet.RecentFirst).
func webSessions(w *serveWeb, c *webCtx) (any, error) {
	sessions, err := w.Store.ListSessions(c.Ctx, store.ListFilter{})
	if err != nil {
		return servewebSessions{}, err
	}
	if pending, perr := w.Store.PendingReviewTasks(c.Ctx); perr == nil { // a failed read only drops the review marks
		sessions = fleet.WithReviews(sessions, pending)
	}
	subs, err := w.Store.ListSubagents(c.Ctx)
	out := servewebSessions{}
	for _, s := range fleet.RecentFirst(sessions)[:min(len(sessions), servewebRowCap)] {
		glyph, label := ui.SessionGlyph(s)
		switch {
		case s.State == model.StateNeedsDecision || s.State == model.StateWaiting:
			out.Needs++
		case label == "review ready":
			out.Review++
		case s.State == model.StateWorking:
			out.Working++
		}
		row := servewebSessionRow{
			ID: servewebText(s.ID, 80), Glyph: glyph, State: label, Repo: servewebText(ui.RepoName(s.Repo)+branchAt(s.Branch), 80),
			Task: servewebText(s.TaskID, 20), Model: servewebText(s.Model, 30), Context: contextCell(s),
			Cost: usage.CostCell(s.CostUSD, s.CostKnown), Age: ui.Age(s.UpdatedAt, c.Now),
		}
		for _, sub := range subs[s.ID] {
			g, l, end := "✓", "done", sub.EndedAt
			if sub.Running {
				g, l, end = "◐", "running", c.Now
			}
			row.Subs = append(row.Subs, servewebSub{g, l, servewebText(sub.AgentType, 40), servewebText(sub.Description, servewebTextLimit), ui.Age(sub.StartedAt, end)})
		}
		out.Rows = append(out.Rows, row)
	}
	return out, err
}

func branchAt(b string) string {
	if b == "" {
		return ""
	}
	return "@" + b
}

func contextCell(s model.Session) string {
	if s.ContextMax <= 0 {
		return ""
	}
	if p := s.ContextUsed * 100 / s.ContextMax; p <= 100 {
		return fmt.Sprintf("%d%%", p)
	}
	return "?"
}
