package main

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The Overview's question: does anything need me, and is everyone else moving?
// This file builds its three answers: the finding line, the needs-you queue
// and the floor (the last hour of every live agent, from the timeline's spans).

const overviewMinutes = 60

type servewebCell struct{ Class string } // "none" before the agent began or when hidden, else "k-" and its bucket

type servewebFloorRow struct {
	ID, EndLabel           string // EndLabel: the small x's title ("End session" or "Remove from list"); "" for a sub-agent row
	Name, Task, Href, Line string
	Kind                   string // App or Terminal (MIT-564); "" for a sub-agent row
	Sub                    bool
	Cells                  []servewebCell
}

type servewebNeed struct{ Kind, Title, Age, Href string }

type servewebOverview struct {
	Menu    servewebViewMenu
	Legend  []legendItem
	Finding string
	Oldest  *servewebNeed // the first of Queue: the one primary action
	Queue   []servewebNeed
	Stuck   []webCodePending // queued messages waiting over a minute
	Floor   []servewebFloorRow
}

// fillOverview sets what the Overview adds to the sessions table. A failed
// read only leaves its part short; the error is returned for the page's banner.
func (w *serveWeb) fillOverview(c *webCtx, out *servewebSessions, sessions []model.Session) error {
	live := slices.DeleteFunc(slices.Clone(sessions[:min(len(sessions), servewebRowCap)]), servewebEnded)
	needs, nerr := w.overviewNeeds(c, live)
	view := loadView(c.Query.Get("view"), w.Activity)
	floor, ferr := w.overviewFloor(c, live, view)
	out.Queue, out.Floor = needs, floor
	if w.Code {
		for _, s := range live {
			ps, _ := w.codePending(c.Ctx, s, c.Now)
			out.Stuck = append(out.Stuck, slices.DeleteFunc(ps, func(p webCodePending) bool { return !p.Stuck })...)
		}
	}
	out.Menu = viewMenuOf(c, view, "/sessions")
	out.Legend = floorLegend(floor, view)
	if len(needs) > 0 {
		out.Oldest = &needs[0]
	}
	spend, _, _ := strings.Cut(w.head(c).Spend, " · ")
	out.Finding = overviewFinding(needs, out.Working, w.overviewLongest(c, live), spend)
	return cmp.Or(nerr, ferr)
}

type overviewNeed struct {
	servewebNeed
	at time.Time
}

// overviewNeeds are the open decisions, pending reviews and sessions waiting
// for the owner, oldest first.
func (w *serveWeb) overviewNeeds(c *webCtx, live []model.Session) ([]servewebNeed, error) {
	var all []overviewNeed
	ds, err := w.Store.ListDecisions(c.Ctx, store.DecisionFilter{Statuses: []model.DecisionStatus{model.StatusOpen}})
	for _, d := range ds {
		all = append(all, overviewNeed{servewebNeed{"decision", servewebText(d.Question, servewebTextLimit), ui.Age(d.CreatedAt, c.Now), "/decisions/" + url.PathEscape(d.ID)}, d.CreatedAt})
	}
	rs, rerr := w.Store.ListReviews(c.Ctx, store.ReviewFilter{Statuses: []model.ReviewStatus{model.ReviewPending}})
	for _, r := range rs {
		all = append(all, overviewNeed{servewebNeed{"review", servewebText(r.TaskID+" "+reviewsFirstLine(r.Summary), servewebTextLimit), ui.Age(r.CreatedAt, c.Now), "/review/" + url.PathEscape(r.ID)}, r.CreatedAt})
	}
	for _, s := range live { // a needs-decision session is already covered by its ticket
		if s.State == model.StateWaiting {
			all = append(all, overviewNeed{servewebNeed{"session", sessionLabel(s) + " is waiting for you", ui.Age(s.UpdatedAt, c.Now), "/code/" + url.PathEscape(s.ID)}, s.UpdatedAt})
		}
	}
	slices.SortStableFunc(all, func(a, b overviewNeed) int { return a.at.Compare(b.at) })
	out := make([]servewebNeed, 0, len(all))
	for _, n := range all[:min(len(all), servewebRowCap)] {
		out = append(out, n.servewebNeed)
	}
	return out, cmp.Or(err, rerr)
}

// overviewLongest is the age of the longest running turn (a read failure shows none).
func (w *serveWeb) overviewLongest(c *webCtx, live []model.Session) time.Duration {
	evs, _ := w.Store.ActivityEvents(c.Ctx, c.Now.Add(-24*time.Hour), "")
	return overviewTurnAge(live, evs, c.Now)
}

