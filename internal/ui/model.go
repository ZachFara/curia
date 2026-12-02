// Package ui is the dashboard: a Bubble Tea model that lists every session,
// an agent team as one group row, shown as a tmux popup (curia ui) or in a
// narrow always-on pane (curia sidebar), and jumps to or kills the selected
// session's pane. It also hosts the other views, each its own Bubble Tea
// model shown in place of the list: the inbox (the popup's first screen),
// the decide, review, task board, agent detail, timeline, decision log and
// settings views, and the say view.
package ui

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/fleet"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

const (
	// refreshEvery is how often the model re-reads its Source.
	refreshEvery = time.Second
	// refreshTimeout bounds one read of the Source.
	refreshTimeout = 2 * time.Second
	// tmuxTimeout bounds one tmux call: the window-name lookup, a jump or a kill.
	tmuxTimeout = time.Second
)

// Source is where the dashboard reads its sessions, already in display
// order, and the open decision tickets of each. The command's
// implementation reconciles, lists and ranks, and sweeps expiry before it
// counts.
type Source interface {
	Sessions(ctx context.Context) ([]model.Session, error)
	// Subagents returns each session's sub-agent rows, oldest first, by
	// session id, for the rows Space expands (S3).
	Subagents(ctx context.Context) (map[string][]model.Subagent, error)
	// OpenDecisions counts the open tickets by session id and mode; only
	// the popup reads it.
	OpenDecisions(ctx context.Context) (map[string]model.OpenCount, error)
	// Tasks returns the tasks by id, for the TASK column; only the popup
	// reads it.
	Tasks(ctx context.Context) (map[string]model.Task, error)
	// Reviews returns the id of the pending review of each task, by task
	// id, for the r key; only the popup reads it.
	Reviews(ctx context.Context) (map[string]string, error)
	// Budget returns what the dashboard shows about usage, for the status
	// line, the b key and the pause suggestion; only the popup reads it.
	Budget(ctx context.Context) (Budget, error)
	// Pause pauses task taskID as curia pause does, without --force, and
	// returns the pause's last line. The popup calls it only after P and a
	// confirming y, for the task the prompt named (spec section 7).
	Pause(ctx context.Context, taskID string) (line string, err error)
}

// Budget is what the dashboard shows about usage. Every string in it is already rendered by Curia.
type Budget struct {
	// Head is the header badges (needs you, reviews, decisions, spend today, burn), "" when unknown.
	Head   string
	Status string             // the forecast warning or the API projection; "" when there is none
	Burn   map[string]float64 // USD per hour by session id; nil when unknown
	// Res is each session's CPU/RAM cell by session id (F19), only for a
	// current sample; nil when the source has no resource data, empty when
	// the monitor has none (the column then shows "?").
	Res map[string]string
	// MonitorOff is set when curia monitor is not running: a session with
	// no cell then shows "monitor off" instead of "?".
	MonitorOff bool

	// The pause suggestion (section 4.4), only while a limit forecast is in
	// force; PauseTask is "" when there is none.
	PauseTask  string // "T-7"
	PauseLabel string // "T-7 (P3) api-server"
	PauseTitle string // the task's title
	PauseLimit string // when the limit lands: "limit ~48m" or "at limit"
	PauseBusy  bool   // the suggested task cannot be paused yet: its agent is mid-turn
}

// pauseSuggestion is what a pause prompt names: the suggestion as the
// notice showed it when P was pressed. The zero value is no prompt.
type pauseSuggestion struct{ task, label, title string }

// suggestion is b's pause suggestion as a prompt names it; zero when none.
func (b Budget) suggestion() pauseSuggestion {
	if b.PauseTask == "" || b.PauseBusy {
		return pauseSuggestion{}
	}
	return pauseSuggestion{task: b.PauseTask, label: b.PauseLabel, title: b.PauseTitle}
}

// Mode is how the dashboard is shown.
type Mode int

const (
	// ModePopup is the full table in a tmux popup; a jump closes it.
	ModePopup Mode = iota
	// ModeSidebar is the narrow table in an always-on pane; a jump keeps it open.
	ModeSidebar
)

// Level is how full a session's context window is.
type Level int

// Context levels.
const (
	LevelUnknown Level = iota
	LevelOK
	LevelWarn
	LevelCrit
)

// ContextLevel grades the whole percentage of limit (the context window's
// size) that used fills, rounded down as the dashboard shows it: LevelOK
// under warnPct, LevelWarn from warnPct, LevelCrit from critPct (both
// inclusive, as servewebCtxLevel), and LevelUnknown when limit is not positive.
func ContextLevel(used, limit, warnPct, critPct int) Level {
	if limit <= 0 {
		return LevelUnknown
	}
	switch pct := contextPct(used, limit); {
	case pct > 100: // the window is wrong or unknown; no color
		return LevelUnknown
	case pct >= critPct:
		return LevelCrit
	case pct >= warnPct:
		return LevelWarn
	default:
		return LevelOK
	}
}

// contextPct is the whole percentage of limit that used fills, rounded
// down; limit must be positive.
func contextPct(used, limit int) int {
	return used * 100 / limit
}

