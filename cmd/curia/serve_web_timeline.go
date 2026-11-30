package main

import (
	"cmp"
	"net/url"
	"path/filepath"
	"slices"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/usage"
)

func init() {
	registerWebScreen(webScreen{
		Name: "timeline", Path: "/timeline", Title: "Timeline", Order: 60, Tmpl: webTmpl("timeline"),
		Assets: []string{"timeline.css"},
		Page:   webTimeline, Panels: map[string]webData{"main": webTimeline},
	})
}

type servewebEvent struct{ At, Who, Kind, Line string }

// The drawing's geometry, in SVG units (the page scales it).
const (
	tlLabelW, tlPlotW = 150, 650
	tlRowH, tlHeadH   = 22, 20
)

// tlWindows are the windows the links offer; the first is the default.
var tlWindows = []struct {
	Label string
	Span  time.Duration
}{{"6h", 6 * time.Hour}, {"24h", 24 * time.Hour}, {"7d", 7 * 24 * time.Hour}}

// tlStep is the tick spacing and label layout per window.
var tlStep = map[time.Duration]struct {
	Every  time.Duration
	Layout string
}{6 * time.Hour: {time.Hour, "15:04"}, 24 * time.Hour: {4 * time.Hour, "15:04"}, 7 * 24 * time.Hour: {24 * time.Hour, "Mon 02"}}

const tlAxisH = 18

type servewebTick struct {
	X     int
	Label string
}

// tlTicks are the axis ticks inside the window at whole steps of local time
// (a day step is local midnight).
func tlTicks(now time.Time, span time.Duration) []servewebTick {
	st := tlStep[span]
	if st.Every <= 0 {
		return nil
	}
	next := func(t time.Time) time.Time {
		if st.Every == 24*time.Hour { // a calendar day: 23 or 25 hours when the clocks change
			return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
		}
		return t.Add(st.Every)
	}
	since := now.Add(-span)
	t := time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, since.Location())
	for t.Before(since) {
		t = next(t)
	}
	var out []servewebTick
	for ; t.Before(now); t = next(t) {
		out = append(out, servewebTick{tlX(t, since, span), t.Format(st.Layout)})
	}
	return out
}

// tlSections are the lane groups in the order shown, each with its lanes; the
// lanes of sessions without a task are split into one section per project
// (their lanes are already sorted by project, and a sub-agent lane follows its session's).
func tlSections(lanes []*servewebLane) []servewebGroup {
	var out []servewebGroup
	for _, g := range tlGroups {
		for _, l := range lanes {
			if l.Group != g {
				continue
			}
			name := g
			if l.Project != "" {
				name += " · " + l.Project
			}
			if n := len(out); n == 0 || out[n-1].Name != name {
				out = append(out, servewebGroup{Name: name})
			}
			out[len(out)-1].Rows = append(out[len(out)-1].Rows, l)
		}
	}
	return out
}

// tlGroups are the lane groups in the order shown.
var tlGroups = []string{"Running", "Needs decision", "Review", "Blocked", "Done", "Other tasks", "Sessions without a task"}

type servewebBar struct {
	X, W, Y int
	Class   string // working, cmd, ci, waiting or idle
}

type servewebMark struct {
	X, Y  int
	Class string // ticket, answer, review or failed
}

type servewebLane struct {
	Label                     string
	Title                     string // the tooltip: a session's short id
	key                       string // sorts a session lane: project, then branch
	Project                   string // a session-without-a-task lane: its project (repository, else directory)
	Y                         int
	Group                     string
	Bars                      []servewebBar
	Marks                     []servewebMark
	Working, Waiting, Idle    time.Duration
	Cmd, CI, Task             time.Duration
	Sub                       bool   // a sub-agent's lane: its own work, drawn as working
	Href                      string // a sub-agent's lane links to its conversation
	Tickets, Answers, Reviews int
	Failed                    int
	Tokens                    int64 // a sub-agent's input plus output tokens
	spans                     []usage.Span
	fails                     []time.Time // interrupted tool calls
}

type servewebGroup struct {
	Name string
	Y    int
	Rows []*servewebLane
}

type servewebWindowLink struct {
	Label, Href string
	Current     bool
}

