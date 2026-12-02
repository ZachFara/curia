package main

import (
	"cmp"
	"context"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/transcript"
	"github.com/ZachFara/curia/internal/ui"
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
	tlLabelW, tlPlotW = 290, 850
	tlLabelMax        = 44     // characters of a lane label; the tooltip and the table keep the full text
	tlRowH, tlHeadH   = 29, 20 // a row is the 14px bar and the 7px event rail under it
)

// tlWindows are the windows the links offer, shortest first; tlDefault is the one shown without ?since=.
var (
	tlWindows = []tlWindow{{"1h", time.Hour}, {"6h", 6 * time.Hour}, {"24h", 24 * time.Hour}, {"7d", 7 * 24 * time.Hour}}
	tlDefault = tlWindows[1]
)

type tlWindow struct {
	Label string
	Span  time.Duration
}

// tlStep is the tick spacing and label layout per window.
var tlStep = map[time.Duration]struct {
	Every  time.Duration
	Layout string
}{time.Hour: {10 * time.Minute, "15:04"}, 6 * time.Hour: {time.Hour, "15:04"}, 24 * time.Hour: {4 * time.Hour, "Mon 15:04"}, 7 * 24 * time.Hour: {24 * time.Hour, "Mon 02"}}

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
// tlLayout stacks the sections down the drawing: each group's header, its note
// when it has quiet lanes, then its rows (drawn and given their bars). It returns
// the groups, the drawn lanes in order, and the y below the last row.
func tlLayout(sections []servewebGroup, since time.Time, span time.Duration, view tlView) ([]servewebGroup, []*servewebLane, int) {
	var groups []servewebGroup
	var lanes []*servewebLane
	y := 0
	for _, g := range sections {
		grp := servewebGroup{Name: g.Name, Y: y + 14, Quiet: g.Quiet, Note: g.Note}
		y += tlHeadH
		if g.Note != "" {
			grp.NoteY = y + 14
			y += tlHeadH
		}
		for _, l := range g.Rows {
			l.Y = y
			tlDraw(l, since, span)
			tlBuckets(l, view)
			y += tlRowH
		}
		grp.Rows = g.Rows
		groups = append(groups, grp)
		lanes = append(lanes, g.Rows...)
	}
	return groups, lanes, y
}

// tlSections are the lane groups in the order shown, each with its lanes and its
// quiet lanes; a group with only quiet lanes still gets a section, with its note.
func tlSections(lanes, quiet []*servewebLane) []servewebGroup {
	var out []servewebGroup
	for _, g := range tlGroups {
		for _, l := range lanes {
			if l.Group != g {
				continue
			}
			name := g
			if l.Project != "" && l.Project != "/" {
				name += " · " + l.Project
			}
			if n := len(out); n == 0 || out[n-1].Name != name {
				out = append(out, servewebGroup{Name: name})
			}
			out[len(out)-1].Rows = append(out[len(out)-1].Rows, l)
		}
		out = tlAddQuiet(out, quiet, g)
	}
	return out
}

// tlAddQuiet gives group g its quiet lanes and note, making its section if it has none.
func tlAddQuiet(out []servewebGroup, quiet []*servewebLane, g string) []servewebGroup {
	q := slices.DeleteFunc(slices.Clone(quiet), func(l *servewebLane) bool { return l.Group != g })
	if len(q) == 0 {
		return out
	}
	i := slices.IndexFunc(out, func(x servewebGroup) bool { return x.Name == g })
	if i < 0 {
		out = append(out, servewebGroup{Name: g})
		i = len(out) - 1
	}
	out[i].Quiet, out[i].Note = q, tlNote(g, len(q))
	return out
}

// tlNote is the muted line under a group's header: how many of its tasks had no activity here.
func tlNote(group string, n int) string {
	s := strconv.Itoa(n) + " " + strings.ToLower(group)
	if !strings.Contains(s, "task") {
		s += " tasks"
	}
	return s + " with no activity here"
}

// tlGroups are the lane groups in the order shown.
var tlGroups = []string{"Running", "Needs decision", "Review", "Blocked", "Done", "Other tasks", "Sessions without a task"}

type servewebBar struct {
	X, W, Y int
	Class   string // working, cmd, ci, waiting, task or idle
	Kind    string // the state (usage.FineStates, or a rule-made class)
	Bucket  string // what the view draws it as (tlBuckets)
}

