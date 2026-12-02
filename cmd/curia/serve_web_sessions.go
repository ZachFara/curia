package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/fleet"
	"github.com/ZachFara/curia/internal/hook"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

func init() {
	registerWebScreen(webScreen{
		Name: "sessions", Path: "/sessions", Title: "Sessions", Order: 20, Tmpl: webTmpl("sessions"),
		Assets: []string{"timeline.css", "overview.css"}, Page: webSessions, Panels: map[string]webData{"main": webSessions},
	})
}

// servewebSub is one row of a session's sub-agent table; State is running, done, failed or ended.
type servewebSub struct{ State, Type, Desc, Age, In, Out, Tools, LastTool string }

type servewebSessionRow struct {
	ID, Glyph, State, Repo, Task, Model, Context, Cost, Age, Dir, Tmux string
	Href, Wait, LastUpdate, CtxClass, CtxWord                          string
	Kind                                                               string // App or Terminal
	CSRF                                                               string // set on live rows when writes are on: the Jump form
	EndLabel                                                           string // the End button's word, set with CSRF
	Decisions                                                          int
	Running                                                            int // sub-agents running now; Subs is only the recent rows kept
	Subs                                                               []servewebSub
	Project                                                            string
}

// servewebProjectGroup is the live rows of one project; Name is empty when the table is sorted by a column and so not grouped.
type servewebProjectGroup struct {
	Name string
	Rows []servewebSessionRow
}

// servewebHead is one column header: a link that sorts by its column.
type servewebHead struct{ Label, Href, Mark, Class string }

type servewebSessions struct {
	Needs, Review, Working, Total int
	Heads                         []servewebHead
	Rows, Ended                   []servewebSessionRow
	Groups                        []servewebProjectGroup
	Skill                         *webSkillForm // nil when writes are off
	servewebOverview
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
	{"decisions", "Decisions", "n"},
	{"subs", "Sub-agents", "n"},
	{"update", "Last update", ""},
	{"dir", "Directory", ""},
	{"tmux", "tmux", ""},
	{"age", "Age", "n"},
}

// servewebNeedsYou: the states that wait for the owner.
func servewebNeedsYou(s model.Session) bool {
	return s.State == model.StateNeedsDecision || s.State == model.StateWaiting
}

// servewebWorking: the main agent works, or its sub-agents do (the Code view's
// "working"); Today and the session counts read this one rule.
func servewebWorking(s model.Session) bool {
	return s.State == model.StateWorking || (s.SubagentsActive > 0 && !servewebEnded(s))
}

// servewebEnded: sessions that are over or lost their pane.
func servewebEnded(s model.Session) bool {
	return s.State == model.StateEnded || s.State == model.StateStale
}