type servewebLanes struct {
	Links  []servewebWindowLink
	Query  string // "" or "?since=...", so a refetch of the panel keeps the window
	Height int
	AxisY  int
	Ticks  []servewebTick
	Width  int
	LabelW int
	NowX   int
	Groups []servewebGroup
	Lanes  []*servewebLane // the table fallback, in drawing order
	Events []servewebEvent
}

func webTimeline(w *serveWeb, c *webCtx) (any, error) {
	win := tlWindows[0]
	for _, o := range tlWindows {
		if c.Query.Get("since") == o.Label {
			win = o
		}
	}
	out := servewebLanes{Width: tlLabelW + tlPlotW, LabelW: tlLabelW, NowX: tlLabelW + tlPlotW}
	if win != tlWindows[0] {
		out.Query = "?since=" + win.Label
	}
	for _, o := range tlWindows {
		out.Links = append(out.Links, servewebWindowLink{o.Label, "/timeline?since=" + o.Label, o == win})
	}
	lanes, err := tlBuild(w, c, win.Span)
	if err != nil {
		return out, err
	}
	y := 0
	for _, g := range tlSections(lanes) {
		rows := g.Rows
		grp := servewebGroup{Name: g.Name, Y: y + 14}
		y += tlHeadH
		for _, l := range rows {
			l.Y = y
			tlDraw(l, c.Now.Add(-win.Span), win.Span)
			y += tlRowH
		}
		grp.Rows = rows
		out.Groups = append(out.Groups, grp)
		out.Lanes = append(out.Lanes, rows...)
	}
	out.AxisY, out.Height = y, y+tlAxisH
	out.Ticks = tlTicks(c.Now, win.Span)
	evs, err := w.Store.Timeline(c.Ctx, store.TimelineQuery{Since: c.Now.Add(-servewebSince), Limit: servewebRowCap})
	for _, e := range evs {
		line := servewebText(e.Line, servewebTextLimit)
		if e.Kind == "turn_end" { // the agent's last words come from its transcript
			line = "turn ended"
		}
		out.Events = append(out.Events, servewebEvent{e.At.UTC().Format("01-02 15:04:05"), servewebText(timelineWho(e), 12), servewebText(e.Kind, 30), line})
	}
	return out, err
}

// tlBuild makes one lane per task and per session without a task: the spans
// come from `curia time`'s own classifier, the markers from the timeline's
// events, the group from the task's derived status.
func tlBuild(w *serveWeb, c *webCtx, span time.Duration) ([]*servewebLane, error) {
	cards, err := taskCards(c.Ctx, w.Store, c.Now)
	if err != nil {
		return nil, err
	}
	since := c.Now.Add(-span)
	items, err := activityItems(c.Ctx, w.Store, c.Now, since, activityRulesFor(w.Activity.Rules), max(cmp.Or(w.Activity.IdleCap, 30*time.Minute), time.Minute), w.Activity.TaskTypes, activityOpts{})
	if err != nil {
		return nil, err
	}
	evs, err := w.Store.Timeline(c.Ctx, store.TimelineQuery{Since: since, Limit: 1000})
	if err != nil {
		return nil, err
	}
	agents, err := w.Store.ListSubagents(c.Ctx)
	if err != nil {
		return nil, err
	}
	byKey, lanes := tlLanes(cards, items, agents)
	for _, e := range evs {
		l := byKey[e.TaskID]
		if l == nil {
			l = byKey[e.SessionID]
		}
		if l != nil {
			tlMark(l, e, since, span)
		}
	}
	// A task with nothing in the window is shown only while it needs attention.
	return slices.DeleteFunc(lanes, func(l *servewebLane) bool {
		return len(l.spans) == 0 && len(l.fails) == 0 && len(l.Marks) == 0 && !slices.Contains(tlGroups[:4], l.Group)
	}), nil
}