// tlEvents are the point events drawn on a lane's rail, one shape and token color each (see timeline.css).
var tlEvents = []struct{ Class, Label string }{
	{"ticket", "decision raised"},
	{"answered", "decision answered"},
	{"confirmed", "decision confirmed"},
	{"overridden", "decision overridden"},
	{"review", "review opened"},
	{"failed", "failed"},
}

type servewebMark struct {
	X, Y  int
	Class string // a tlEvents class
	N     int    // marks merged into this one
	Title string // its tooltip: the kind and the times
	Times string // the merged marks' times, comma-joined
}

type servewebLane struct {
	Label                     string
	Title                     string // the tooltip: a session's short id
	key                       string // sorts a session lane: project, then branch
	Project                   string // a session-without-a-task lane: its project (repository, else directory)
	Repo                      string // the project the filter matches: a task's repository, a session's project
	Y                         int
	Group                     string
	Bars                      []servewebBar
	Marks                     []servewebMark
	Working, Waiting, Idle    time.Duration
	Fine                      map[string]time.Duration // time by state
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
	Name  string
	Y     int
	Rows  []*servewebLane
	Quiet []*servewebLane // lanes not drawn: no activity in the window
	Note  string          // the muted line for Quiet
	NoteY int
}

type servewebWindowLink struct {
	Label, Href string
	Current     bool
}

type servewebLanes struct {
	Links    []servewebWindowLink
	Query    string   // "" or "?since=...&project=...", so a refetch of the panel keeps both
	Since    string   // the window's label, for the project form
	Project  string   // the project filter, "" for all
	View     string   // the view named in the page's ?view=, kept by the filter, the window links and the panel refetch
	Projects []string // every project with a lane in the window
	Pie      tlPie    // the donut of the view; no slices when there is no time
	Legend   []legendItem
	Menu     servewebViewMenu
	Height   int
	AxisY    int
	Ticks    []servewebTick
	Hist     tlHist // what all the agents were doing, per slot of the window
	Width    int
	LabelW   int
	NowX     int
	Groups   []servewebGroup
	Lanes    []*servewebLane // the table fallback, in drawing order
	Heads    []string        // the lane table's columns that have a figure in some lane
	Cols     int             // the lane table's column count
	Table    []tlTableGroup
	Events   []servewebEvent
}

func webTimeline(w *serveWeb, c *webCtx) (any, error) {
	win := tlDefault
	for _, o := range tlWindows {
		if c.Query.Get("since") == o.Label {
			win = o
		}
	}
	out := servewebLanes{Width: tlLabelW + tlPlotW, LabelW: tlLabelW, NowX: tlLabelW + tlPlotW, Since: win.Label}
	view := loadView(c.Query.Get("view"), w.Activity)
	out.Menu = viewMenuOf(c, view, "/timeline")
	out.Menu.Events = tlEvents
	lanes, quiet, err := tlBuild(c.Ctx, w.Store, w.Activity, c.Now, win.Span)
	if err != nil {
		return out, err
	}
	out.Projects = tlProjects(lanes)
	if p := c.Query.Get("project"); slices.Contains(out.Projects, p) {
		out.Project = p
		lanes = tlFilter(lanes, p)
		quiet = tlFilter(quiet, p)
	}
	if c.Query.Get("view") != "" {
		out.View = view.Name
	}
	tlLinks(&out, win)
	var y int
	out.Groups, out.Lanes, y = tlLayout(tlSections(lanes, quiet), c.Now.Add(-win.Span), win.Span, view)
	out.AxisY, out.Height = y, y+tlAxisH
	tlCharts(&out, view, c.Now.Add(-win.Span), win.Span)
	out.Heads, out.Table = tlTable(out.Groups)
	out.Cols = len(out.Heads) + 1
	out.Ticks = tlTicks(c.Now, win.Span)
	evs, err := w.Store.Timeline(c.Ctx, store.TimelineQuery{Since: c.Now.Add(-servewebSince), Limit: servewebRowCap})
	out.Events = tlEventRows(evs)
	return out, err
}

