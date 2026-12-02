package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// flowGroup is one band of the time chart: a few usage classes in one color
// (K is the Audit page's color class, so the palettes match).
type flowGroup struct{ Key, Label, K string }

var flowGroups = []flowGroup{
	{"coding", "Coding", "editing"},
	{"reading", "Reading and researching", "reading"},
	{"testing", "Testing and building", "testing"},
	{"git", "Git", "git"},
	{"ci", "Waiting on CI", "ci"},
	{"me", "Waiting on me", "waiting"},
	{"thinking", "Thinking", "thinking"},
	{"background", "Background work", "task"},
	{"driving", "Driving the app", "driving"},
	{"other", "Other", "other"},
}

func flowGroupOf(class string) int {
	switch class {
	case usage.ClassCoding:
		return 0
	case usage.ClassReading, usage.ClassResearching:
		return 1
	case usage.ClassTesting, usage.ClassBuilding:
		return 2
	case usage.ClassGit:
		return 3
	case usage.ClassCI:
		return 4
	case usage.ClassWaitingMe:
		return 5
	case usage.ClassThinking:
		return 6
	case usage.ClassWaitingTask, usage.ClassLooping:
		return 7
	case usage.ClassDriving:
		return 8
	}
	return len(flowGroups) - 1
}

type flowBands struct {
	Key     []flowGroup
	Cols    []flowBandCol
	Width   int
	Step    string
	Finding string
}

// flowBandCol is one hour or day: its stacked segments (SVG units, 100 high).
type flowBandCol struct {
	X                  int
	Label, Title, Href string
	Rects              []flowBandRect
}

type flowBandRect struct {
	Y, H         int
	Class, Group string
}

// flowTimelineLink is the Audit window that reaches back to t.
func flowTimelineLink(now, t time.Time) string {
	age := now.Sub(t)
	for _, o := range tlWindows {
		if age <= o.Span {
			return "/timeline?since=" + o.Label
		}
	}
	return "/timeline?since=7d"
}

// flowBandsOf stacks agent time per bucket by usage class group: live spans
// for the last 7 days, rollup rows for older days.
func flowBandsOf(f chartFilter, items []activityItem, rolls []store.DayRollup) flowBands {
	step, name := 24*time.Hour, "day (UTC)"
	switch {
	case f.Window <= time.Hour:
		step, name = 5*time.Minute, "5 minutes"
	case f.Window <= 24*time.Hour:
		step, name = time.Hour, "hour"
	}
	first := f.Since.Truncate(step)
	n := int(f.Now.Sub(first)/step) + 1
	secs := make([][]float64, n)
	for i := range secs {
		secs[i] = make([]float64, len(flowGroups))
	}
	idx := func(t time.Time) int { return min(max(int(t.Sub(first)/step), 0), n-1) }
	for _, it := range items {
		for _, sp := range it.t.Spans {
			if sp.Class == usage.ClassIdle {
				continue
			}
			flowSplit(secs, first, step, laterOfTime(sp.Start, f.Since), earlierOfTime(sp.End, f.Now), flowGroupOf(sp.Class))
		}
	}
	for _, r := range rolls {
		if (f.Project == "" || r.Repo == f.Project) && (f.Model == "" || r.Model == f.Model) && (f.Kind == "" || r.Kind == f.Kind) {
			for c, s := range r.Seconds {
				secs[idx(r.Day)][flowGroupOf(c)] += float64(s)
			}
		}
	}
	return flowBandCols(f, first, step, name, secs)
}

// flowSplit adds the seconds of a..b to group g of each bucket it crosses.
func flowSplit(secs [][]float64, first time.Time, step time.Duration, a, b time.Time, g int) {
	if !b.After(a) {
		return
	}
	for i := max(int(a.Sub(first)/step), 0); i < len(secs) && i <= int(b.Sub(first)/step); i++ {
		lo, hi := laterOfTime(a, first.Add(time.Duration(i)*step)), earlierOfTime(b, first.Add(time.Duration(i+1)*step))
		if hi.After(lo) {
			secs[i][g] += hi.Sub(lo).Seconds()
		}
	}
}