// tlLanes makes the task lanes, then a lane per session without a task and
// the sub-agent lanes under each, with every span of the window in its lane.
func tlLanes(cards []task.Card, items []activityItem, agents map[string][]model.Subagent) (map[string]*servewebLane, []*servewebLane) {
	byKey := map[string]*servewebLane{}
	kids := map[*servewebLane][]*servewebLane{}
	var lanes, loose []*servewebLane
	for _, k := range cards {
		g := tlGroupOf(k.Status, len(k.WaitingOn) > 0)
		l := &servewebLane{Group: g, Label: servewebText(k.Task.ID+" "+k.Task.Title, 40)}
		byKey[k.Task.ID] = l
		lanes = append(lanes, l)
	}
	for _, it := range items {
		key := it.s.TaskID
		if byKey[key] == nil || key == "" {
			key = it.s.ID
			if byKey[key] == nil {
				byKey[key] = &servewebLane{Group: tlGroups[6], Label: sessionLabel(it.s), Title: shortSessionID(it.s.ID), Project: servewebProject(it.s), key: servewebProject(it.s) + "\x00" + it.s.Branch}
				loose = append(loose, byKey[key])
			}
		}
		byKey[key].spans = append(byKey[key].spans, it.t.Spans...)
		byKey[key].fails = append(byKey[key].fails, it.t.Failed...)
		tlAddSubLanes(kids, byKey[key], it, agents[it.s.ID])
	}
	slices.SortStableFunc(loose, func(a, b *servewebLane) int { return cmp.Compare(a.key, b.key) })
	lanes = append(lanes, loose...)
	return byKey, tlWithSubLanes(lanes, kids)
}

// tlAddSubLanes gives a session's lane one lane per sub-agent that ran in the window.
func tlAddSubLanes(kids map[*servewebLane][]*servewebLane, parent *servewebLane, it activityItem, rows []model.Subagent) {
	for id, sp := range it.agents {
		if len(sp) > 0 {
			kids[parent] = append(kids[parent], tlSubLane(it.s, id, sp, rows))
		}
	}
}

// tlWithSubLanes puts each session's sub-agents after its lane, in the order
// they started, in the lane's group.
func tlWithSubLanes(lanes []*servewebLane, kids map[*servewebLane][]*servewebLane) []*servewebLane {
	out := make([]*servewebLane, 0, len(lanes))
	for _, l := range lanes {
		out = append(out, l)
		slices.SortFunc(kids[l], func(a, b *servewebLane) int { return a.spans[0].Start.Compare(b.spans[0].Start) })
		for _, k := range kids[l] {
			k.Group, k.Project = l.Group, l.Project
			out = append(out, k)
		}
	}
	return out
}

// tlSubLane is one sub-agent's lane under its session's: its label is the
// description it was given, else its type, else its id; the lane links to its
// conversation on the Code panel.
func tlSubLane(s model.Session, id string, spans []usage.Span, rows []model.Subagent) *servewebLane {
	l := &servewebLane{Sub: true, Title: id, spans: spans, Href: "/code/" + url.PathEscape(s.ID) + "?agent=" + url.QueryEscape(id)}
	label := shortSessionID(id)
	for _, r := range rows {
		if r.AgentID == id {
			label = cmp.Or(r.Description, r.AgentType, label)
			l.Tokens = r.TokensIn + r.TokensOut
			break
		}
	}
	l.Label = servewebText(label, 40)
	return l
}

// tlGroupOf names the lane group of a task status; a task waiting on others
// that are not done is Blocked unless it is done, dropped or still backlog.
func tlGroupOf(st model.TaskStatus, blocked bool) string {
	switch {
	case blocked && st != model.TaskDone && st != model.TaskDropped && st != model.TaskBacklog:
		return "Blocked"
	case st == model.TaskRunning:
		return "Running"
	case st == model.TaskNeedsDecision:
		return "Needs decision"
	case st == model.TaskReview:
		return "Review"
	case st == model.TaskDone:
		return "Done"
	}
	return "Other tasks"
}

// sessionLabel names a session by its repository, branch and tmux window; a
// session with no repository is named by its short id (filepath.Base("") is ".").
func sessionLabel(s model.Session) string {
	name := shortSessionID(s.ID)
	if s.Repo != "" {
		name = filepath.Base(s.Repo) + branchAt(s.Branch)
	}
	if s.TmuxWindow != "" {
		name += " · " + s.TmuxWindow
	}
	return servewebText(name, 40)
}

func shortSessionID(id string) string { return id[:min(8, len(id))] }

func tlX(at, since time.Time, span time.Duration) int {
	f := float64(at.Sub(since)) / float64(span)
	return tlLabelW + int(max(0, min(1, f))*tlPlotW)
}