// tlCharts fills the pie (with each row's view node, for its tick box), the legend and the histogram.
func tlCharts(out *servewebLanes, view tlView, since time.Time, span time.Duration) {
	out.Pie = tlPieOf(out.Lanes, view)
	rows := map[string]servewebViewRow{}
	for _, r := range out.Menu.Rows {
		rows[r.ID] = r
		if r.Group && r.Open && !r.Hidden && !r.Off {
			out.Pie.Split = append(out.Pie.Split, tlPieSplit{r.Name, r.Path})
		}
	}
	var order []string
	labels := map[string]string{}
	for i, s := range out.Pie.Slices {
		out.Pie.Slices[i].Path, out.Pie.Slices[i].Group = rows[s.ID].Path, rows[s.ID].Group
		out.Pie.Slices[i].Without = tlWithout(view, s.ID)
		if !s.Off {
			order = append(order, s.ID)
			labels[s.ID] = s.Label
		}
	}
	tlPieTips(out, view)
	out.Legend = tlLegend(out.Pie, view)
	out.Hist = tlHistOf(out.Lanes, view, order, labels, since, span)
}

// tlPieTips gives each closed group slice its states' shares of the whole pie, largest first, for the hover card.
func tlPieTips(out *servewebLanes, view tlView) {
	fine := map[string]int64{}
	var total int64
	for _, l := range out.Lanes {
		if l.Sub {
			continue
		}
		for state, d := range l.Fine {
			if _, shown := view.bucket(state); shown && !view.Res.PieOff[state] {
				fine[state] += int64(d)
				total += int64(d)
			}
		}
	}
	if total == 0 {
		return
	}
	for i, s := range out.Pie.Slices {
		for _, r := range out.Menu.Rows {
			if r.ID == s.ID && r.Group && !s.Off {
				out.Pie.Slices[i].Parts = tlPieParts(out.Menu.Rows, r.Path+".", fine, total)
			}
		}
	}
}

// tlPieParts are the states under path (a group's) with time, largest first, as shares of total.
func tlPieParts(rows []servewebViewRow, path string, fine map[string]int64, total int64) []tlPiePart {
	var kids []servewebViewRow
	for _, r := range rows {
		if strings.HasPrefix(r.Path, path) && !r.Group && fine[r.ID] > 0 {
			kids = append(kids, r)
		}
	}
	slices.SortStableFunc(kids, func(a, b servewebViewRow) int { return cmp.Compare(fine[b.ID], fine[a.ID]) })
	out := make([]tlPiePart, len(kids))
	for i, r := range kids {
		pct := "<1%"
		if p := fine[r.ID] * 100 / total; p > 0 {
			pct = strconv.FormatInt(p, 10) + "%"
		}
		out[i] = tlPiePart{r.ID, r.Name, pct}
	}
	return out
}

// tlWithout names the states under the closed group id that are left out of the pie.
func tlWithout(view tlView, id string) string {
	rows, _ := viewRows(view.View.Nodes, "", 0, false, nil, nil)
	prefix := ""
	for _, r := range rows {
		if r.ID == id && r.Group {
			prefix = r.Path + "."
		}
	}
	var out []string
	for _, r := range rows {
		if prefix != "" && strings.HasPrefix(r.Path, prefix) && !r.Group && view.Res.PieOff[r.ID] {
			out = append(out, r.Name)
		}
	}
	return strings.Join(out, ", ")
}

// tlEventRows are the rows of the events table.
func tlEventRows(evs []model.TimelineEvent) (out []servewebEvent) {
	for _, e := range evs {
		line := servewebText(e.Line, servewebTextLimit)
		if e.Kind == "turn_end" { // the agent's last words come from its transcript
			line = "turn ended"
		}
		out = append(out, servewebEvent{e.At.UTC().Format("01-02 15:04:05"), servewebText(timelineWho(e), 12), servewebText(e.Kind, 30), line})
	}
	return out
}

