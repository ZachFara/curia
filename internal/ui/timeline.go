package ui

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
)

// timelinePage is how many events one read returns.
const timelinePage = 100

// timelineViews are the agent-time views v cycles through until WithViews gives the saved ones: the web View menu's built-in views.
var timelineViews = []string{"Simple", "Kinds of work", "Kinds of waiting", "Everything"}

// timelineWindows are the spans `w` cycles through; the first is the default.
var timelineWindows = []time.Duration{24 * time.Hour, 6 * time.Hour, 7 * 24 * time.Hour}

// TimelineFilter selects what the timeline view reads; Since is the start of its window.
type TimelineFilter struct {
	Since        time.Time
	Repo, TaskID string
	View         string // the name of the agent-time view (v)
}

// TimelineSource reads one page of events newest first: the events of f after the cursor event in the order (a zero cursor: from now), at most limit. The cursor is the last event of the page before, so events that share a time are neither skipped nor repeated.
type TimelineSource func(ctx context.Context, f TimelineFilter, after model.TimelineEvent, limit int) ([]model.TimelineEvent, error)

// TimelineTextFunc reads the whole stored text of one event (the list holds only its cut line); the view cleans and bounds it.
type TimelineTextFunc func(ctx context.Context, e model.TimelineEvent) (string, error)

// PieShare is one status's share of the agents' time in the window, in whole percent.
type PieShare struct {
	Label string
	Pct   int
}

// TimelinePieFunc reads how the agents' time in the window of f splits among statuses (the web timeline's donut); no shares: no time.
type TimelinePieFunc func(ctx context.Context, f TimelineFilter) ([]PieShare, error)

// TimelineOpenMsg asks the dashboard to open the existing view for an event: the agent detail for a session entry, the decide view for a ticket, the review view for a review.
type TimelineOpenMsg struct{ Event model.TimelineEvent }

// timelineTextLimit bounds the full text shown, in runes.
const timelineTextLimit = 4000

// timelineTarget is which existing view an event opens: "detail", "decide", "review" or "".
func timelineTarget(e model.TimelineEvent) string {
	switch {
	case e.SessionID != "" && (e.Kind == "session_start" || e.Kind == "session_end" || e.Kind == "turn_end"):
		return "detail"
	case e.SessionID != "" && (e.Kind == "ticket_raised" || e.Kind == "answered" || e.Kind == "confirmed" || e.Kind == "overridden"):
		return "decide"
	case e.TaskID != "" && (e.Kind == "review_opened" || e.Kind == "review_closed"):
		return "review"
	}
	return ""
}

// openFromTimeline opens the view for an event through the dashboard's own
// factories (the ones d, r and i use), or tells the timeline why not
// (read-only, inside an agent session, not available).
func (m Model) openFromTimeline(e model.TimelineEvent) (Model, tea.Cmd) {
	switch timelineTarget(e) {
	case "detail":
		if m.views["detail"] != nil {
			return m.showChild(m.views["detail"](e.SessionID))
		}
		return m.tellTimeline("the agent detail opens in the popup (curia ui)")
	case "decide":
		if m.views["decide"] != nil {
			return m.showChild(m.views["decide"](e.SessionID))
		}
		return m.tellTimeline(cmp.Or(m.noDecide, noticeNoAnswer))
	case "review":
		if m.views["review"] != nil {
			return m.showChild(m.views["review"](e.TaskID))
		}
		return m.tellTimeline(cmp.Or(m.noReview, noticeNoReview))
	}
	return m.tellTimeline("this entry has no view to open")
}

func (m Model) tellTimeline(text string) (Model, tea.Cmd) {
	var cmd tea.Cmd
	m.child, cmd = m.child.Update(timelineNoticeMsg{text})
	return m, wrapChild(m.childGen, cmd)
}

type timelineNoticeMsg struct{ text string }

// TimelineClosedMsg is sent when the timeline view closes.
type TimelineClosedMsg struct{}

// TimelineModel is the read-only timeline view (spec F25).
type TimelineModel struct {
	src    TimelineSource
	text   TimelineTextFunc // nil: the full view shows the line
	now    func() time.Time
	window int // index into timelineWindows
	repo   string
	task   string

	all    []model.TimelineEvent // every page read, newest first
	evs    []model.TimelineEvent // all of the shown kind (every kind when kind is "")
	kind   string                // the kind f shows
	pie    bool                  // g: the split of agent time is shown
	view   int                   // v: the index in views the split is read for
	views  []string              // the view names v cycles through
	pieSrc TimelinePieFunc
	shares []PieShare
	pieErr error
	more   bool     // the last page was full
	top    int      // index of the first event on screen; Enter and o act on it
	full   bool     // the full view of evs[top] is shown
	body   []string // its wrapped text, once read
	bodyAt int      // first body line on screen
	notice string
	gen    int  // the read in flight or last applied; older results are dropped
	typing bool // typing a filter
	input  string
	err    error
	width  int
	height int
}