func tlMark(l *servewebLane, e model.TimelineEvent, since time.Time, span time.Duration) {
	class := ""
	switch e.Kind {
	case "ticket_raised":
		class, l.Tickets = "ticket", l.Tickets+1
	case string(model.StatusAnswered), string(model.StatusConfirmed), string(model.StatusOverridden):
		class, l.Answers = "answer", l.Answers+1
	case "review_opened":
		class, l.Reviews = "review", l.Reviews+1
	case "action_denied":
		class, l.Failed = "failed", l.Failed+1
	default:
		return
	}
	l.Marks = append(l.Marks, servewebMark{X: tlX(e.At, since, span), Class: class})
}

// tlLongCmd and tlLongBash are how long a tool call runs before its bar says
// it is a command; a Bash call is one sooner.
const (
	tlLongCmd  = 2 * time.Minute
	tlLongBash = 30 * time.Second
)

// tlClass is a span's bar class: a CI wait is ci; a Bash call in flight for
// tlLongBash or more (whatever its class), or a test, build, git or other
// tool call for tlLongCmd or more, is cmd; waiting on me is waiting.
// shortcut: a long MCP call also reads as a command; revisit if that misleads.
func tlClass(s usage.Span) string {
	if s.Bash && s.Class != usage.ClassCI && s.Class != usage.ClassWaitingTask && s.End.Sub(s.Start) >= tlLongBash {
		return "cmd"
	}
	switch s.Class {
	case usage.ClassWaitingMe:
		return "waiting"
	case usage.ClassCI:
		return "ci"
	case usage.ClassTesting, usage.ClassBuilding, usage.ClassGit, usage.ClassOther:
		if s.End.Sub(s.Start) >= tlLongCmd {
			return "cmd"
		}
	case usage.ClassWaitingTask:
		return "task"
	}
	return "working"
}

// tlDraw turns a lane's spans into bars: working, cmd, ci and waiting from
// the classes, idle for the gaps between them.
func tlDraw(l *servewebLane, since time.Time, span time.Duration) {
	slices.SortFunc(l.spans, func(a, b usage.Span) int { return a.Start.Compare(b.Start) })
	var end time.Time
	bar := func(a, b time.Time, class string) {
		if x0, x1 := tlX(a, since, span), tlX(b, since, span); x1 > x0 {
			l.Bars = append(l.Bars, servewebBar{X: x0, W: x1 - x0, Y: l.Y + 4, Class: class})
		}
	}
	for _, s := range l.spans {
		class, d := tlClass(s), s.End.Sub(s.Start)
		if l.Sub {
			class = "working"
		}
		switch class {
		case "waiting":
			l.Waiting += d
		case "task":
			l.Task += d
		case "cmd":
			l.Cmd += d
		case "ci":
			l.CI += d
		default:
			l.Working += d
		}
		if !end.IsZero() && s.Start.After(end) {
			bar(end, s.Start, "idle")
			l.Idle += s.Start.Sub(end)
		}
		bar(s.Start, s.End, class)
		if s.End.After(end) {
			end = s.End
		}
	}
	for _, at := range l.fails {
		l.Failed++
		l.Marks = append(l.Marks, servewebMark{X: tlX(at, since, span), Class: "failed"})
	}
	for i := range l.Marks {
		l.Marks[i].Y = l.Y
	}
}

// WorkingT, WaitingT and IdleT are the lane's durations as `curia time` prints them.
func (l *servewebLane) WorkingT() string { return usage.ActivityDuration(l.Working) }
func (l *servewebLane) CmdT() string     { return usage.ActivityDuration(l.Cmd) }
func (l *servewebLane) CIT() string      { return usage.ActivityDuration(l.CI) }
func (l *servewebLane) WaitingT() string { return usage.ActivityDuration(l.Waiting) }
func (l *servewebLane) TaskT() string    { return usage.ActivityDuration(l.Task) }
func (l *servewebLane) IdleT() string    { return usage.ActivityDuration(l.Idle) }

// TokensT is a sub-agent lane's tokens; a session's lane has none of its own.
func (l *servewebLane) TokensT() string {
	if !l.Sub {
		return ""
	}
	return usage.TokensCell(int(min(l.Tokens, 1<<31-1)), true)
}
