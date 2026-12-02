package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// Lanes shared by the night shift and the day replay: one lane per session,
// its spans as runs of equal cells (the Overview floor's minute cells, merged).

type funRun struct {
	S, N                int // first minute cell and cell count
	Class, Title, Label string
}

type funLane struct {
	Name, Href string
	Runs       []funRun
	busy       time.Duration
}

// funRuns paints the spans onto n cells of step from `from`: a cell takes the class of the span that
// covers most of it (as overviewCells does), and idle cells make no run.
func funRuns(spans []usage.Span, from time.Time, step time.Duration, n int, view tlView) []funRun {
	best := make([]time.Duration, n)
	ids := make([]string, n)
	for _, s := range spans {
		id, shown := view.bucket(tlFine(tlClass(s), s))
		if !shown || !s.End.After(from) {
			continue
		}
		for i := max(0, int(s.Start.Sub(from)/step)); i < n && from.Add(time.Duration(i)*step).Before(s.End); i++ {
			a := from.Add(time.Duration(i) * step)
			if o := minTime(s.End, a.Add(step)).Sub(maxTime(s.Start, a)); o > best[i] {
				best[i], ids[i] = o, id
			}
		}
	}
	labels := map[string]string{}
	for _, b := range view.Res.Buckets {
		labels[b.ID] = b.Label
	}
	var runs []funRun
	for i := 0; i < n; {
		j := i
		for j < n && ids[j] == ids[i] {
			j++
		}
		if ids[i] != "" {
			a, b := from.Add(time.Duration(i)*step), from.Add(time.Duration(j)*step)
			runs = append(runs, funRun{S: i, N: j - i, Class: "k-" + ids[i], Label: labels[ids[i]], Title: fmt.Sprintf("%s %s–%s", labels[ids[i]], a.Format("15:04"), b.Format("15:04"))})
		}
		i = j
	}
	return runs
}

// funClip is the time the item's spans spend inside [from, to), and the part of it spent waiting on the owner.
func funClip(it activityItem, from, to time.Time) (spans []usage.Span, busy, idle time.Duration) {
	for _, s := range it.t.Spans {
		if s.Class == usage.ClassIdle {
			continue
		}
		if o := minTime(s.End, to).Sub(maxTime(s.Start, from)); o > 0 {
			spans, busy = append(spans, s), busy+o
			if s.Class == usage.ClassWaitingMe {
				idle += o
			}
		}
	}
	return spans, busy, idle
}

func funLaneOf(it activityItem, spans []usage.Span, busy time.Duration, from time.Time, step time.Duration, n int, view tlView) funLane {
	return funLane{Name: sessionLabel(it.s), Href: "/code/" + url.PathEscape(it.s.ID), Runs: funRuns(spans, from, step, n, view), busy: busy}
}

// --- Night shift ---

const (
	funNightCount  = 14
	funNightEnd    = 7 * time.Hour // overnight is 00:00 to 07:00 local
	funNightCells  = 600
	funNightLanes  = 8
	funWaitListMax = 3
)

type funWait struct{ Text, Href string }

type funNight struct {
	Title, Agent, Idle string // Idle: the part of Agent spent waiting on the owner, "" when none
	Away               bool
	Sessions           int
	Done               int // tasks finished
	Waiting            []funWait
	WaitCount          int
	More               int // waiting items beyond the ones listed
	Lanes              []funLane
	Cols               int
	Axis               [2]string
}

type funSpan struct {
	from, to time.Time
	away     bool
}

// funNightSpans are the away periods and, on the nights none covers, 00:00 to 07:00, newest first.
func funNightSpans(away []store.AwayRun, now time.Time) []funSpan {
	var out []funSpan
	for _, a := range away {
		to := a.EndedAt
		if to.IsZero() {
			to = now
		}
		out = append(out, funSpan{a.StartedAt, to, true})
	}
	for i := range funNightCount {
		from := funMidnight(now).AddDate(0, 0, -i)
		to := minTime(from.Add(funNightEnd), now)
		if !to.After(from) || slices.ContainsFunc(out, func(o funSpan) bool { return o.away && o.from.Before(to) && o.to.After(from) }) {
			continue
		}
		out = append(out, funSpan{from, to, false})
	}
	slices.SortStableFunc(out, func(a, b funSpan) int { return b.from.Compare(a.from) })
	return out[:min(len(out), funNightCount)]
}

func funNightsOf(ctx context.Context, st *store.Store, f chartFilter, items []activityItem, since time.Time, view tlView) ([]funNight, error) {
	away, err := st.AwayRuns(ctx, f.Now.AddDate(0, 0, -funNightCount))
	if err != nil {
		return nil, err
	}
	tasks, err := st.ListTasks(ctx, store.TaskFilter{Statuses: []model.TaskStatus{model.TaskDone}, Repo: f.Project})
	if err != nil {
		return nil, err
	}
	ds, err := st.ListDecisions(ctx, store.DecisionFilter{})
	if err != nil {
		return nil, err
	}
	rs, err := st.ListReviews(ctx, store.ReviewFilter{})
	if err != nil {
		return nil, err
	}
	var out []funNight
	for _, sp := range funNightSpans(away, f.Now) {
		if sp.from.Before(since) { // older than the events: no agent time to show
			continue
		}
		n := funNight{Away: sp.away, Title: sp.from.Format("Mon 2 Jan 15:04") + " to " + sp.to.Format("15:04")}
		if sp.away {
			n.Title = "Away " + sp.from.Format("Mon 2 Jan 15:04") + " to " + sp.to.Format("Mon 15:04")
		} else {
			n.Title = "Night of " + sp.from.Format("Mon 2 Jan") + ", 00:00 to " + sp.to.Format("15:04")
		}
		n.fillAgents(f, items, sp, view)
		for _, t := range tasks {
			n.Done += b2i(!t.UpdatedAt.Before(sp.from) && t.UpdatedAt.Before(sp.to))
		}
		n.fillWaiting(ds, rs, sp)
		n.More = n.WaitCount - len(n.Waiting)
		if n.Sessions > 0 { // a quiet night is not shown
			out = append(out, n)
		}
	}
	return out, nil
}