// Model is the dashboard's Bubble Tea model.
type Model struct {
	src  Source
	tm   tmux.Client
	cfg  config.Config
	now  func() time.Time
	mode Mode

	sessions []model.Session             // the last good read, in Source order
	counts   map[string]model.OpenCount  // the last good OpenDecisions read; replaced, never mutated
	tasks    map[string]model.Task       // the last good Tasks read; replaced, never mutated
	fetchPR  PRFetch                     // nil: no PR cells
	prs      map[string]prEntry          // PR cells by prKey; replaced, never mutated
	prBusy   map[string]bool             // prKeys with a fetch in flight; replaced, never mutated
	reviews  map[string]string           // the last good Reviews read; replaced, never mutated
	subs     map[string][]model.Subagent // the last good Subagents read; replaced, never mutated
	budget   Budget                      // the last good Budget read; replaced, never mutated
	names    map[string]string           // window id to window name; replaced, never mutated
	live     []tmux.Pane                 // the panes of the last window-name read: the server jumps and kills reach
	expanded map[string]bool             // team ids, and "sub:"+session id of sessions with their sub-agents shown; replaced, never mutated
	rows     []row                       // the units that pass the filter, as rows
	cursor   int                         // index of the selected row
	selected rowKey                      // the selected row, kept across refreshes
	selTeam  string                      // the selected row's team, to find its group row once collapsed
	offset   int                         // index of the first row on screen

	width, height int // 0 until the first WindowSizeMsg: no limit

	filter    string
	filtering bool   // typing into the filter
	burnSort  bool   // units ordered by their burn (b), not by rank
	killPane  string // pane awaiting stop confirmation, if any
	killDir   string // the session's folder, where the pane restarts
	killID    string // the session x stops, marked ended when the source can (sessionEnder)
	notice    string // message for the last key, cleared by the next one
	err       error  // the last refresh's error, cleared by a good one

	chain int // the refresh chain that is live; messages of earlier chains are dropped

	views    map[string]func(arg string) tea.Model // each view's factory by name, set by its WithX in its own file; replaced, never mutated
	noDecide string                                // why d cannot answer; "": inside an agent session
	noKill   string                                // why x cannot kill; "": it can
	noReview string                                // why r cannot open a review; "": inside an agent session
	child    tea.Model                             // the shown view: decide, board, review, ...
	childGen int                                   // which child is (or was last) shown

	reviewWait reviewDwell // the r key's wait, per selected row

	pause pauseFlow   // the P key: the suggested pause and its confirmation
	gate  confirmGate // the kill and pause prompts' wait and burst rule

	inbox     func() tea.Model // builds the inbox, the popup's default view; nil: none
	inboxFrom inboxOrigin      // where the shown child was opened from, for its return
}

// reviewDwell is the wait before r opens a review, so a key held down on a
// row cannot open its review at once.
type reviewDwell struct {
	face  string        // the selected row and its task's pending review, as last drawn
	since time.Time     // when face came, or an r too soon restarted the wait
	wait  time.Duration // how long r waits from since: dwell, then quietPeriod after an r too soon
}

// pauseFlow is the pause feature's state; its confirmation uses the Model's gate.
type pauseFlow struct {
	on       bool            // WithPause: P can pause the suggested task
	no       string          // why P cannot pause; "": noticeNoPause
	ask      pauseSuggestion // what the open pause prompt names; zero: no prompt
	inFlight string          // the task a pause in flight is for; "" when none
}

// inboxOrigin is the inbox item a shown child was opened from.
type inboxOrigin struct {
	key  string // the item, and where it stood
	at   int
	open bool // the shown child was opened from the inbox, which a closing decide or review view returns to
}

// rowKind is what a row of the table stands for.
type rowKind int

const (
	rowSolo  rowKind = iota // a session in no team, or a lead without teammates
	rowGroup                // a collapsed team: its lead's cells, its worst member's state
	rowLead                 // an expanded team's lead
	rowMate                 // a teammate, under its expanded lead
	rowSub                  // a sub-agent, under its expanded session
)

// row is one row of the table.
type row struct {
	kind    rowKind
	s       model.Session   // the session whose cells the row shows: the lead's for a group row
	team    string          // the team id; "" for a solo row
	worst   model.Session   // a group row's worst member
	members []model.Session // a group row's lead and teammates
	sub     model.Subagent  // a sub-agent row's sub-agent; s is its session
}

// rowKey names a row across refreshes: a group row and its expanded lead
// row show the same session.
type rowKey struct {
	id    string
	group bool
	sub   string // a sub-agent row's key
}

func (r row) key() rowKey { return rowKey{id: r.s.ID, group: r.kind == rowGroup, sub: r.sub.Key} }

// unit is a group row's team as a fleet.Unit: its lead, its teammates and
// its worst member.
func (r row) unit() fleet.Unit {
	if len(r.members) == 0 {
		return fleet.Unit{Lead: r.s, Worst: r.s}
	}
	return fleet.Unit{Lead: r.members[0], Teammates: r.members[1:], Worst: r.worst}
}

// target is the session Enter jumps to: a group row's worst member, else
// the row's own session.
func (r row) target() model.Session {
	if r.kind == rowGroup {
		return r.worst
	}
	return r.s
}

// refreshMsg is the result of one refresh of chain.
type refreshMsg struct {
	sessions   []model.Session
	counts     map[string]model.OpenCount
	tasks      map[string]model.Task
	reviews    map[string]string
	subs       map[string][]model.Subagent
	budget     Budget
	names      map[string]string
	live       []tmux.Pane
	err        error
	countsErr  error
	tasksErr   error
	reviewsErr error
	subsErr    error
	budgetErr  error
	chain      int
}

// tickMsg starts the next refresh of chain.
type tickMsg struct{ chain int }

// pauseConfirmMsg pauses the task of the y taken as seq once burstGap has
// passed with no other key.
type pauseConfirmMsg struct{ seq int }

// pausedMsg is the result of one pause.
type pausedMsg struct {
	line string
	err  error
}

// pauseTimeout bounds one call of Source.Pause; the store's runs a pause to
// its own limits (git's, the repository's hooks).
const pauseTimeout = 6 * time.Minute

// Notices of the P key.
const (
	noticeNoPause         = "pausing is not available here"
	noticeNothingToPause  = "nothing to pause: no limit forecast"
	noticePauseCanceled   = "pause canceled"
	noticePausing         = "a pause is running; wait for its result"
	noticeSuggestionMoved = "the suggestion changed"
)