// flowBandCols scales the buckets to the busiest and draws the columns.
func flowBandCols(f chartFilter, first time.Time, step time.Duration, name string, secs [][]float64) flowBands {
	out := flowBands{Key: flowGroups, Width: len(secs) * 10, Step: name}
	top, all, wait := 0.0, 0.0, 0.0
	for _, row := range secs {
		t := 0.0
		for g, v := range row {
			t += v
			if g == 5 {
				wait += v
			}
		}
		top, all = max(top, t), all+t
	}
	every := (len(secs) + 11) / 12
	layout := "Jan 2"
	if step < 24*time.Hour {
		layout = "15:04"
	}
	for i, row := range secs {
		start := first.Add(time.Duration(i) * step)
		c := flowBandCol{X: i*10 + 1, Href: flowTimelineLink(f.Now, start)} // +1 centers the 8-wide band on its day label
		if i%every == 0 {
			c.Label = start.In(f.Now.Location()).Format(layout)
		}
		var parts []string
		y := 100
		for g, v := range row {
			if v <= 0 {
				continue
			}
			h := max(int(v/top*100+0.5), 1)
			y -= h
			c.Rects = append(c.Rects, flowBandRect{Y: y, H: h, Class: "k-" + flowGroups[g].K, Group: flowGroups[g].Key})
			parts = append(parts, flowGroups[g].Label+" "+flowDur(time.Duration(v*float64(time.Second))))
		}
		c.Title = start.In(f.Now.Location()).Format("Mon Jan 2 15:04")
		if step == 24*time.Hour {
			c.Title = start.Format("Mon Jan 2") + " (UTC)"
		}
		c.Title += ": " + cmpOr(strings.Join(parts, ", "), "no agent time")
		out.Cols = append(out.Cols, c)
	}
	if all > 0 {
		out.Finding = fmt.Sprintf("Waiting on you was %d%% of agent time in this window.", int(wait/all*100+0.5))
	}
	return out
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// The long turns chart: a turn runs from a prompt to the agent stopping.
const flowLongTurn = 10 * time.Minute

type flowTurns struct {
	Bars    []flowBar
	Long    []flowLong
	Summary string
	Note    string
}

// flowLong is one turn in the long tail, linked to its session.
type flowLong struct {
	When, Dur, Prompt, Session, Href string
}

type flowTurn struct {
	sid    string
	start  time.Time
	dur    time.Duration
	prompt string
}

var (
	flowTurnLabels = []string{"under 10 s", "10 to 30 s", "30 s to 1 min", "1 to 2 min", "2 to 5 min", "5 to 10 min", "10 to 30 min", "over 30 min"}
	flowTurnEdges  = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 30 * time.Minute, 1 << 62}
)

// flowTurnsIn is the finished turns of one session's events, in order. A
// prompt typed mid-turn restarts the turn; a session end drops an open one.
func flowTurnsIn(sid string, evs []usage.ActivityEvent) []flowTurn {
	var out []flowTurn
	var cur *flowTurn
	for _, e := range evs {
		if e.Agent != "" {
			continue
		}
		switch e.Kind {
		case model.UserPromptSubmit:
			if message.SystemTurn(e.Prompt) { // a system turn, not the owner
				continue
			}
			cur = &flowTurn{sid: sid, start: e.At, prompt: e.Prompt}
		case model.Stop, model.StopFailure:
			if cur != nil {
				cur.dur = e.At.Sub(cur.start)
				out, cur = append(out, *cur), nil
			}
		case model.SessionEnd:
			cur = nil
		}
	}
	return out
}

func flowTurnsOf(f chartFilter, byID map[string]model.Session, evs map[string][]usage.ActivityEvent) flowTurns {
	var turns []flowTurn
	for sid, es := range evs {
		if s, ok := byID[sid]; ok && f.sessionWanted(s) {
			turns = append(turns, slices.DeleteFunc(flowTurnsIn(sid, es), func(t flowTurn) bool { return t.start.Before(f.Since) })...)
		}
	}
	out := flowTurns{}
	if f.Window > flowLive {
		out.Note = "Hook events are kept for 7 days, so this shows the last 7 days."
	}
	if len(turns) == 0 {
		return out
	}
	slices.SortFunc(turns, func(a, b flowTurn) int { return int(b.dur - a.dur) }) // longest first
	counts := make([]float64, len(flowTurnEdges))
	for _, t := range turns {
		counts[slices.IndexFunc(flowTurnEdges, func(u time.Duration) bool { return t.dur < u })]++
	}
	out.Bars = flowBarsOf(flowTurnLabels, counts, func(v float64) string { return fmt.Sprint(int(v)) })
	for i := range out.Bars {
		out.Bars[i].Long = flowTurnEdges[i] > flowLongTurn
	}
	nLong := 0
	for _, t := range turns {
		if t.dur < flowLongTurn {
			break
		}
		nLong++
		if len(out.Long) < 10 {
			s := byID[t.sid]
			out.Long = append(out.Long, flowLong{When: f.at(t.start), Dur: flowDur(t.dur), Prompt: servewebText(t.prompt, 80), Session: servewebText(flowShort(s), 40), Href: "/code/" + t.sid})
		}
	}
	out.Summary = fmt.Sprintf("%d turns; the middle one took %s and the slowest tenth took %s or more. %d ran past %d minutes.",
		len(turns), flowDur(turns[len(turns)/2].dur), flowDur(turns[len(turns)/10].dur), nLong, int(flowLongTurn.Minutes()))
	return out
}

// flowShort is a session's project and branch, for a link's label.
func flowShort(s model.Session) string {
	if s.Repo == "" && s.Branch == "" {
		return s.ID
	}
	return cmpOr(s.Repo[strings.LastIndex(s.Repo, "/")+1:], "?") + "@" + s.Branch
}
