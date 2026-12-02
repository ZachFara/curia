package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// flowStart is the earliest sign a task was worked on: its launch, its start
// or its first session. Zero when it never ran.
func flowStart(t model.Task, ss []model.Session) (start time.Time) {
	cands := []time.Time{t.LaunchedAt, t.StartedAt}
	for _, s := range ss {
		cands = append(cands, s.StartedAt)
	}
	for _, c := range cands {
		if !c.IsZero() && (start.IsZero() || c.Before(start)) {
			start = c
		}
	}
	return start
}

func laterOfTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlierOfTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// flowPhaseLabel is a phase in words and its color class.
func flowPhaseLabel(p string) (label, class string) {
	switch p {
	case "working":
		return "Working", "fl-working"
	case "review":
		return "In review", "fl-review"
	case "rework":
		return "Rework after a send-back", "fl-rework"
	case "pr:checks running":
		return "PR: checks running", "fl-ci"
	case "pr:checks failed":
		return "PR: checks failed", "fl-failed"
	}
	return "PR: " + strings.TrimPrefix(p, "pr:"), "fl-pr"
}

var flowMarkLabel = map[string]string{"sent": "Sent back", "approved": "Approved", "merged": "Merged"}

// flowPath is one task's path, before it is drawn.
type flowPath struct {
	t          model.Task
	start, end time.Time
	spans      []flowSpan
	pts        []flowPoint
	last       string // the task's newest session
}

// flowPathsOf draws the tasks of the window as rows, newest start first.
func flowPathsOf(f chartFilter, tasks []model.Task, sessions []model.Session, reviews []model.Review, phases map[string][]store.PRPhase) flowPaths {
	bySess := map[string][]model.Session{}
	for _, s := range sessions {
		bySess[s.TaskID] = append(bySess[s.TaskID], s)
	}
	byRev := map[string][]model.Review{}
	for _, r := range reviews {
		byRev[r.TaskID] = append(byRev[r.TaskID], r)
	}
	var all []flowPath
	for _, t := range tasks {
		ss := bySess[t.ID]
		if !flowTaskWanted(f, t, ss) {
			continue
		}
		start, end, spans, pts := flowTaskPath(t, ss, byRev[t.ID], phases[t.Repo], f.Now)
		if start.IsZero() || end.Before(f.Since) || start.After(f.Now) {
			continue
		}
		p := flowPath{t: t, start: start, end: end, spans: spans, pts: pts}
		newest := flowNewest(ss)
		if i := slices.IndexFunc(ss, func(s model.Session) bool { return s.StartedAt.Equal(newest) }); i >= 0 {
			p.last = ss[i].ID
		}
		all = append(all, p)
	}
	slices.SortFunc(all, func(a, b flowPath) int { return b.start.Compare(a.start) })
	out := flowPaths{}
	// A task with no bar in the window has nothing to show; the axis starts at the first bar.
	all = slices.DeleteFunc(all, func(p flowPath) bool { return !flowHasBar(f, p) })
	if len(all) > flowMaxRow {
		out.More, all = len(all)-flowMaxRow, all[:flowMaxRow]
	}
	axis := f
	if len(all) > 0 {
		axis.Since = flowFirstBar(f, all)
	}
	var done []float64
	for i, p := range all {
		out.Rows = append(out.Rows, flowRowOf(axis, p, i*flowRowH))
		if p.t.Status == model.TaskDone && !p.end.Before(f.Since) {
			done = append(done, p.end.Sub(p.start).Seconds())
		}
	}
	out.AxisY = len(out.Rows) * flowRowH
	out.H = out.AxisY + 20
	out.Ticks = flowTicks(axis)
	out.Bars, out.Finding = flowDistribution(done)
	return out
}

// flowHasBar: the task has a phase segment inside the window.
func flowHasBar(f chartFilter, p flowPath) bool {
	return slices.ContainsFunc(p.spans, func(s flowSpan) bool { return flowSegOf(f, s).W > 0 })
}

// flowFirstBar is the earliest time a drawn bar starts, within the window.
func flowFirstBar(f chartFilter, paths []flowPath) time.Time {
	first := f.Now
	for _, p := range paths {
		for _, s := range p.spans {
			if flowSegOf(f, s).W > 0 {
				first = earlierOfTime(first, laterOfTime(s.Start, f.Since))
			}
		}
	}
	return first
}

func flowNewest(ss []model.Session) (t time.Time) {
	for _, s := range ss {
		t = laterOfTime(t, s.StartedAt)
	}
	return t
}