// childMsg is a message of the decide view shown as child gen. Every
// message a child's commands send comes back wrapped in one, so a closed
// child's late messages (its one-second tick, a read in flight) are told
// apart and dropped instead of reaching the next child.
type childMsg struct {
	gen int
	msg tea.Msg
}

// noticeNoAnswer is the d key's notice when the dashboard has no decide
// factory: curia ui sets none inside an agent session (spec section 7).
const noticeNoAnswer = "decisions cannot be answered inside an agent session (CLAUDECODE is set)"

// Notices of the team and board keys.
const (
	noticeNoBoard   = "the task board opens in the popup (curia ui)"
	noticePickTask  = "pick a task, then n"
	noticeKillGroup = "expand the team to kill one pane"
)

// Notices of the r key. noticeNoReview is said when the dashboard has no
// review factory and no reason for it: curia ui sets none inside an agent
// session (spec section 7).
const (
	noticeNoReview        = "reviews cannot be opened inside an agent session (CLAUDECODE is set)"
	noticeNoReviewWaiting = "no review is waiting for this session"
	noticeReviewSidebar   = "open the popup to review"
)

// New returns the dashboard over src. tm resolves window names and performs
// jumps and kills; cfg gives the context thresholds; now is the clock for
// the age column.
func New(src Source, tm tmux.Client, cfg config.Config, now func() time.Time, mode Mode) Model {
	return Model{src: src, tm: tm, cfg: cfg, now: now, mode: mode}
}

// PRFetch reads the short PR state of a branch ("#12 checks failing"), "" when there is none or gh is
// missing or slow. It runs off the event loop and may take seconds.
type PRFetch func(ctx context.Context, repo, branch string) string

const (
	prTTL     = time.Minute      // how long a PR cell is kept before it is read again
	prTimeout = 10 * time.Second // bounds one PRFetch
	prPerTick = 4                // most fetches started by one refresh
)

type prEntry struct {
	text string
	at   time.Time
}

// prMsg is one finished PRFetch.
type prMsg struct {
	key, text string
	at        time.Time
}

func prKey(repo, branch string) string { return repo + "\x00" + branch }

// WithPRStatus returns m with the PR column filled in the background by fetch.
func (m Model) WithPRStatus(fetch PRFetch) Model {
	m.fetchPR = fetch
	return m
}

// prFetches starts the reads of the PR cells that are missing or older than prTTL, a few at a time;
// nothing waits for them, and a row shows nothing until its cell arrives.
func (m Model) prFetches() (Model, tea.Cmd) {
	if m.fetchPR == nil || m.mode != ModePopup {
		return m, nil
	}
	busy, now := maps.Clone(m.prBusy), m.now()
	if busy == nil {
		busy = map[string]bool{}
	}
	var cmds []tea.Cmd
	for _, s := range m.sessions {
		k := prKey(s.Repo, s.Branch)
		if s.Repo == "" || s.Branch == "" || busy[k] || len(cmds) >= prPerTick {
			continue
		}
		if e, ok := m.prs[k]; ok && now.Sub(e.at) < prTTL {
			continue
		}
		busy[k] = true
		fetch, repo, branch := m.fetchPR, s.Repo, s.Branch
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), prTimeout)
			defer cancel()
			return prMsg{key: k, text: fetch(ctx, repo, branch), at: now}
		})
	}
	m.prBusy = busy
	return m, tea.Batch(cmds...)
}

func (m Model) applyPR(msg prMsg) Model {
	prs := maps.Clone(m.prs)
	if prs == nil {
		prs = map[string]prEntry{}
	}
	prs[msg.key] = prEntry{text: msg.text, at: msg.at}
	m.prs = prs
	busy := maps.Clone(m.prBusy)
	delete(busy, msg.key)
	m.prBusy = busy
	return m
}

// WithoutKill returns m with x (kill a pane) disabled, saying why when
// pressed.
func (m Model) WithoutKill(why string) Model {
	m.noKill = why
	return m
}

// WithInbox returns m opening on the inbox: open builds it, Tab on the
// session list returns to it, and the decide and review views it opens come
// back to it when they close.
func (m Model) WithInbox(open func() tea.Model) Model {
	m.inbox = open
	return m
}

// openInboxMsg shows the inbox as the first view.
type openInboxMsg struct{}

func (m Model) openInbox() (Model, tea.Cmd) {
	if m.inbox == nil || m.mode != ModePopup {
		return m, nil
	}
	m.inboxFrom.open = true
	return m.showChild(m.inbox())
}

// rebuiltInbox is a fresh inbox with the cursor where the item last opened stood.
func (m Model) rebuiltInbox() tea.Model {
	c := m.inbox()
	if in, ok := c.(InboxModel); ok {
		return in.keep(m.inboxFrom.key, m.inboxFrom.at)
	}
	return c
}

// openFromInbox opens the decide or review view for an item the inbox has
// just found still waiting, by the same factories d and r use, or tells the
// inbox why not (read-only, inside an agent session).
func (m Model) openFromInbox(it InboxItem) (Model, tea.Cmd) {
	switch {
	case it.Kind == InboxReview && m.views["review"] != nil:
		return m.showChild(m.views["review"](it.TaskID))
	case it.Kind == InboxReview:
		return m.tellInbox(cmp.Or(m.noReview, noticeNoReview))
	case m.views["decide"] != nil:
		return m.showChild(m.views["decide"](it.SessionID))
	}
	return m.tellInbox(cmp.Or(m.noDecide, noticeNoAnswer))
}

func (m Model) tellInbox(text string) (Model, tea.Cmd) {
	var cmd tea.Cmd
	m.child, cmd = m.child.Update(InboxNoticeMsg{Text: text})
	return m, wrapChild(m.childGen, cmd)
}

