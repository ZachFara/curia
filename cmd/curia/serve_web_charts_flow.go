package main

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// The flow tab: time and how work moves. Task paths, where agent time goes
// over time, long turns, and agents at once against the Mac's CPU and memory.

func init() {
	registerChartTab(chartTab{Key: "flow", Title: "Flow", Order: 40, Tmpl: "tab-flow", Build: flowBuild})
}

// flowLive is how far back hook events reach (they are pruned after 7 days);
// older days of the class bands come from the daily rollups.
const flowLive = 7 * 24 * time.Hour

// flowView is the tab: its four charts.
type flowView struct {
	Paths flowPaths
	Bands flowBands
	Turns flowTurns
	Load  flowLoad
}

func flowBuild(ctx context.Context, w *serveWeb, f chartFilter) (any, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return flowCompute(ctx, w.Store, cfg.Activity, f)
}

// flowCompute reads what the four charts need once and draws them.
func flowCompute(ctx context.Context, st *store.Store, act config.Activity, f chartFilter) (flowView, error) {
	liveSince := f.Since
	if f.Window > flowLive {
		d := f.Now.Add(-flowLive).UTC()
		liveSince = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	}
	items, err := activityItems(ctx, st, f.Now, liveSince, activityRulesFor(act.Rules), max(act.IdleCap, time.Minute), act.TaskTypes, activityOpts{})
	if err != nil {
		return flowView{}, err
	}
	items = slices.DeleteFunc(items, func(it activityItem) bool { return !f.sessionWanted(it.s) })
	var rolls []store.DayRollup
	if liveSince.After(f.Since) {
		if rolls, err = st.Rollups(ctx, f.Since, liveSince); err != nil {
			return flowView{}, err
		}
	}
	sessions, err := st.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return flowView{}, err
	}
	evs, err := st.ActivityEvents(ctx, liveSince, "")
	if err != nil {
		return flowView{}, err
	}
	samples, err := st.ResourceSamplesSince(ctx, f.Now.Add(-store.ResourceKeep))
	if err != nil {
		return flowView{}, err
	}
	paths, err := flowPathsLoad(ctx, st, sessions, f)
	if err != nil {
		return flowView{}, err
	}
	byID := map[string]model.Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	return flowView{Paths: paths, Bands: flowBandsOf(f, items, rolls), Turns: flowTurnsOf(f, byID, evs), Load: flowLoadOf(f, byID, items, samples)}, nil
}

// flowPathsLoad reads the tasks, reviews and pull request phases of the window.
func flowPathsLoad(ctx context.Context, st *store.Store, sessions []model.Session, f chartFilter) (flowPaths, error) {
	tasks, err := st.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return flowPaths{}, err
	}
	reviews, err := st.ListReviews(ctx, store.ReviewFilter{})
	if err != nil {
		return flowPaths{}, err
	}
	phases := map[string][]store.PRPhase{}
	for _, t := range tasks {
		if _, ok := phases[t.Repo]; ok {
			continue
		}
		if phases[t.Repo], err = st.PRPhases(ctx, t.Repo); err != nil {
			return flowPaths{}, err
		}
	}
	return flowPathsOf(f, tasks, sessions, reviews, phases), nil
}

// The task paths chart: one row per task on a shared time axis.
const (
	flowLabelW = 150
	flowPlotW  = 850
	flowRowH   = 22
	flowMaxRow = 40
)

type flowPaths struct {
	Rows     []flowRow
	Ticks    []flowTick
	AxisY, H int
	More     int       // tasks in the window left off the chart
	Bars     []flowBar // start to done, for tasks finished in the window
	Finding  string
}

type flowRow struct {
	Label, Title, Href string
	Y                  int
	Segs               []flowSeg
	Marks              []flowMark
}

// flowSeg is one phase of a task, in SVG units; Class names its color.
type flowSeg struct {
	Class, Title string
	X, W         int
}

// flowMark is a send-back, approval or merge: a tick with a diamond, drawn by D.
type flowMark struct {
	Class, D, Title string
}

type flowTick struct {
	X     int
	Label string
}

// flowBar is one row of a distribution; Long flags the long tail.
type flowBar struct {
	Label, Value, Title string
	Width               int
	Long                bool
}

// flowSpan is a phase of a task between two times; flowPoint a moment in it.
type flowSpan struct {
	Phase      string
	Start, End time.Time
}

type flowPoint struct {
	Kind string
	At   time.Time
}

var flowPRNumber = regexp.MustCompile(`/pull/(\d+)`)

// flowTaskPath turns a task, its sessions, reviews and pull request phases
// into spans and points. A task that never started has no path (start is zero).
func flowTaskPath(t model.Task, ss []model.Session, rs []model.Review, ph []store.PRPhase, now time.Time) (start, end time.Time, spans []flowSpan, pts []flowPoint) {
	start = flowStart(t, ss)
	if start.IsZero() {
		return
	}
	end = now
	if t.Status == model.TaskDone || t.Status == model.TaskDropped {
		end = t.UpdatedAt
	} else if !slices.ContainsFunc(ss, func(s model.Session) bool { return s.State != model.StateEnded }) {
		// A task still marked running whose sessions have all ended is stale: it stops at the last of them, not at now.
		end = laterOfTime(t.StartedAt, t.LaunchedAt)
		for _, s := range ss {
			end = laterOfTime(end, s.UpdatedAt)
		}
	}
	end = laterOfTime(end, start)
	add := func(p string, a, b time.Time) {
		if b.After(a) {
			spans = append(spans, flowSpan{p, a, b})
		}
	}
	cur, phase := start, "working"
	var pr *model.Review
	for _, r := range rs {
		add(phase, cur, r.CreatedAt)
		closed := r.ClosedAt
		if r.Status == model.ReviewPending || closed.IsZero() {
			closed = end
		}
		add("review", r.CreatedAt, closed)
		cur = closed
		switch r.Status {
		case model.ReviewChanges:
			pts, phase = append(pts, flowPoint{"sent", closed}), "rework"
		case model.ReviewApproved, model.ReviewMerged:
			pts, pr = append(pts, flowPoint{"approved", closed}), &r
		}
	}
	if pr == nil {
		add(phase, cur, end)
		return
	}
	pts = flowPRPath(pr, ph, cur, end, add, pts)
	return
}

// flowPRPath adds the pull request's phases after the approval at cur; with
// no phase kept, a local merge is a merge at the approval and a PR is open.
func flowPRPath(pr *model.Review, ph []store.PRPhase, cur, end time.Time, add func(string, time.Time, time.Time), pts []flowPoint) []flowPoint {
	n := 0
	if m := flowPRNumber.FindStringSubmatch(pr.PRURL); m != nil {
		n, _ = strconv.Atoi(m[1])
	}
	found := false
	for _, p := range ph {
		if n == 0 || p.Number != n {
			continue
		}
		found = true
		if p.Phase == "merged" {
			pts = append(pts, flowPoint{"merged", p.Start})
			continue
		}
		pe := p.End
		if pe.IsZero() {
			pe = end
		}
		add("pr:"+p.Phase, laterOfTime(p.Start, cur), pe)
	}
	switch {
	case found:
	case pr.ApprovedHow == model.ApprovePR:
		add("pr:open", cur, end)
	default:
		pts = append(pts, flowPoint{"merged", cur})
	}
	return pts
}