// flowRowOf draws one task: a segment per phase and a mark per send-back, approval or merge.
func flowRowOf(f chartFilter, p flowPath, y int) flowRow {
	row := flowRow{Y: y, Label: servewebText(p.t.ID+" "+p.t.Title, 24), Title: servewebText(p.t.ID+" "+p.t.Title, 120), Href: "/board"}
	if p.last != "" {
		row.Href = "/code/" + p.last
	}
	for _, s := range p.spans {
		if seg := flowSegOf(f, s); seg.W > 0 {
			row.Segs = append(row.Segs, seg)
		}
	}
	for _, pt := range p.pts {
		if pt.At.Before(f.Since) || pt.At.After(f.Now) {
			continue
		}
		x, cy := flowX(f, pt.At), y+flowRowH/2
		row.Marks = append(row.Marks, flowMark{Class: "mk-" + pt.Kind, D: fmt.Sprintf("M%d %dV%dM%d %dl4 -4 4 4 -4 4z", x, cy-8, cy+8, x-4, cy), Title: flowMarkLabel[pt.Kind] + ", " + f.at(pt.At)})
	}
	return row
}

// flowTaskWanted: a task passes when one of its sessions does; a task with
// no session passes the project and kind filters (it has no model).
func flowTaskWanted(f chartFilter, t model.Task, ss []model.Session) bool {
	if slices.ContainsFunc(ss, f.sessionWanted) {
		return true
	}
	return len(ss) == 0 && f.Model == "" && f.sessionWanted(model.Session{Repo: t.Repo, Branch: t.Branch})
}

func flowX(f chartFilter, t time.Time) int {
	frac := float64(t.Sub(f.Since)) / float64(f.Now.Sub(f.Since))
	return flowLabelW + int(math.Round(min(max(frac, 0), 1)*flowPlotW))
}

func flowSegOf(f chartFilter, s flowSpan) flowSeg {
	a, b := laterOfTime(s.Start, f.Since), s.End
	if b.After(f.Now) {
		b = f.Now
	}
	if !b.After(a) {
		return flowSeg{}
	}
	label, class := flowPhaseLabel(s.Phase)
	x0, x1 := flowX(f, a), flowX(f, b)
	return flowSeg{Class: class, X: x0, W: max(x1-x0, 2), Title: fmt.Sprintf("%s: %s (%s to %s)", label, flowDur(s.End.Sub(s.Start)), f.at(s.Start), f.at(s.End))}
}

// at is a time in the filter's own zone, short enough for a tooltip.
func (f chartFilter) at(t time.Time) string {
	return t.In(f.Now.Location()).Format("Jan 2 15:04")
}

// flowTicks marks the axis: six evenly spaced times within a day, else local
// midnights every few days (at most about eight), so the labels are even.
func flowTicks(f chartFilter) []flowTick {
	var out []flowTick
	if f.Now.Sub(f.Since) <= 24*time.Hour {
		for i := range 6 {
			t := f.Since.Add(f.Now.Sub(f.Since) * time.Duration(i) / 5)
			out = append(out, flowTick{X: flowX(f, t), Label: t.In(f.Now.Location()).Format("15:04")})
		}
		return out
	}
	days := int(f.Now.Sub(f.Since) / (24 * time.Hour))
	step := 1 + days/8
	loc := f.Now.Location()
	s := f.Since.In(loc)
	t := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc)
	if t.Before(f.Since) {
		t = t.AddDate(0, 0, 1)
	}
	for ; t.Before(f.Now); t = t.AddDate(0, 0, step) {
		out = append(out, flowTick{X: flowX(f, t), Label: t.Format("Jan 2")})
	}
	return out
}

// flowDur is a duration in two units at most; ActivityDuration rounds under a minute to 0m.
func flowDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	}
	return usage.ActivityDuration(d)
}

// flowEdges are the upper bounds of the start-to-done buckets.
var (
	flowEdgeLabels = []string{"under 15 min", "15 min to 1 h", "1 to 4 h", "4 to 12 h", "12 h to 1 day", "1 to 3 days", "over 3 days"}
	flowEdgeSpans  = []time.Duration{15 * time.Minute, time.Hour, 4 * time.Hour, 12 * time.Hour, 24 * time.Hour, 72 * time.Hour, 1 << 62}
)

// flowDistribution buckets start-to-done seconds and names the middle one.
func flowDistribution(secs []float64) ([]flowBar, string) {
	if len(secs) == 0 {
		return nil, ""
	}
	counts := make([]float64, len(flowEdgeSpans))
	for _, s := range secs {
		d := time.Duration(s * float64(time.Second))
		counts[slices.IndexFunc(flowEdgeSpans, func(u time.Duration) bool { return d < u })]++
	}
	slices.Sort(secs)
	med := time.Duration(secs[len(secs)/2] * float64(time.Second))
	return flowBarsOf(flowEdgeLabels, counts, func(v float64) string { return strconv.Itoa(int(v)) }),
		chartsCount(len(secs), "task") + " finished in this window; the middle one took " + flowDur(med) + " from start to done."
}

// flowBarsOf scales values so the largest fills 100 units.
func flowBarsOf(labels []string, vals []float64, format func(float64) string) []flowBar {
	out := make([]flowBar, len(vals))
	for i, b := range webBarsOf(labels, vals, format) {
		out[i] = flowBar{Label: b.Label, Value: b.Value, Width: b.Width}
	}
	return out
}