// WithPause returns m with the P key enabled in the popup: while the
// Budget suggests a task to pause, a notice line offers it, P asks to
// confirm and a y pauses it through Source.Pause. Without it, P says why
// not.
func (m Model) WithPause() Model {
	m.pause.on, m.pause.no = true, ""
	return m
}

// WithoutPause returns m with the P key disabled, saying why when pressed.
func (m Model) WithoutPause(why string) Model {
	m.pause.on, m.pause.no = false, why
	return m
}

// Init starts the first refresh.
func (m Model) Init() tea.Cmd {
	if m.inbox != nil {
		return func() tea.Msg { return openInboxMsg{} }
	}
	return m.refresh()
}

// refresh reads the Source and the window names off the event loop; the
// popup also reads the open decision counts, the tasks, the pending
// reviews and the budget.
func (m Model) refresh() tea.Cmd {
	src, tm, chain, popup := m.src, m.tm, m.chain, m.mode == ModePopup
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		msg := refreshMsg{chain: chain}
		msg.sessions, msg.err = src.Sessions(ctx)
		msg.subs, msg.subsErr = src.Subagents(ctx)
		if popup {
			msg.counts, msg.countsErr = src.OpenDecisions(ctx)
			msg.tasks, msg.tasksErr = src.Tasks(ctx)
			msg.reviews, msg.reviewsErr = src.Reviews(ctx)
			msg.budget, msg.budgetErr = src.Budget(ctx)
		}
		msg.names, msg.live = windowNames(tm)
		return msg
	}
}

// windowNames maps each window id on the server to its name, and returns
// the panes it listed; nil when tmux cannot list its panes, so every window
// shows its stored id.
func windowNames(tm tmux.Client) (map[string]string, []tmux.Pane) {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	panes, err := tm.ListPanes(ctx)
	if err != nil {
		return nil, nil
	}
	names := make(map[string]string, len(panes))
	for _, p := range panes {
		names[p.WindowID] = p.WindowName
	}
	return names, panes
}

// Update handles one message. While the decide view or the board is shown,
// every message goes to it (updateChild).
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if pm, ok := msg.(pausedMsg); ok { // a pause's result, whatever is shown
		return m.applyPaused(pm), nil
	}
	if pr, ok := msg.(prMsg); ok { // a PR read's result, whatever is shown
		return m.applyPR(pr), nil
	}
	if _, ok := msg.(childMsg); ok || m.child != nil {
		return m.updateChild(msg)
	}
	switch msg := msg.(type) {
	case openInboxMsg:
		return m.openInbox()
	case refreshMsg:
		if msg.chain != m.chain {
			return m, nil
		}
		chain := m.chain
		next, fetches := m.applyRefresh(msg).prFetches()
		return next, tea.Batch(fetches, tea.Tick(refreshEvery, func(time.Time) tea.Msg { return tickMsg{chain: chain} }))
	case tickMsg:
		if msg.chain != m.chain {
			return m, nil
		}
		return m, m.refresh()
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m.reselect(), nil
	case tea.KeyMsg:
		return m.keyMsg(msg)
	case tea.MouseMsg:
		return m.updateMouse(msg)
	case pauseConfirmMsg:
		return m.applyPauseConfirm(msg)
	}
	return m, nil
}

// keyMsg handles a key message: the time it came is recorded for the burst
// rule (inBurst), a key while a pause's "y" waits out burstGap is
// keyAfterPauseConfirm's, and several runes of one read are taken one by
// one.
func (m Model) keyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.gate.keyed(m.now())
	if m.gate.waiting() {
		return m.keyAfterPauseConfirm()
	}
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Paste {
		return m.updateRunes(msg)
	}
	return m.updateKey(msg)
}

// applyRefresh keeps the last good sessions, counts, tasks, reviews and
// budget when a read fails, and shows the first error.
func (m Model) applyRefresh(msg refreshMsg) Model {
	m.names, m.live = msg.names, msg.live
	m.err = cmp.Or(msg.err, msg.subsErr, msg.countsErr, msg.tasksErr, msg.reviewsErr, msg.budgetErr)
	if msg.err == nil {
		m.sessions = msg.sessions
	}
	if msg.subsErr == nil {
		m.subs = msg.subs
	}
	if msg.countsErr == nil {
		m.counts = msg.counts
	}
	if msg.tasksErr == nil {
		m.tasks = msg.tasks
	}
	if msg.reviewsErr == nil {
		m.reviews = msg.reviews
	}
	if msg.budgetErr == nil {
		m.budget = msg.budget
		if m.pause.ask != (pauseSuggestion{}) && m.budget.suggestion() != m.pause.ask {
			m = m.cancelPause(m.suggestionMoved())
		}
	}
	return m.reselect()
}

// showChild shows child, the decide view, the board or the review view,
// until it closes.
// It gets the window size, and its commands are wrapped as child gen.
func (m Model) showChild(child tea.Model) (Model, tea.Cmd) {
	m.childGen++
	cmds := []tea.Cmd{child.Init()}
	if m.width > 0 || m.height > 0 {
		var cmd tea.Cmd
		child, cmd = child.Update(tea.WindowSizeMsg{Width: m.width, Height: m.height})
		cmds = append(cmds, cmd)
	}
	m.child = child
	return m, wrapChild(m.childGen, tea.Batch(cmds...))
}