// overviewTurnAge is how long the working sessions' current turns have run: since the
// owner's last prompt, not since the session began (MIT-634).
func overviewTurnAge(live []model.Session, evs map[string][]usage.ActivityEvent, now time.Time) time.Duration {
	var d time.Duration
	for _, s := range live {
		if s.State != model.StateWorking {
			continue
		}
		for _, e := range slices.Backward(evs[s.ID]) {
			if e.Kind == model.UserPromptSubmit && e.Agent == "" && !message.SystemTurn(e.Prompt) {
				d = max(d, now.Sub(e.At))
				break
			}
		}
	}
	return d
}

// overviewFinding is the one line under the title, built from live data.
func overviewFinding(needs []servewebNeed, working int, longest time.Duration, spend string) string {
	var parts []string
	if len(needs) == 0 {
		parts = append(parts, "Nothing needs you")
	} else {
		kinds := map[string]int{}
		for _, n := range needs {
			kinds[n.Kind]++
		}
		var what []string
		for _, k := range []string{"decision", "review", "session"} {
			if kinds[k] > 0 {
				what = append(what, overviewCount(kinds[k], k))
			}
		}
		parts = append(parts, strings.Join(what, " and ")+" waiting", "oldest "+needs[0].Age)
	}
	if working > 0 {
		parts = append(parts, overviewCount(working, "agent")+" working", "longest turn "+usage.ActivityDuration(longest))
	}
	if spend != "" {
		parts = append(parts, strings.TrimSuffix(spend, " today")+" today") // the sidebar line already says "$191 today"
	}
	return strings.Join(parts, " · ")
}

func overviewCount(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// overviewFloor is one row per live session, its running sub-agents under it,
// each with its last hour as minute cells. The spans are the timeline's own.
func (w *serveWeb) overviewFloor(c *webCtx, live []model.Session, view tlView) ([]servewebFloorRow, error) {
	act := w.Activity
	since := c.Now.Add(-overviewMinutes * time.Minute)
	items, err := activityItems(c.Ctx, w.Store, c.Now, since, activityRulesFor(act.Rules), max(cmp.Or(act.IdleCap, 15*time.Minute), time.Minute), act.TaskTypes, activityOpts{})
	agents, aerr := w.Store.ListSubagents(c.Ctx)
	byID := map[string]activityItem{}
	for _, it := range items {
		byID[it.s.ID] = it
	}
	var rows []servewebFloorRow
	for _, s := range live {
		it := byID[s.ID]
		rows = append(rows, servewebFloorRow{
			ID: s.ID, EndLabel: endLabel(s), Name: sessionLabel(s), Kind: codeKind(s), Task: s.TaskID, Href: "/code/" + url.PathEscape(s.ID), Line: servewebText(s.LastUpdate, 160),
			Cells: overviewCells(it.t.Spans, s.StartedAt, c.Now, view),
		})
		rows = append(rows, overviewSubRows(s, it, agents[s.ID], c.Now, view)...)
	}
	return rows, cmp.Or(err, aerr)
}

// overviewSubRows are the session's running sub-agents, in the order they started.
func overviewSubRows(s model.Session, it activityItem, rows []model.Subagent, now time.Time, view tlView) []servewebFloorRow {
	var out []servewebFloorRow
	for _, r := range rows {
		if !r.Running {
			continue
		}
		href := "/code/" + url.PathEscape(s.ID)
		if r.AgentID != "" {
			href += "?agent=" + url.QueryEscape(r.AgentID)
		}
		out = append(out, servewebFloorRow{
			Name: servewebText(cmp.Or(r.Description, r.AgentType), tlLabelMax), Href: href, Sub: true, Line: servewebText(r.LastTool, 80),
			Cells: overviewCells(it.agents[r.AgentID].Spans, r.StartedAt, now, view),
		})
	}
	return out
}

// overviewCells colors each of the last 60 minutes by the span that covers
// most of it (the timeline's classes); a minute before the agent began is
// "none", a minute with no span is "idle".
func overviewCells(spans []usage.Span, began, now time.Time, view tlView) []servewebCell {
	cells := make([]servewebCell, overviewMinutes)
	for i := range cells {
		a := now.Add(time.Duration(i-overviewMinutes) * time.Minute)
		b := a.Add(time.Minute)
		fine, best := "idle", time.Duration(0)
		for _, s := range spans {
			if o := minTime(s.End, b).Sub(maxTime(s.Start, a)); o > best {
				fine, best = tlFine(tlClass(s), s), o
			}
		}
		id, shown := view.bucket(fine)
		cells[i] = servewebCell{"k-" + id}
		if b.Before(began) || !shown {
			cells[i] = servewebCell{"none"}
		}
	}
	return cells
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// floorLegend is the floor's key: the view's buckets by how many minutes of the floor they fill.
func floorLegend(rows []servewebFloorRow, view tlView) []legendItem {
	n := map[string]int64{}
	for _, r := range rows {
		for _, c := range r.Cells {
			n[strings.TrimPrefix(c.Class, "k-")]++
		}
	}
	return legendOf(view, n)
}
