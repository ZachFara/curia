package main

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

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

type servewebSub struct{ Glyph, Label, Type, Desc, Age, Detail string }

type servewebSessionRow struct {
	ID, Glyph, State, Repo, Task, Model, Context, Cost, Age, Dir, Tmux string
	Href                                                               string
	Decisions                                                          int
	Subs                                                               []servewebSub
}

// servewebHead is one column header: a link that sorts by its column.
type servewebHead struct{ Label, Href, Mark, Class string }

type servewebSessions struct {
	Needs, Review, Working int
	Heads                  []servewebHead
	Rows                   []servewebSessionRow
}

// servewebCol is one sortable column; ?sort= takes its Key.
type servewebCol struct{ Key, Label, Class string }

// servewebSortCols are the sortable columns, in table order.
var servewebSortCols = []servewebCol{
	{"state", "State", ""},
	{"repo", "Repo", ""},
	{"task", "Task", ""},
	{"model", "Model", ""},
	{"context", "Context", "n"},
	{"cost", "Cost", "n"},
	{"decisions", "Open decisions", "n"},
	{"dir", "Directory", ""},
	{"tmux", "tmux", ""},
	{"age", "Age", "n"},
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
	open := openDecisionCounts(c.Ctx, w.Store)
	sortKey, desc := c.Query.Get("sort"), c.Query.Get("dir") == "desc"
	ordered := fleet.RecentFirst(sessions)
	if sortKey != "" && servewebSortKnown(sortKey) {
		less := servewebLess(sortKey, open)
		slices.SortStableFunc(ordered, func(a, b model.Session) int {
			if desc {
				return less(b, a)
			}
			return less(a, b)
		})
	}
	out := servewebSessions{Heads: servewebHeads(sortKey, desc)}
	for _, s := range ordered[:min(len(ordered), servewebRowCap)] {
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
			Dir: servewebText(servewebDir(s), 120), Tmux: servewebText(servewebTmux(s), 60),
			Href: "/session/" + url.PathEscape(s.ID), Decisions: open[s.ID],
		}
		for _, sub := range subs[s.ID] {
			g, l := "✓", "done"
			if sub.Running {
				g, l = "◐", "running"
			}
			row.Subs = append(row.Subs, servewebSub{g, l, servewebText(sub.AgentType, 40), servewebText(sub.Description, servewebTextLimit), servewebSubAge(sub, c.Now), servewebSubDetail(sub)})
		}
		out.Rows = append(out.Rows, row)
	}
	return out, err
}

// openDecisionCounts counts the open decision tickets per session; a failed
// read only shows 0 (the same rule as the review marks).
func openDecisionCounts(ctx context.Context, st *store.Store) map[string]int {
	out := map[string]int{}
	ds, err := st.ListDecisions(ctx, store.DecisionFilter{Statuses: []model.DecisionStatus{model.StatusOpen}})
	if err == nil {
		for _, d := range ds {
			out[d.SessionID]++
		}
	}
	return out
}

func servewebSortKnown(key string) bool {
	return slices.ContainsFunc(servewebSortCols, func(c servewebCol) bool { return c.Key == key })
}

// servewebHeads builds the header links: a click on the sorted column flips
// its direction; a click on another column starts ascending.
func servewebHeads(sortKey string, desc bool) []servewebHead {
	heads := make([]servewebHead, 0, len(servewebSortCols))
	for _, col := range servewebSortCols {
		next, mark := "asc", ""
		if col.Key == sortKey {
			mark = "▲"
			if !desc {
				next, mark = "desc", "▼"
			}
		}
		heads = append(heads, servewebHead{col.Label, "/sessions?sort=" + col.Key + "&dir=" + next, mark, col.Class})
	}
	return heads
}

// servewebLess compares two sessions by a sort key, ascending; ties keep the
// recency order the caller gave (the sort is stable). Unknown costs and
// contexts sort first.
func servewebLess(key string, open map[string]int) func(a, b model.Session) int {
	switch key {
	case "state":
		return func(a, b model.Session) int { return strings.Compare(servewebStateLabel(a), servewebStateLabel(b)) }
	case "repo":
		return func(a, b model.Session) int {
			return strings.Compare(ui.RepoName(a.Repo)+branchAt(a.Branch), ui.RepoName(b.Repo)+branchAt(b.Branch))
		}
	case "task":
		return func(a, b model.Session) int { return strings.Compare(a.TaskID, b.TaskID) }
	case "model":
		return func(a, b model.Session) int { return strings.Compare(a.Model, b.Model) }
	case "context":
		return func(a, b model.Session) int { return cmp.Compare(servewebContextRatio(a), servewebContextRatio(b)) }
	case "cost":
		return func(a, b model.Session) int { return cmp.Compare(servewebCost(a), servewebCost(b)) }
	case "decisions":
		return func(a, b model.Session) int { return cmp.Compare(open[a.ID], open[b.ID]) }
	case "dir":
		return func(a, b model.Session) int { return strings.Compare(servewebDir(a), servewebDir(b)) }
	case "tmux":
		return func(a, b model.Session) int { return strings.Compare(servewebTmux(a), servewebTmux(b)) }
	default: // age: the smallest age (most recently updated) first
		return func(a, b model.Session) int { return b.UpdatedAt.Compare(a.UpdatedAt) }
	}
}

func servewebStateLabel(s model.Session) string {
	_, label := ui.SessionGlyph(s)
	return label
}

func servewebContextRatio(s model.Session) float64 {
	if s.ContextMax <= 0 {
		return -1
	}
	return float64(s.ContextUsed) / float64(s.ContextMax)
}

func servewebCost(s model.Session) float64 {
	if !s.CostKnown {
		return -1
	}
	return s.CostUSD
}

// servewebDir is the session's directory: relative to its repository when it
// is below its root, else with the home directory shortened to ~.
func servewebDir(s model.Session) string {
	if s.Cwd == "" {
		return ""
	}
	if s.Repo != "" {
		if rel, err := filepath.Rel(s.Repo, s.Cwd); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") { // at the root, the path itself says more than "."
			return rel
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && (s.Cwd == home || strings.HasPrefix(s.Cwd, home+"/")) {
		return "~" + s.Cwd[len(home):]
	}
	return s.Cwd
}

// servewebTmux is "session:window", empty outside tmux.
func servewebTmux(s model.Session) string {
	if s.TmuxSession == "" && s.TmuxWindow == "" {
		return ""
	}
	return s.TmuxSession + ":" + s.TmuxWindow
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