// updateChild handles a message while a child (the decide view, the board
// or the review view) is shown, and a child's wrapped message at any time.
// A wrapped message of a child that is no longer shown is dropped, which
// also ends that child's tick chain. DecideClosedMsg, BoardClosedMsg (also
// sent after the board's jump) or ReviewClosedMsg closes the child and
// starts a new refresh chain, so a tick of the chain that ran before d, t
// or r (which the child got and ignored) never doubles it; the table is
// back on screen, so r's dwell starts again. Any other message goes to the
// child, a window size also to the dashboard, which keeps its layout for
// when the child closes.
func (m Model) updateChild(msg tea.Msg) (tea.Model, tea.Cmd) {
	if cm, ok := msg.(childMsg); ok {
		if m.child == nil || cm.gen != m.childGen {
			return m, nil
		}
		msg = cm.msg
	}
	switch msg := msg.(type) {
	case InboxOpenMsg:
		m.inboxFrom.key, m.inboxFrom.at = msg.Item.Key, msg.Index
		return m.openFromInbox(msg.Item)
	case TimelineOpenMsg:
		return m.openFromTimeline(msg.Event)
	case InboxClosedMsg:
		m.child, m.inboxFrom.open, m.chain = nil, false, m.chain+1
		if msg.Board {
			return m.openBoard("")
		}
		return m, m.refresh()
	case InboxEmptyMsg:
		m.child, m.inboxFrom.open, m.chain = nil, false, m.chain+1
		m.notice = inboxEmpty
		return m, m.refresh()
	case DecideClosedMsg, ReviewClosedMsg:
		if m.inboxFrom.open && m.inbox != nil { // back to the list the item came from
			return m.showChild(m.rebuiltInbox())
		}
		m.child, m.notice, m.reviewWait.since, m.reviewWait.wait = nil, "", m.now(), dwell
		m.chain++
		return m, m.refresh()
	case DetailJumpMsg:
		return m.fromDetail(msg)
	case childClosed:
		m.child, m.notice, m.reviewWait.since, m.reviewWait.wait = nil, "", m.now(), dwell
		m.chain++
		return m, m.refresh()
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m = m.reselect()
	}
	var cmd tea.Cmd
	m.child, cmd = m.child.Update(msg)
	return m, wrapChild(m.childGen, cmd)
}

// teaPath is Bubble Tea's import path. A message of a type it defines is
// one its runtime acts on and never hands to the model: tea.Quit (ctrl+c),
// the exec of tea.ExecProcess (the review view's diff tool), the screen
// and mouse modes.
var teaPath = reflect.TypeFor[tea.QuitMsg]().PkgPath()

// wrapChild wraps the messages cmd sends as child gen's. A batch is
// wrapped command by command, and a runtime message of Bubble Tea's own
// (see teaPath) passes through, so the program still quits and runs the
// diff tool as the child asks. A sequence would pass through unwrapped;
// no child uses one.
func wrapChild(gen int, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case nil:
			return nil
		case tea.BatchMsg:
			out := make(tea.BatchMsg, len(msg))
			for i, c := range msg {
				out[i] = wrapChild(gen, c)
			}
			return out
		default:
			if reflect.TypeOf(msg).PkgPath() == teaPath {
				return msg
			}
			return childMsg{gen: gen, msg: msg}
		}
	}
}

// reselect recomputes the rows and puts the cursor back on the selected
// row; when it is gone, on the row of the same session (a team expanded or
// collapsed), on its team's row (a teammate's team collapsed), or on the
// row nearest its old place.
func (m Model) reselect() Model {
	m.rows = m.buildRows() // a fresh slice: earlier copies of the model keep theirs
	if i := m.findSelected(); i >= 0 {
		m.cursor = i
	}
	return m.moveTo(m.cursor)
}

// findSelected is the index of the selected row as reselect looks for it,
// or -1.
func (m Model) findSelected() int {
	if i := slices.IndexFunc(m.rows, func(r row) bool { return r.key() == m.selected }); i >= 0 {
		return i
	}
	if i := slices.IndexFunc(m.rows, func(r row) bool { return r.s.ID == m.selected.id }); i >= 0 {
		return i
	}
	if m.selTeam == "" {
		return -1
	}
	return slices.IndexFunc(m.rows, func(r row) bool { return r.team == m.selTeam })
}

// buildRows lays out the units of the sessions that pass the filter, in
// the Source's order or, with the burn sort on, by burn: a solo session as
// one row, a team as its group row or, when expanded, its lead's row and
// its teammates' rows. A team is shown when any member passes the filter,
// and is shown expanded while a filter is set.
func (m Model) buildRows() []row {
	units := sourceUnits(m.sessions)
	if m.burnSort {
		units = burnOrder(units, m.budget.Burn)
	}
	var rows []row
	for _, u := range units {
		members := append([]model.Session{u.Lead}, u.Teammates...)
		if !slices.ContainsFunc(members, func(s model.Session) bool { return matches(s, m.filter) }) {
			continue
		}
		team := u.Lead.TeamID
		switch {
		case len(u.Teammates) == 0:
			rows = m.withSubagents(rows, row{kind: rowSolo, s: u.Lead})
		case m.filter != "" || m.expanded[team]:
			rows = m.withSubagents(rows, row{kind: rowLead, s: u.Lead, team: team})
			for _, s := range u.Teammates {
				rows = m.withSubagents(rows, row{kind: rowMate, s: s, team: team})
			}
		default:
			rows = append(rows, row{kind: rowGroup, s: u.Lead, team: team, worst: u.Worst, members: members})
		}
	}
	return rows
}

// withSubagents appends r and, when its session's sub-agents are shown, a
// row for each.
func (m Model) withSubagents(rows []row, r row) []row {
	rows = append(rows, r)
	if m.expanded[subKey(r.s.ID)] {
		subs := slices.Clone(m.subs[r.s.ID])
		// newest first; a tie puts the running one first
		slices.SortStableFunc(subs, func(a, b model.Subagent) int {
			return cmp.Or(b.StartedAt.Compare(a.StartedAt), cmp.Compare(btoi(b.Running), btoi(a.Running)))
		})
		for _, sub := range subs {
			rows = append(rows, row{kind: rowSub, s: r.s, team: r.team, sub: sub})
		}
	}
	return rows
}