// tlBuild makes one lane per task and per session without a task: the spans
// come from `curia time`'s own classifier, the markers from the timeline's
// events, the group from the task's derived status.
func tlBuild(ctx context.Context, st *store.Store, act config.Activity, now time.Time, span time.Duration) (drawn, quiet []*servewebLane, err error) {
	cards, err := taskCards(ctx, st, now)
	if err != nil {
		return nil, nil, err
	}
	since := now.Add(-span)
	items, err := activityItems(ctx, st, now, since, activityRulesFor(act.Rules), max(cmp.Or(act.IdleCap, 15*time.Minute), time.Minute), act.TaskTypes, activityOpts{})
	if err != nil {
		return nil, nil, err
	}
	evs, err := st.Timeline(ctx, store.TimelineQuery{Since: since, Limit: 1000})
	if err != nil {
		return nil, nil, err
	}
	agents, err := st.ListSubagents(ctx)
	if err != nil {
		return nil, nil, err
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
	drawn, quiet = tlSplitQuiet(lanes)
	return drawn, quiet, nil
}

// tlSplitQuiet splits off the lanes with nothing in the window (no span, failure or
// marked event): they are not drawn, and their group's note counts them.
func tlSplitQuiet(lanes []*servewebLane) (drawn, quiet []*servewebLane) {
	for _, l := range lanes {
		if len(l.spans) == 0 && len(l.fails) == 0 && len(l.Marks) == 0 {
			quiet = append(quiet, l)
		} else {
			drawn = append(drawn, l)
		}
	}
	return drawn, quiet
}

// tlLanes makes the task lanes, then a lane per session without a task and
// the sub-agent lanes under each, with every span of the window in its lane.
func tlLanes(cards []task.Card, items []activityItem, agents map[string][]model.Subagent) (map[string]*servewebLane, []*servewebLane) {
	byKey := map[string]*servewebLane{}
	kids := map[*servewebLane][]*servewebLane{}
	var lanes, loose []*servewebLane
	for _, k := range cards {
		g := tlGroupOf(k.Status, len(k.WaitingOn) > 0)
		l := &servewebLane{Group: g, Label: servewebText(k.Task.ID+" "+k.Task.Title, tlLabelMax), Title: servewebText(k.Task.ID+" "+k.Task.Title+" ("+string(k.Status)+")", servewebTextLimit), Repo: ui.RepoName(k.Task.Repo)}
		byKey[k.Task.ID] = l
		lanes = append(lanes, l)
	}
	for _, it := range items {
		key := it.s.TaskID
		if byKey[key] == nil || key == "" {
			key = it.s.ID
			if byKey[key] == nil {
				byKey[key] = &servewebLane{Group: tlGroups[6], Label: sessionLabel(it.s), Title: shortSessionID(it.s.ID), Project: servewebProject(it.s), Repo: servewebProject(it.s), key: servewebProject(it.s) + "\x00" + it.s.Branch}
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
	for id, at := range it.agents {
		if len(at.Spans) > 0 {
			kids[parent] = append(kids[parent], tlSubLane(it.s, id, at, rows))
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
			k.Group, k.Project, k.Repo = l.Group, l.Project, l.Repo
			out = append(out, k)
		}
	}
	return out
}

// tlSubLane is one sub-agent's lane under its session's: its label is the
// description it was given, else its type, else its id; the lane links to its
// conversation on the Code panel.
func tlSubLane(s model.Session, id string, at usage.ActivityTime, rows []model.Subagent) *servewebLane {
	l := &servewebLane{Sub: true, Title: id, spans: at.Spans, fails: at.Failed, Href: "/code/" + url.PathEscape(s.ID) + "?agent=" + url.QueryEscape(id)}
	var desc, kind string
	for _, r := range rows {
		if r.AgentID == id {
			desc, kind = r.Description, r.AgentType
			l.Tokens = r.TokensIn + r.TokensOut
			break
		}
	}
	if desc == "" { // an old sub-agent has no linked row; Claude Code's meta file still names it
		desc = transcript.SubagentDescription(s.TranscriptPath, id)
	}
	l.Label = servewebText(cmp.Or(desc, kind, shortSessionID(id)), tlLabelMax)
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
	name := "session " + shortSessionID(s.ID)
	if s.Repo != "" {
		name = filepath.Base(s.Repo) + branchAt(s.Branch)
	}
	if s.TmuxWindow != "" {
		name += " · " + s.TmuxWindow
	}
	return servewebText(name, tlLabelMax)
}

// sessionLabelAt tells same-named sessions apart by their start. The tmux window is left out and the
// name is cut before the date, so the date stays in view in a narrow chart label.
func sessionLabelAt(s model.Session) string {
	if s.StartedAt.IsZero() {
		return sessionLabel(s)
	}
	name := "session " + shortSessionID(s.ID)
	if s.Repo != "" {
		name = filepath.Base(s.Repo) + branchAt(s.Branch)
	}
	return servewebText(name, 24) + " · " + s.StartedAt.Local().Format("Jan 2 15:04")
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
		class, l.Answers = e.Kind, l.Answers+1
	case "review_opened":
		class, l.Reviews = "review", l.Reviews+1
	case "action_denied":
		class, l.Failed = "failed", l.Failed+1
	default:
		return
	}
	l.Marks = append(l.Marks, servewebMark{X: tlX(e.At, since, span), Class: class, Times: tlClock(e.At)})
}

func tlClock(t time.Time) string { return t.Local().Format("15:04:05") }

// tlLongCmd and tlLongBash are how long a tool call runs before its bar says
// it is a command; a Bash call is one sooner.
const (
	tlLongCmd  = 2 * time.Minute
	tlLongBash = 30 * time.Second
)

// tlClass is a span's bar class: a CI wait is ci; an unclassified Bash call of
// tlLongBash or more, or another unclassified tool call of tlLongCmd or more,
// is cmd; a test, build or version-control call keeps its class at every
// length (D-46); waiting on me is waiting.
// shortcut: a long MCP call also reads as a command; revisit if that misleads.
func tlClass(s usage.Span) string {
	if s.Bash && s.Class == usage.ClassOther && s.End.Sub(s.Start) >= tlLongBash {
		return "cmd"
	}
	switch s.Class {
	case usage.ClassWaitingMe, usage.ClassIdle:
		return "waiting"
	case usage.ClassCI:
		return "ci"
	case usage.ClassOther:
		if s.End.Sub(s.Start) >= tlLongCmd {
			return "cmd"
		}
	case usage.ClassWaitingTask, usage.ClassLooping:
		return "task"
	}
	return "working"
}

// tlDraw turns a lane's spans into bars: working, cmd, ci and waiting from
// the classes, idle for the gaps between them.
func tlDraw(l *servewebLane, since time.Time, span time.Duration) {
	slices.SortFunc(l.spans, func(a, b usage.Span) int { return a.Start.Compare(b.Start) })
	var end time.Time
	bar := func(a, b time.Time, class, kind string) {
		if x0, x1 := tlX(a, since, span), tlX(b, since, span); x1 > x0 {
			l.Bars = append(l.Bars, servewebBar{X: x0, W: x1 - x0, Y: l.Y + 4, Class: class, Kind: kind})
		}
	}
	for _, s := range l.spans {
		class, d := tlClass(s), s.End.Sub(s.Start)
		kind := tlFine(class, s)
		l.addFine(kind, d)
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
			bar(end, s.Start, "idle", "idle")
			l.Idle += s.Start.Sub(end)
			l.addFine("idle", s.Start.Sub(end))
		}
		bar(s.Start, s.End, class, kind)
		if s.End.After(end) {
			end = s.End
		}
	}
	for _, at := range l.fails {
		l.Failed++
		l.Marks = append(l.Marks, servewebMark{X: tlX(at, since, span), Class: "failed", Times: tlClock(at)})
	}
	l.Marks = tlMergeMarks(l.Marks)
	for i := range l.Marks {
		l.Marks[i].X, l.Marks[i].Y = l.Marks[i].X-3, l.Y+19 // the 7px shape centered on its time, under the bar
	}
}

func (l *servewebLane) addFine(kind string, d time.Duration) {
	if l.Fine == nil {
		l.Fine = map[string]time.Duration{}
	}
	l.Fine[kind] += d
}

// tlBuckets names each bar by what the view draws it as; a hidden state's bars are not drawn.
func tlBuckets(l *servewebLane, t tlView) {
	l.Bars = slices.DeleteFunc(l.Bars, func(b servewebBar) bool { _, shown := t.bucket(b.Kind); return !shown })
	for i := range l.Bars {
		l.Bars[i].Bucket, _ = t.bucket(l.Bars[i].Kind)
	}
}

// tlMergeGap is how close, in pixels, two events of one kind draw as one (the shape is 7 wide).
const tlMergeGap = 6

// tlTitleTimes is how many times a merged mark's tooltip lists.
const tlTitleTimes = 8

// tlMergeMarks folds events of one kind closer than tlMergeGap into the first
// of them; every mark gets a tooltip with its kind and the times, and a merged
// one a count (MIT-539, MIT-544).
func tlMergeMarks(marks []servewebMark) []servewebMark {
	slices.SortStableFunc(marks, func(a, b servewebMark) int { return cmp.Or(cmp.Compare(a.Class, b.Class), cmp.Compare(a.X, b.X)) })
	var out []servewebMark
	for _, m := range marks {
		if n := len(out); n > 0 && out[n-1].Class == m.Class && m.X-out[n-1].X < tlMergeGap {
			out[n-1].N++
			if out[n-1].N <= tlTitleTimes {
				out[n-1].Times += ", " + m.Times
			}
			continue
		}
		m.N = 1
		out = append(out, m)
	}
	for i := range out {
		label := tlEventLabel(out[i].Class)
		out[i].Title = label + " " + out[i].Times
		if out[i].N > 1 {
			out[i].Title = strconv.Itoa(out[i].N) + "x " + label + ": " + out[i].Times
			if out[i].N > tlTitleTimes {
				out[i].Title += " ..."
			}
		}
	}
	return out
}

func tlEventLabel(class string) string {
	for _, e := range tlEvents {
		if e.Class == class {
			return e.Label
		}
	}
	return class
}

// RailY is the y of the thin line the lane's events sit on.
func (l *servewebLane) RailY() int { return l.Y + 22 }

// PlotW is the width of the plot area.
func (servewebLanes) PlotW() int { return tlPlotW }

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

// tlLinks sets the panel's query and the window links; both keep the project.
func tlLinks(out *servewebLanes, win tlWindow) {
	q := url.Values{}
	if win != tlDefault {
		q.Set("since", win.Label)
	}
	if out.Project != "" {
		q.Set("project", out.Project)
	}
	if out.View != "" {
		q.Set("view", out.View)
	}
	if len(q) > 0 {
		out.Query = "?" + q.Encode()
	}
	for _, o := range tlWindows {
		q.Set("since", o.Label)
		out.Links = append(out.Links, servewebWindowLink{o.Label, "/timeline?" + q.Encode(), o == win})
	}
}

// tlProjects are the projects the filter offers, sorted; a task without a repository has none.
func tlProjects(lanes []*servewebLane) []string {
	var out []string
	for _, l := range lanes {
		if l.Repo != "" && !slices.Contains(out, l.Repo) {
			out = append(out, l.Repo)
		}
	}
	slices.Sort(out)
	return out
}

// tlFilter keeps the lanes of one project.
func tlFilter(lanes []*servewebLane, project string) []*servewebLane {
	return slices.DeleteFunc(slices.Clone(lanes), func(l *servewebLane) bool { return l.Repo != project })
}

// tlPieSlice is one bucket's share of the agents' time, in whole percent.
type tlPieSlice struct {
	ID, Label       string
	Def             string      // what the state means, shown beside the share
	Pct, Gap, Start int         // Gap is 100-Pct, Start the percent where the slice begins
	Zero            bool        // no time: listed last and muted
	Off             bool        // left out of the pie by the view: listed unticked, not drawn
	Path            string      // the view node behind it, for the tick box ("" when it cannot be toggled here)
	Group           bool        // a closed group: its name splits it into its states
	Without         string      // a closed group's states left out of the pie, e.g. "turn ended"
	Parts           []tlPiePart // a closed group's states and their shares, for the hover card
}

// tlPiePart is one state inside a group slice, as the hover card lists it.
type tlPiePart struct{ ID, Label, Pct string }

// tlPie is the share of agent time per bucket; Slices is empty when there is none.
// tlPieSplit is a group split into its states, offered for merging back.
type tlPieSplit struct{ Name, Path string }

type tlPie struct {
	Slices []tlPieSlice
	Split  []tlPieSplit // groups opened into their states
	Left   []string     // buckets left out of the pie by the view (the timeline still shows them)
}

// tlPieOf shares the time of the shown lanes among the view's buckets, in whole
// percents that add up to 100 (largest remainder), largest first, ties by
// name; a bucket with no time comes last.
// tlPieTime is the time of the shown, top-level lanes per pie bucket, and its total.
func tlPieTime(lanes []*servewebLane, t tlView) (map[string]int64, int64) {
	dur := map[string]int64{}
	var total int64
	for _, l := range lanes {
		if l.Sub {
			continue
		}
		for fine, d := range l.Fine {
			if id, shown := t.bucket(fine); shown && !t.Res.PieOff[fine] {
				dur[id] += int64(d)
				total += int64(d)
			}
		}
	}
	return dur, total
}

func tlPieOf(lanes []*servewebLane, t tlView) tlPie {
	dur, total := tlPieTime(lanes, t)
	parts := make([]tlPieSlice, 0, len(t.Res.Buckets))
	var left []string
	var off []tlPieSlice
	for _, it := range legendOf(t, dur) {
		if t.Res.PieOff[it.ID] {
			left = append(left, it.Label)
			off = append(off, tlPieSlice{ID: it.ID, Label: it.Label, Def: it.Def, Off: true})
			continue
		}
		parts = append(parts, tlPieSlice{ID: it.ID, Label: it.Label, Def: it.Def, Zero: it.Zero})
	}
	if total <= 0 { // nothing counted: still list what was left out, so it can be ticked back
		return tlPie{Slices: off, Left: left}
	}
	rem := make([]int64, len(parts))
	sum := 0
	for i := range parts {
		d := dur[parts[i].ID]
		parts[i].Pct, rem[i] = int(d*100/total), d*100%total
		sum += parts[i].Pct
	}
	for ; sum < 100; sum++ {
		best := 0
		for i := range rem {
			if rem[i] > rem[best] {
				best = i
			}
		}
		parts[best].Pct++
		rem[best] = -1
	}
	at := 0
	for i := range parts {
		parts[i].Start, parts[i].Gap, at = at, 100-parts[i].Pct, at+parts[i].Pct
	}
	return tlPie{Slices: append(parts, off...), Left: left}
}

// tlLegend is the key under the title: the pie's order, or the tree's when there is no time.
func tlLegend(p tlPie, t tlView) []legendItem {
	if len(p.Slices) == 0 {
		out := make([]legendItem, len(t.Res.Buckets))
		for i, b := range t.Res.Buckets {
			out[i] = legendItem{ID: b.ID, Label: b.Label, Def: b.Def}
		}
		return out
	}
	out := make([]legendItem, len(p.Slices))
	for i, s := range p.Slices {
		out[i] = legendItem{s.ID, s.Label, s.Def, s.Zero}
	}
	return out // the slices include the ones left out of the pie, which the lanes still draw
}

// tlCols are the lane table's figure columns, in order.
var tlCols = []struct {
	Head string
	Val  func(*servewebLane) string
}{
	{"Working", (*servewebLane).WorkingT},
	{"Running a command", (*servewebLane).CmdT},
	{"Waiting on CI", (*servewebLane).CIT},
	{"Waiting on you", (*servewebLane).WaitingT},
	{"Waiting on a task", (*servewebLane).TaskT},
	{"Idle", (*servewebLane).IdleT},
	{"Failed", func(l *servewebLane) string { return strconv.Itoa(l.Failed) }},
	{"Sub-agent tokens", (*servewebLane).TokensT},
	{"Tickets", func(l *servewebLane) string { return strconv.Itoa(l.Tickets) }},
	{"Answers", func(l *servewebLane) string { return strconv.Itoa(l.Answers) }},
	{"Reviews", func(l *servewebLane) string { return strconv.Itoa(l.Reviews) }},
}

type tlCell struct {
	V    string
	Zero bool // shown as a dash
}

type tlRow struct {
	Label, Title string
	Sub          bool
	Cells        []tlCell
}

type tlTableGroup struct {
	Name  string
	Rows  []tlRow
	Quiet []string // the lanes not drawn, "id title"
}

// tlTable is the lane table: one section per group, a dash for nothing, and no
// column that is nothing in every lane.
func tlTable(groups []servewebGroup) ([]string, []tlTableGroup) {
	var keep []int
	for i, c := range tlCols {
		if slices.ContainsFunc(groups, func(g servewebGroup) bool {
			return slices.ContainsFunc(g.Rows, func(l *servewebLane) bool { return !tlZero(c.Val(l)) })
		}) {
			keep = append(keep, i)
		}
	}
	heads := make([]string, len(keep))
	for j, i := range keep {
		heads[j] = tlCols[i].Head
	}
	out := make([]tlTableGroup, 0, len(groups))
	for _, g := range groups {
		tg := tlTableGroup{Name: g.Name}
		for _, l := range g.Quiet {
			tg.Quiet = append(tg.Quiet, cmp.Or(l.Title, l.Label))
		}
		for _, l := range g.Rows {
			r := tlRow{Label: l.Label, Title: cmp.Or(l.Title, l.Label), Sub: l.Sub}
			for _, i := range keep {
				v := tlCols[i].Val(l)
				r.Cells = append(r.Cells, tlCell{V: v, Zero: tlZero(v)})
			}
			tg.Rows = append(tg.Rows, r)
		}
		out = append(out, tg)
	}
	return heads, out
}

func tlZero(v string) bool { return v == "" || v == "0" || v == "0m" || v == "0 tok" }