// NewTimeline returns the timeline over src.
func NewTimeline(src TimelineSource, now func() time.Time) TimelineModel {
	return TimelineModel{src: src, now: now}
}

// WithText returns m whose Enter reads an event's whole text through f.
func (m TimelineModel) WithText(f TimelineTextFunc) TimelineModel {
	m.text = f
	return m
}

// WithPie returns m whose g key shows how the agents' time splits among statuses, read through f.
func (m TimelineModel) WithPie(f TimelinePieFunc) TimelineModel {
	m.pieSrc = f
	return m
}

// WithViews returns m whose v key cycles through the named views (the saved ones), starting at current.
func (m TimelineModel) WithViews(names []string, current string) TimelineModel {
	if len(names) > 0 {
		m.views, m.view = names, max(slices.Index(names, current), 0)
	}
	return m
}

func (m TimelineModel) viewNames() []string {
	if len(m.views) == 0 {
		return timelineViews
	}
	return m.views
}

type timelinePieMsg struct {
	gen    int
	shares []PieShare
	err    error
}

type timelineTextMsg struct {
	ref, kind string
	text      string
	err       error
}

type timelineLoadedMsg struct {
	gen    int
	evs    []model.TimelineEvent
	err    error
	append bool
}

// Init reads the first page.
func (m TimelineModel) Init() tea.Cmd { return m.load(false) }

func (m TimelineModel) load(more bool) tea.Cmd {
	f := TimelineFilter{Since: m.now().Add(-timelineWindows[m.window]), Repo: m.repo, TaskID: m.task}
	var after model.TimelineEvent
	if more && len(m.all) > 0 {
		after = m.all[len(m.all)-1]
	}
	src, gen := m.src, m.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		evs, err := src(ctx, f, after, timelinePage)
		return timelineLoadedMsg{gen: gen, evs: evs, err: err, append: more}
	}
}

// reload starts a fresh read from the top, dropping any read in flight.
func (m TimelineModel) reload() (TimelineModel, tea.Cmd) {
	m.gen++
	m.all, m.evs, m.top, m.more = nil, nil, 0, false
	return m, tea.Batch(m.load(false), m.loadPie())
}

// loadPie reads the split of agent time when it is shown.
func (m TimelineModel) loadPie() tea.Cmd {
	if !m.pie || m.pieSrc == nil {
		return nil
	}
	f := TimelineFilter{Since: m.now().Add(-timelineWindows[m.window]), Repo: m.repo, TaskID: m.task, View: m.viewNames()[m.view]}
	src, gen := m.pieSrc, m.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		shares, err := src(ctx, f)
		return timelinePieMsg{gen: gen, shares: shares, err: err}
	}
}

// nextKind is the kind after m.kind among the kinds read, or "" (every kind) after the last.
func (m TimelineModel) nextKind() string {
	var kinds []string
	for _, e := range m.all {
		if !slices.Contains(kinds, e.Kind) {
			kinds = append(kinds, e.Kind)
		}
	}
	slices.Sort(kinds)
	i := slices.Index(kinds, m.kind)
	if m.kind != "" && i < 0 || i+1 >= len(kinds) {
		return ""
	}
	return kinds[i+1]
}

// refilter fills evs from all by the shown kind.
func (m TimelineModel) refilter() TimelineModel {
	m.evs = nil
	for _, e := range m.all {
		if m.kind == "" || e.Kind == m.kind {
			m.evs = append(m.evs, e)
		}
	}
	m.top = min(m.top, max(len(m.evs)-1, 0))
	return m
}

// Update handles one message.
func (m TimelineModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case timelineLoadedMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		m.err = msg.err
		if msg.err == nil {
			m.all = append(m.all, msg.evs...)
			m = m.refilter()
			m.more = len(msg.evs) == timelinePage
		}
	case timelinePieMsg:
		if msg.gen == m.gen {
			m.shares, m.pieErr = msg.shares, msg.err
		}
	case timelineNoticeMsg:
		m.notice = msg.text
	case timelineTextMsg:
		if m.full && m.selected().Ref == msg.ref && m.selected().Kind == msg.kind {
			m.body = m.bodyLines(msg.text, msg.err)
		}
	case tea.KeyMsg:
		m.notice = ""
		if m.full {
			return m.fullKey(msg)
		}
		if m.typing {
			return m.typed(msg)
		}
		return m.key(msg)
	}
	return m, nil
}