// subKey is the expanded map's key for a session's sub-agent rows.
func subKey(id string) string { return "sub:" + id }

// sourceUnits groups the sessions into fleet.Units, kept in the Source's
// order: a unit stands where its first member is. For the ranked sessions
// the store source gives, that is its worst member, as fleet.Units orders.
func sourceUnits(sessions []model.Session) []fleet.Unit {
	at := make(map[string]int, len(sessions))
	for i, s := range sessions {
		if _, ok := at[s.ID]; !ok {
			at[s.ID] = i
		}
	}
	first := func(u fleet.Unit) int {
		i := at[u.Lead.ID]
		for _, s := range u.Teammates {
			i = min(i, at[s.ID])
		}
		return i
	}
	units := fleet.Units(sessions)
	slices.SortStableFunc(units, func(a, b fleet.Unit) int { return cmp.Compare(first(a), first(b)) })
	return units
}

// burnOrder orders units by their members' summed burn, highest first.
// A unit none of whose members has a burn follows those that have one, and
// such units, like ties, keep their order. A burn that is not a finite,
// positive number counts as zero.
func burnOrder(units []fleet.Unit, burn map[string]float64) []fleet.Unit {
	type burning struct {
		u   fleet.Unit
		has bool
		usd float64
	}
	bs := make([]burning, len(units))
	for i, u := range units {
		bs[i].u = u
		for _, s := range append([]model.Session{u.Lead}, u.Teammates...) {
			v, ok := burn[s.ID]
			bs[i].has = bs[i].has || ok
			if ok && v > 0 && !math.IsInf(v, 1) {
				bs[i].usd += v
			}
		}
	}
	slices.SortStableFunc(bs, func(a, b burning) int {
		if a.has != b.has {
			if a.has {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.usd, a.usd)
	})
	out := make([]fleet.Unit, len(bs))
	for i, b := range bs {
		out[i] = b.u
	}
	return out
}

// matches reports whether the repo cell as shown ("repo@branch", the repo
// as its basename), the branch, the last update or the team member name
// contains filter, ignoring case.
func matches(s model.Session, filter string) bool {
	f := strings.ToLower(filter)
	for _, field := range []string{repoText(s), s.Branch, s.LastUpdate, s.TeamMember} {
		if strings.Contains(strings.ToLower(field), f) {
			return true
		}
	}
	return false
}

// moveTo selects row i, clamped to the rows, and scrolls it into view.
// When the selected row, or whether its task's review is waiting, differs
// from before, r's dwell starts again.
func (m Model) moveTo(i int) Model {
	m.cursor = max(min(i, len(m.rows)-1), 0)
	m.selected, m.selTeam = rowKey{}, ""
	face := ""
	if len(m.rows) > 0 {
		r := m.rows[m.cursor]
		m.selected, m.selTeam = r.key(), r.team
		face = field(r.s.ID) + strconv.FormatBool(r.kind == rowGroup) + field(r.s.TaskID) + field(m.reviews[r.s.TaskID])
	}
	if face != m.reviewWait.face {
		m.reviewWait.face, m.reviewWait.since, m.reviewWait.wait = face, m.now(), dwell
	}
	if n := m.visibleRows(); n > 0 {
		m.offset = min(m.offset, m.cursor)
		m.offset = max(m.offset, m.cursor-n+1)
		m.offset = max(min(m.offset, len(m.rows)-n), 0)
	}
	return m
}

// visibleRows is how many rows fit between the header and the status line,
// and the pause notice line when it is shown; 0 means no limit (the height
// is not known yet).
func (m Model) visibleRows() int {
	if m.height <= 0 {
		return 0
	}
	if m.pauseNotice() != "" {
		return max(m.height-3, 1)
	}
	return max(m.height-2, 1)
}

// current returns the selected row, and false when there are no rows.
func (m Model) current() (row, bool) {
	if len(m.rows) == 0 {
		return row{}, false
	}
	return m.rows[m.cursor], true
}

// shownSessions is how many sessions the rows stand for.
func (m Model) shownSessions() int {
	n := 0
	for _, r := range m.rows {
		if r.kind != rowSub {
			n += max(len(r.members), 1)
		}
	}
	return n
}

// toggleTeam expands the team of the selected group row, or collapses that
// of the selected lead row; on a session with sub-agents (solo or teammate)
// it shows or hides their rows, and on a sub-agent row it hides them; on any
// other row it does nothing.
func (m Model) toggleTeam() Model {
	r, ok := m.current()
	subs := r.kind == rowSub || ((r.kind == rowSolo || r.kind == rowMate) && len(m.subs[r.s.ID]) > 0)
	if !ok || (r.kind != rowGroup && r.kind != rowLead && !subs) {
		return m
	}
	exp := maps.Clone(m.expanded)
	if exp == nil {
		exp = map[string]bool{}
	}
	switch {
	case subs && r.kind == rowSub:
		delete(exp, subKey(r.s.ID))
	case subs:
		exp[subKey(r.s.ID)] = !exp[subKey(r.s.ID)]
	case r.kind == rowGroup:
		exp[r.team] = true
	default:
		delete(exp, r.team)
	}
	m.expanded = exp
	return m.reselect()
}

// updateRunes handles keys typed faster than the program reads them, which
// arrive as one message with several runes, one rune at a time; a "/"
// among them sends the rest into the filter. A "d", "t", "n" or "r" that
// opens a view, and a "P" that opens the pause prompt, drop the rest: the
// user has not seen the view or the prompt yet. Into an open pause prompt
// such a read cancels it: a y in a burst never confirms.
func (m Model) updateRunes(msg tea.KeyMsg) (Model, tea.Cmd) {
	if m.pause.ask != (pauseSuggestion{}) && m.pause.inFlight == "" {
		m.notice = ""
		return m.cancelPause(noticePauseCanceled), nil
	}
	if m.killPane != "" { // a y in a read of several keys never kills
		return m.cancelKill(), nil
	}
	var cmds []tea.Cmd
	for _, r := range msg.Runes {
		var cmd tea.Cmd
		m, cmd = m.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: msg.Alt})
		cmds = append(cmds, cmd)
		if m.child != nil || m.pause.ask != (pauseSuggestion{}) || m.killPane != "" {
			break
		}
	}
	return m, tea.Batch(cmds...)
}