// fillAgents counts the sessions, the agent time and the lanes of the night.
func (n *funNight) fillAgents(f chartFilter, items []activityItem, sp funSpan, view tlView) {
	step := time.Minute * time.Duration(max(1, int(sp.to.Sub(sp.from)/time.Minute)/funNightCells+1))
	n.Cols = int(sp.to.Sub(sp.from)/step) + 1
	n.Axis = [2]string{sp.from.Format("15:04"), sp.to.Format("15:04")}
	var total, idle time.Duration
	var lanes []funLane
	for _, it := range items {
		if spans, busy, wait := funClip(it, sp.from, sp.to); busy > 0 && f.sessionWanted(it.s) {
			total, idle = total+busy, idle+wait
			lanes = append(lanes, funLaneOf(it, spans, busy, sp.from, step, n.Cols, view))
		}
	}
	slices.SortStableFunc(lanes, func(a, b funLane) int { return int(b.busy - a.busy) })
	n.Sessions, n.Agent = len(lanes), usage.ActivityDuration(total)
	if idle > 0 {
		n.Idle = usage.ActivityDuration(idle)
	}
	n.Lanes = lanes[:min(len(lanes), funNightLanes)]
}

// fillWaiting is what was raised in the night and still unanswered when it ended.
func (n *funNight) fillWaiting(ds []model.Decision, rs []model.Review, sp funSpan) {
	add := func(text, href string) {
		n.WaitCount++
		if len(n.Waiting) < funWaitListMax {
			n.Waiting = append(n.Waiting, funWait{servewebText(text, servewebTextLimit), href})
		}
	}
	for _, d := range ds {
		if !d.CreatedAt.Before(sp.from) && d.CreatedAt.Before(sp.to) && (d.AnsweredAt.IsZero() || d.AnsweredAt.After(sp.to)) && d.Status != model.StatusWithdrawn {
			add("Decision: "+d.Question, "/decisions/"+url.PathEscape(d.ID))
		}
	}
	for _, r := range rs {
		if !r.CreatedAt.Before(sp.from) && r.CreatedAt.Before(sp.to) && (r.Status == model.ReviewPending || r.ClosedAt.After(sp.to)) {
			add("Review: "+r.TaskID+" "+reviewsFirstLine(r.Summary), "/review/"+url.PathEscape(r.ID))
		}
	}
}

// --- Day replay ---

const (
	funReplayLanes = 40
	funDayCells    = 1440
)

type funReplay struct {
	Key, Label, Href string
	Today            bool
	Lanes            []funLane
	Start            int // the first minute with anything going on
	Clock            string
	Total            int // sessions that day; Lanes holds the busiest
}

// funReplays precomputes the last 7 days (the events' whole memory), each with its busiest sessions.
// A day is 1440 minutes; on a day the clocks change the clock label after the change is an hour off.
func funReplays(f chartFilter, items []activityItem, today time.Time, view tlView, weight map[string]int64) []funReplay {
	var out []funReplay
	for i := range funLiveDays {
		r := funReplayOf(f, items, today.AddDate(0, 0, -i), view)
		r.Today = i == 0
		if r.Today { // the legend's weights are of the day shown first
			for _, l := range r.Lanes {
				for _, run := range l.Runs {
					weight[run.Class[2:]] += int64(run.N)
				}
			}
		}
		out = append(out, r)
	}
	return out
}

func funReplayOf(f chartFilter, items []activityItem, from time.Time, view tlView) funReplay {
	r := funReplay{Key: from.Format(funDayKey), Label: from.Format("Mon 2 Jan"), Start: funDayCells}
	r.Href = f.Href("fun") + "&day=" + r.Key
	var lanes []funLane
	for _, it := range items {
		if spans, busy, _ := funClip(it, from, from.AddDate(0, 0, 1)); busy > 0 && f.sessionWanted(it.s) {
			lanes = append(lanes, funLaneOf(it, spans, busy, from, time.Minute, funDayCells, view))
		}
	}
	slices.SortStableFunc(lanes, func(a, b funLane) int { return int(b.busy - a.busy) })
	r.Total = len(lanes)
	r.Lanes = lanes[:min(len(lanes), funReplayLanes)]
	for _, l := range r.Lanes {
		if len(l.Runs) > 0 {
			r.Start = min(r.Start, l.Runs[0].S)
		}
	}
	r.Start %= funDayCells // no lane: the start of the day
	r.Clock = fmt.Sprintf("%02d:%02d", r.Start/60, r.Start%60)
	return r
}