// servewebOrder puts needs-you sessions first (longest wait, so oldest
// UpdatedAt, first: the last event of a waiting session is the one that put it
// there), then live ones newest first, then the ended ones newest first.
func servewebOrder(in []model.Session) []model.Session {
	out := slices.Clone(in)
	slices.SortStableFunc(out, func(a, b model.Session) int {
		if c := cmp.Or(cmp.Compare(btoi(servewebEnded(a)), btoi(servewebEnded(b))), -cmp.Compare(btoi(servewebNeedsYou(a)), btoi(servewebNeedsYou(b)))); c != 0 {
			return c
		}
		if servewebNeedsYou(a) {
			return a.UpdatedAt.Compare(b.UpdatedAt)
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// servewebListed is the sessions the page lists. An ended terminal session is gone; an ended app
// session can still be resumed, so it stays.
func servewebListed(ctx context.Context, st *store.Store) ([]model.Session, error) {
	ss, err := st.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	clearOverTasks(ctx, st, ss)
	return slices.DeleteFunc(ss, func(s model.Session) bool {
		return s.State == model.StateEnded && s.Kind != model.SessionKindApp
	}), nil
}

// clearOverTasks blanks the task of sessions whose task is done or dropped: it no
// longer labels them (2026-12-01). A failed read leaves them as they are.
func clearOverTasks(ctx context.Context, st *store.Store, ss []model.Session) {
	over, err := st.ListTasks(ctx, store.TaskFilter{Statuses: []model.TaskStatus{model.TaskDone, model.TaskDropped}})
	if err != nil {
		return
	}
	gone := make(map[string]bool, len(over))
	for _, t := range over {
		gone[t.ID] = true
	}
	for i := range ss {
		if gone[ss[i].TaskID] {
			ss[i].TaskID = ""
		}
	}
}

// webSessions lists the sessions: live ones in servewebOrder, ended ones in a folded group.
func webSessions(w *serveWeb, c *webCtx) (any, error) {
	jumpCSRF := "" // live rows carry the token only when writes are on
	if c.Write {
		jumpCSRF = c.CSRF
	}
	reapErr := hook.ReapSubagents(c.Ctx, w.Store, c.Now) // a failed reap only leaves stale rows, reported with the page
	sessions, err := servewebListed(c.Ctx, w.Store)
	if err != nil {
		return servewebSessions{}, err
	}
	if pending, perr := w.Store.PendingReviewTasks(c.Ctx); perr == nil { // a failed read only drops the review marks
		sessions = fleet.WithReviews(sessions, pending)
	}
	subs, err := w.Store.ListSubagents(c.Ctx)
	open := openDecisionCounts(c.Ctx, w.Store)
	wins := servewebWindows(c.Ctx, w.Tmux)
	sortKey, desc := c.Query.Get("sort"), c.Query.Get("dir") == "desc"
	ordered := servewebOrder(sessions)
	if sortKey != "" && servewebSortKnown(sortKey) {
		less := servewebLess(sortKey, open, subs, wins)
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
		case servewebNeedsYou(s):
			out.Needs++
		case label == "review ready":
			out.Review++
		case servewebWorking(s):
			out.Working++
		}
		row := servewebSessionRow{
			ID: servewebText(s.ID, 80), Kind: codeKind(s), Glyph: glyph, State: label, Repo: servewebText(ui.RepoName(s.Repo)+branchAt(s.Branch), 80),
			Task: servewebText(s.TaskID, 20), Model: servewebText(servewebModel(s.Model), 30), Context: contextCell(s),
			Cost: usage.CostCell(s.CostUSD, s.CostKnown), Age: ui.Age(s.UpdatedAt, c.Now),
			Dir: servewebText(servewebDir(s), 120), Tmux: servewebText(servewebTmux(s, wins), 60),
			Project: servewebProject(s), Href: "/code/" + url.PathEscape(s.ID), Decisions: open[s.ID], LastUpdate: servewebText(s.LastUpdate, 80), EndLabel: endLabel(s),
		}
		row.CtxClass, row.CtxWord = w.servewebCtxLevel(servewebContextRatio(s) * 100)
		if servewebNeedsYou(s) {
			row.Wait = "waiting " + ui.Age(s.UpdatedAt, c.Now)
		}
		row.Subs = servewebSubRows(subs[s.ID], c.Now)
		row.Running = servewebRunning(subs[s.ID])
		if servewebEnded(s) {
			out.Ended = append(out.Ended, row)
		} else {
			row.CSRF = jumpCSRF
			out.Rows = append(out.Rows, row)
		}
	}
	out.Groups = servewebGroupRows(out.Rows, sortKey == "")
	out.Total = len(out.Rows) + len(out.Ended)
	if len(out.Rows) > 0 {
		out.Skill = skillUI(c, w.skillChoices(c.Ctx), "", false)
	}
	return out, errors.Join(reapErr, err, w.fillOverview(c, &out, ordered))
}

// servewebProject names the project a session belongs to: its repository, else its directory.
func servewebProject(s model.Session) string {
	if s.Repo != "" {
		return ui.RepoName(s.Repo)
	}
	if s.Cwd == "" || s.Cwd == "/" {
		return cmp.Or(servewebDir(s), "No project")
	}
	return filepath.Base(s.Cwd) // a folder outside any repository: its name, not its whole path (owner, 2026-12-01)
}

// servewebGroupRows splits rows into one group per project, in order of the
// project's first row: rows arrive most urgent first, then newest, so the
// group holding the most urgent session comes first. Ungrouped, it is one
// nameless group, so a column sort keeps its order.
func servewebGroupRows(rows []servewebSessionRow, group bool) []servewebProjectGroup {
	if len(rows) == 0 {
		return nil
	}
	if !group {
		return []servewebProjectGroup{{Rows: rows}}
	}
	var out []servewebProjectGroup
	at := map[string]int{}
	for _, r := range rows {
		i, ok := at[r.Project]
		if !ok {
			i = len(out)
			at[r.Project] = i
			out = append(out, servewebProjectGroup{Name: r.Project})
		}
		out[i].Rows = append(out[i].Rows, r)
	}
	return out
}

// servewebSubRows are a session's sub-agents as rows of its sub-agent table.
func servewebSubRows(subs []model.Subagent, now time.Time) []servewebSub {
	var out []servewebSub
	for _, sub := range subs {
		state := "running"
		if !sub.Running {
			state = cmp.Or(sub.Outcome, "done")
		}
		r := servewebSub{State: state, Type: servewebText(sub.AgentType, 40), Desc: servewebText(sub.Description, servewebTextLimit), Age: servewebSubAge(sub, now), LastTool: servewebText(sub.LastTool, 40)}
		if sub.TokensIn+sub.TokensOut > 0 {
			r.In, r.Out = usage.TokensCell(int(min(sub.TokensIn, 1<<31-1)), true), usage.TokensCell(int(min(sub.TokensOut, 1<<31-1)), true)
		}
		if sub.ToolCalls > 0 {
			r.Tools = strconv.Itoa(sub.ToolCalls)
		}
		out = append(out, r)
	}
	return out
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
		if col.Key == "model" || col.Key == "dir" { // shown under the repository, not as columns; still sortable by URL
			continue
		}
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
func servewebLess(key string, open map[string]int, subs map[string][]model.Subagent, wins map[string]tmux.Pane) func(a, b model.Session) int {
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
	case "subs":
		return func(a, b model.Session) int { return cmp.Compare(len(subs[a.ID]), len(subs[b.ID])) }
	case "update":
		return func(a, b model.Session) int { return strings.Compare(a.LastUpdate, b.LastUpdate) }
	case "dir":
		return func(a, b model.Session) int { return strings.Compare(servewebDir(a), servewebDir(b)) }
	case "tmux":
		return func(a, b model.Session) int { return strings.Compare(servewebTmux(a, wins), servewebTmux(b, wins)) }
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

// servewebTmuxTimeout bounds the one tmux read a page makes for its window names.
const servewebTmuxTimeout = 2 * time.Second

// servewebWindows maps each window id to a pane in it, from one tmux read per
// page; nil when tmux cannot list its panes, so the cells keep the stored ids.
func servewebWindows(ctx context.Context, tm tmux.Client) map[string]tmux.Pane {
	ctx, cancel := context.WithTimeout(ctx, servewebTmuxTimeout)
	defer cancel()
	panes, err := tm.ListPanes(ctx)
	if err != nil {
		return nil
	}
	out := make(map[string]tmux.Pane, len(panes))
	for _, p := range panes {
		out[p.WindowID] = p
	}
	return out
}

// servewebTmux is "session:index name" for the window's current index and
// name (as `tmux ls` shows them), else "session:@id"; empty outside tmux.
func servewebTmux(s model.Session, wins map[string]tmux.Pane) string {
	if s.TmuxSession == "" && s.TmuxWindow == "" {
		return ""
	}
	p, ok := wins[s.TmuxWindow]
	if !ok {
		return s.TmuxSession + ":" + s.TmuxWindow
	}
	label := strconv.Itoa(p.WindowIndex)
	if p.WindowName != "" {
		label += " " + p.WindowName
	}
	return s.TmuxSession + ":" + label
}

// servewebModel shortens a model id to its family and version, so
// "claude-opus-5-5" reads "opus 5.5"; an id with no known family is kept.
func servewebModel(id string) string {
	parts := strings.Split(strings.TrimPrefix(id, "claude-"), "-")
	for i, fam := range parts {
		if !slices.Contains(codeModels, fam) {
			continue
		}
		var ver []string
		for _, v := range parts[i+1:] {
			if _, err := strconv.Atoi(v); err != nil || len(v) > 2 { // a date stamp or other suffix ends the version
				break
			}
			ver = append(ver, v)
		}
		if len(ver) == 0 {
			return fam
		}
		return fam + " " + strings.Join(ver, ".")
	}
	return id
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

// servewebCtxLevel is a context fill's warning against the context_warn_pct and
// context_crit_pct settings: a CSS class and a word, so color is never the only
// cue (MIT-461). An unknown fill (pct < 0) has none.
func (w *serveWeb) servewebCtxLevel(pct float64) (class, word string) {
	warn, crit := cmp.Or(w.CtxWarn, 70), cmp.Or(w.CtxCrit, 90)
	switch {
	case pct > 100: // the window is wrong: unknown, no color
	case pct >= float64(crit):
		return "crit", "full"
	case pct >= float64(warn):
		return "warn", "high"
	}
	return "", ""
}

// servewebRunning is how many of subs run now.
func servewebRunning(subs []model.Subagent) int {
	n := 0
	for _, sub := range subs {
		if sub.Running {
			n++
		}
	}
	return n
}