func (m Model) updateKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	m.notice = ""
	switch {
	case msg.Type == tea.KeyCtrlC:
		return m, tea.Quit
	case m.pause.inFlight != "":
		m.notice = noticePausing
		return m, nil
	case m.killPane != "":
		return m.killKey(msg)
	case m.pause.ask != (pauseSuggestion{}):
		return m.pauseKey(msg)
	case m.filtering:
		return m.filterKey(msg), nil
	case msg.Paste: // pasted text is never a command
		return m, nil
	}
	if msg.Type == tea.KeyTab {
		return m.openInbox()
	}
	return m.commandKey(msg)
}

// commandKey handles a key on the table: the command registered for it.
func (m Model) commandKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	if c, ok := lookupCommand(msg.String()); ok {
		return c.run(m)
	}
	return m, nil
}

// toggleBurn turns the burn sort on or off in the popup; the selection
// stays on its row. The sidebar has no burn sort.
func (m Model) toggleBurn() Model {
	if m.mode != ModePopup {
		return m
	}
	m.burnSort = !m.burnSort
	return m.reselect()
}

// filterKey edits the filter: typed text is appended, Backspace deletes,
// Enter keeps the filter, Esc clears it; the arrows still move.
func (m Model) filterKey(msg tea.KeyMsg) Model {
	switch msg.Type {
	case tea.KeyEnter:
		m.filtering = false
		return m
	case tea.KeyEsc:
		m.filtering, m.filter = false, ""
	case tea.KeyBackspace:
		r := []rune(m.filter)
		m.filter = string(r[:max(len(r)-1, 0)])
	case tea.KeyRunes, tea.KeySpace:
		m.filter += string(msg.Runes)
	case tea.KeyDown:
		return m.moveTo(m.cursor + 1)
	case tea.KeyUp:
		return m.moveTo(m.cursor - 1)
	default:
		return m
	}
	return m.reselect()
}

// jump switches the tmux client to the selected row's pane (a group row's
// worst member's); in popup mode a successful jump quits.
func (m Model) jump() (Model, tea.Cmd) {
	r, ok := m.current()
	if !ok {
		return m, nil
	}
	s := r.target()
	if m.notice = unreachable(s, m.live); m.notice != "" {
		return m, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	if err := m.tm.SwitchTo(ctx, s.Pane); err != nil {
		m.notice = fmt.Sprintf("jump failed: %v", err)
		return m, nil
	}
	if m.mode == ModePopup {
		return m, tea.Quit
	}
	return m, nil
}

// askKill asks to confirm killing the selected session's pane. The pane is
// fixed now, so a refresh that reorders the rows cannot change the target.
// A group row stands for several panes, so it is refused.
func (m Model) askKill() Model {
	r, ok := m.current()
	switch {
	case m.noKill != "":
		m.notice = m.noKill
		return m
	case !ok:
		return m
	case r.kind == rowGroup:
		m.notice = noticeKillGroup
		return m
	}
	if m.notice = unreachable(r.s, m.live); m.notice == "" {
		m.killPane, m.killDir, m.killID = r.s.Pane, r.s.Cwd, r.s.ID
		m.gate.open(m.now())
	}
	return m
}

// unreachable says why s's pane cannot be jumped to or killed, or is empty
// when it can. A stale session's pane is gone; after a tmux server restart
// its id may name an unrelated pane, so it is never used. A session
// recorded on another tmux server than the one whose panes are live
// (fleet.OtherServer) has a pane id that names another pane here.
func unreachable(s model.Session, live []tmux.Pane) string {
	switch {
	case s.Pane == "":
		return "not in tmux"
	case s.State == model.StateStale:
		return "pane gone"
	case fleet.OtherServer(live, s):
		return noticeOtherServer
	default:
		return ""
	}
}

// noticeOtherServer refuses a jump to, or a kill of, the pane of a session
// recorded on another tmux server.
const noticeOtherServer = "on another tmux server: open the dashboard there"

// killKey takes a "y" like pauseKey: behind the shared confirmGate (dwell,
// burst rule, wait after the y), it kills once burstGap has passed with no
// other key. Any other key and a paste cancel.
func (m Model) killKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	if msg.Paste || msg.String() != "y" {
		return m.cancelKill(), nil
	}
	if now := m.now(); m.gate.soon(now) {
		m.gate.refuse(now)
		m.notice = noticeTooSoon
		return m, nil
	}
	seq := m.gate.take(m.now())
	return m, tea.Tick(burstGap, func(time.Time) tea.Msg { return pauseConfirmMsg{seq: seq} })
}

// cancelKill closes the kill prompt, and a "y" waiting with it.
func (m Model) cancelKill() Model {
	m.killPane, m.gate.confirmAt, m.notice = "", time.Time{}, "stop canceled"
	return m
}