func (m TimelineModel) close() (tea.Model, tea.Cmd) {
	return m, func() tea.Msg { return TimelineClosedMsg{} }
}

func (m TimelineModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "q", "esc":
		return m.close()
	case "j", "down":
		m.top = min(m.top+1, max(len(m.evs)-1, 0))
	case "k", "up":
		m.top = max(m.top-1, 0)
	case "enter":
		return m.showFull()
	case "o":
		return m.open()
	case "n": // older page
		if m.more {
			m.more = false // one read at a time
			return m, m.load(true)
		}
	case "w":
		m.window = (m.window + 1) % len(timelineWindows)
		return m.reload()
	case "r":
		return m.reload()
	case "f": // the next kind of the events read
		m.kind = m.nextKind()
		m.top = 0
		m = m.refilter()
	case "v": // the next view of the agent time
		m.view = (m.view + 1) % len(m.viewNames())
		return m, m.loadPie()
	case "g":
		m.pie = !m.pie
		return m, m.loadPie()
	case "/":
		m.typing, m.input = true, ""
	}
	return m, nil
}

// typed handles a key while a filter is typed: a task id (T-42) or a
// repository path; empty clears both.
func (m TimelineModel) typed(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.typing = false
	case tea.KeyEnter:
		m.typing, m.repo, m.task = false, "", ""
		if strings.HasPrefix(m.input, "T-") {
			m.task = m.input
		} else {
			m.repo = m.input
		}
		return m.reload()
	case tea.KeyBackspace:
		if r := []rune(m.input); len(r) > 0 {
			m.input = string(r[:len(r)-1])
		}
	case tea.KeyRunes, tea.KeySpace:
		if len(m.input) < 200 {
			m.input += string(msg.Runes)
		}
	}
	return m, nil
}

func (m TimelineModel) selected() model.TimelineEvent {
	if m.top < len(m.evs) {
		return m.evs[m.top]
	}
	return model.TimelineEvent{}
}

// open asks the dashboard for the view of the selected event.
func (m TimelineModel) open() (tea.Model, tea.Cmd) {
	e := m.selected()
	if timelineTarget(e) == "" {
		m.notice = "this entry has no view to open"
		return m, nil
	}
	return m, func() tea.Msg { return TimelineOpenMsg{Event: e} }
}

// showFull shows the selected event whole, reading its text off the event loop.
func (m TimelineModel) showFull() (tea.Model, tea.Cmd) {
	e := m.selected()
	if e.Kind == "" {
		return m, nil
	}
	m.full, m.bodyAt, m.body = true, 0, nil
	if m.text == nil {
		m.body = m.bodyLines(e.Line, nil)
		return m, nil
	}
	src := m.text
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		text, err := src(ctx, e)
		return timelineTextMsg{ref: e.Ref, kind: e.Kind, text: text, err: err}
	}
}

// bodyLines cleans, bounds and wraps text to the width.
func (m TimelineModel) bodyLines(text string, err error) []string {
	if err != nil {
		return []string{"read failed: " + sanitize.Line(err.Error(), 120)}
	}
	return indent(wrap(sanitize.Text(text, timelineTextLimit), m.textWidth()-len(gutter)))
}

func (m TimelineModel) fullKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "q", "esc", "enter":
		m.full = false
	case "o":
		return m.open()
	case "j", "down":
		m.bodyAt = min(m.bodyAt+1, max(len(m.body)-1, 0))
	case "k", "up":
		m.bodyAt = max(m.bodyAt-1, 0)
	}
	return m, nil
}

// WithTimeline returns m with the T key enabled in the popup: T shows the
// model open builds until it sends TimelineClosedMsg.
func (m Model) WithTimeline(open func() tea.Model) Model {
	return m.withView("timeline", func(string) tea.Model { return open() })
}

// openTimeline shows the timeline view, or says it opens in the popup.
func (m Model) openTimeline() (Model, tea.Cmd) {
	open := m.views["timeline"]
	if open == nil {
		m.notice = "the timeline opens in the popup (curia ui)"
		return m, nil
	}
	return m.showChild(open(""))
}

func (TimelineClosedMsg) closedChild() {}

func init() {
	registerCommand(command{keys: []string{"T"}, help: "T timeline", order: 150, run: Model.openTimeline})
}