// kill stops Claude in the pane the prompt named: the pane restarts its
// shell in the session's folder and stays. The row changes on a later
// refresh (the hook or monitor sees Claude end); the store is not edited here.
func (m Model) kill() Model {
	pane := m.killPane
	m.killPane, m.gate.confirmAt = "", time.Time{}
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	if err := m.tm.RespawnPane(ctx, pane, m.killDir); err != nil {
		m.notice = fmt.Sprintf("stop failed: %v", err)
		return m
	}
	m.notice = "stopped Claude in pane " + pane
	// The pane stays, so nothing else tells Curia the session is over: mark it here.
	if e, ok := m.src.(sessionEnder); ok && m.killID != "" {
		if err := e.EndSession(ctx, m.killID); err != nil {
			m.notice += fmt.Sprintf(" (not marked ended: %v)", err)
		}
	}
	return m
}

// sessionEnder is a Source that can mark a session ended (the store source can; test fakes need not).
type sessionEnder interface {
	EndSession(ctx context.Context, id string) error
}

// updateMouse selects and jumps to the row under a left click. A click
// while a kill waits for confirmation cancels it.
func (m Model) updateMouse(msg tea.MouseMsg) (Model, tea.Cmd) {
	if msg.Button != tea.MouseButtonLeft || msg.Action != tea.MouseActionPress {
		return m, nil
	}
	m.notice = ""
	switch {
	case m.pause.inFlight != "":
		m.notice = noticePausing
		return m, nil
	case m.pause.ask != (pauseSuggestion{}):
		return m.cancelPause(noticePauseCanceled), nil
	case m.killPane != "":
		return m.cancelKill(), nil
	}
	i := m.offset + msg.Y - 1 // line 0 is the header
	if msg.Y < 1 || i >= len(m.rows) || (m.visibleRows() > 0 && msg.Y > m.visibleRows()) {
		return m, nil
	}
	return m.moveTo(i).jump()
}

// askPause opens the prompt to pause the suggested task, as the notice line
// names it now. It says why not in the sidebar, without WithPause (the
// guard refused: read-only) and when nothing is suggested.
func (m Model) askPause() Model {
	switch {
	case m.mode != ModePopup || !m.pause.on:
		m.notice = cmp.Or(m.pause.no, noticeNoPause)
	case m.budget.PauseTask == "" || m.budget.PauseBusy:
		m.notice = noticeNothingToPause
	default:
		m.pause.ask = m.budget.suggestion()
		m.gate.open(m.now())
	}
	return m
}

// pauseKey takes a "y" that came as a key of its own, the wait after the
// prompt opened; it pauses once burstGap has passed with no other key
// (applyPauseConfirm). A "y" too soon, or within burstGap after another key
// (the burst rule, inBurst), is ignored and restarts the wait, now as long
// as the quiet period, so the repeats of a held key and a "y" pasted
// without bracketing never confirm. Any other key and a paste cancel.
func (m Model) pauseKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	if msg.Paste || msg.String() != "y" {
		return m.cancelPause(noticePauseCanceled), nil
	}
	if now := m.now(); m.gate.soon(now) {
		m.gate.refuse(now)
		m.notice = noticeTooSoon
		return m, nil
	}
	seq := m.gate.take(m.now())
	return m, tea.Tick(burstGap, func(time.Time) tea.Msg { return pauseConfirmMsg{seq: seq} })
}

// keyAfterPauseConfirm handles a key that came while a taken "y" waits out
// burstGap. Within burstGap of the "y" it arrived with it (the burst rule):
// the "y" is refused and the prompt's wait restarts, the prompt still open.
// Later (the wait's message is late) the pause starts and the key is
// ignored.
func (m Model) keyAfterPauseConfirm() (Model, tea.Cmd) {
	if m.gate.late() {
		m.notice = noticeTooSoon
		return m, nil
	}
	return m.finishConfirm()
}

// finishConfirm acts on the taken "y" of whichever prompt is open.
func (m Model) finishConfirm() (Model, tea.Cmd) {
	if m.killPane != "" {
		return m.kill(), nil
	}
	return m.startPause()
}

// applyPauseConfirm starts the pause of the "y" msg waited for, when it
// still waits.
func (m Model) applyPauseConfirm(msg pauseConfirmMsg) (Model, tea.Cmd) {
	if !m.gate.due(msg.seq) {
		return m, nil
	}
	return m.finishConfirm()
}

// startPause closes the prompt and pauses the task it named, off the update
// loop. A refresh that changed the suggestion has closed the prompt already
// (applyRefresh), and the store's Pause checks it again.
func (m Model) startPause() (Model, tea.Cmd) {
	ask := m.pause.ask
	m.gate.confirmAt, m.pause.ask = time.Time{}, pauseSuggestion{}
	m.pause.inFlight = ask.task
	src := m.src
	return m, call(pauseTimeout, func(ctx context.Context) tea.Msg {
		line, err := src.Pause(ctx, ask.task)
		return pausedMsg{line: line, err: err}
	})
}

// applyPaused shows a pause's line, or its error, as the notice; nothing
// else in the view changes.
func (m Model) applyPaused(msg pausedMsg) Model {
	m.pause.inFlight, m.notice = "", msg.line
	if msg.err != nil {
		m.notice = msg.err.Error()
	}
	return m
}

// cancelPause closes the pause prompt, and a "y" waiting with it, with
// notice.
func (m Model) cancelPause(notice string) Model {
	m.pause.ask, m.gate.confirmAt, m.notice = pauseSuggestion{}, time.Time{}, notice
	return m
}

// suggestionMoved is the notice of a prompt canceled because the
// suggestion changed: what is suggested now, if anything.
func (m Model) suggestionMoved() string {
	if m.budget.PauseTask == "" || m.budget.PauseBusy {
		return noticeSuggestionMoved + ": nothing to pause now"
	}
	return noticeSuggestionMoved + ": now " + m.budget.PauseLabel
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
