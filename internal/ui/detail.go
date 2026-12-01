package ui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ZachFara/curia/internal/model"
)

// The agent detail view (spec F24): a drill-in for one session.
// It offers no action of its own: Enter hands over to the dashboard's jump
// (DetailJumpMsg), Esc goes back.

const (
	// detailEvery is how often the shown session is read again.
	detailEvery = 2 * time.Second
	// detailTimeout bounds one Detail read; detailDiffTimeout one Diff (git).
	detailTimeout     = 10 * time.Second
	detailDiffTimeout = 30 * time.Second
	// maxDetailDiffLines bounds the drawn diff stat.
	maxDetailDiffLines = 40
)

// DetailData is what the view shows about one session. Every string in it is untrusted.
type DetailData struct {
	Session  model.Session
	Tail     []string // the transcript's last lines, already cleaned
	TailNote string   // why the tail is empty, or a warning; "" when none
	Tickets  []model.Decision
	Messages []model.Message
	// TaskCostUSD is the task branch's cost, when TaskCostKnown.
	TaskCostUSD   float64
	TaskCostKnown bool
	// WaitingOn is the ids of the tasks the session's task waits for, not done yet.
	WaitingOn []string
	// Budget is the task's budget and spend (F16); zero when it has none.
	Budget model.Budget
	// Activity is F27's time by class and last events; the section is drawn
	// only when ActivityOK (a source with no F27 data leaves it false).
	Activity   []string
	ActivityOK bool
	// Resources is the CPU and memory line (F19), "" when the source has none.
	Resources string
}

// DetailDiff is the diff panel: drawn only when Has (a session with no worktree has none).
type DetailDiff struct {
	Has        bool
	Stat, Note string
}

// DetailSource is where the view reads. Detail is quick (rows and a bounded
// transcript tail); Diff runs git and may take seconds, so it is asked apart.
type DetailSource interface {
	Detail(ctx context.Context, sessionID string) (DetailData, error)
	Diff(ctx context.Context, sessionID string) (DetailDiff, error)
}

// DetailClosedMsg is sent when the detail view closes (Esc, q).
type DetailClosedMsg struct{}

// DetailJumpMsg is sent on Enter: the dashboard closes the view and jumps to the pane as it does for its own Enter.
// With Answer set (the a key) the dashboard opens the decide view for that session instead;
// with Assign set (A) it opens the board to pick a task, as n does.
type DetailJumpMsg struct {
	Answer string
	Assign bool
}

type (
	detailMsg struct {
		data DetailData
		err  error
	}
	detailDiffMsg struct {
		diff DetailDiff
		err  error
	}
	detailTickMsg struct{}
)

// DetailModel is the detail view's Bubble Tea model.
type DetailModel struct {
	src  DetailSource
	id   string
	now  func() time.Time
	tick func(time.Duration, tea.Msg) tea.Cmd // schedules a refresh; tests replace it

	data    DetailData
	loaded  bool
	err     error // the last Detail read's error
	diff    DetailDiff
	diffErr error
	asking  bool // a Detail is in flight (one at a time)
	offset  int
	width   int
	height  int
}

// NewDetail returns the detail view of session id over src.
func NewDetail(src DetailSource, id string, now func() time.Time) DetailModel {
	return DetailModel{src: src, id: id, now: now, tick: reviewTick}
}

// Init reads the session and the diff and starts the refresh chain.
func (m DetailModel) Init() tea.Cmd {
	src, id := m.src, m.id
	return tea.Batch(m.readCmd(),
		call(detailDiffTimeout, func(ctx context.Context) tea.Msg {
			d, err := src.Diff(ctx, id)
			return detailDiffMsg{d, err}
		}),
		m.tick(detailEvery, detailTickMsg{}))
}

func (m DetailModel) readCmd() tea.Cmd {
	src, id := m.src, m.id
	return call(detailTimeout, func(ctx context.Context) tea.Msg {
		d, err := src.Detail(ctx, id)
		return detailMsg{d, err}
	})
}

// Update handles one message.
func (m DetailModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case detailMsg:
		m.asking, m.err = false, msg.err
		if msg.err == nil {
			m.data, m.loaded = msg.data, true
		}
	case detailDiffMsg:
		m.diff, m.diffErr = msg.diff, msg.err
	case detailTickMsg:
		next := m.tick(detailEvery, detailTickMsg{})
		if m.asking {
			return m, next
		}
		m.asking = true
		return m, tea.Batch(m.readCmd(), next)
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m.clamp(), nil
}

func (m DetailModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc", "q":
		return m, func() tea.Msg { return DetailClosedMsg{} }
	case "enter":
		return m, func() tea.Msg { return DetailJumpMsg{} }
	case "a":
		id := m.id
		return m, func() tea.Msg { return DetailJumpMsg{Answer: id} }
	case "A":
		return m, func() tea.Msg { return DetailJumpMsg{Assign: true} }
	case "j", "down":
		m.offset++
	case "k", "up":
		m.offset--
	case "pgdown", " ":
		m.offset += max(m.room()-1, 1)
	case "pgup":
		m.offset -= max(m.room()-1, 1)
	}
	return m.clamp(), nil
}

func (m DetailModel) clamp() DetailModel {
	m.offset = max(min(m.offset, len(m.body())-m.room()), 0)
	return m
}

// WithDetail returns m with the i key enabled in the popup: it shows the
// model open builds for the selected session's id until it sends DetailClosedMsg.
func (m Model) WithDetail(open func(sessionID string) tea.Model) Model {
	return m.withView("detail", open)
}

// openDetail shows the detail view of the selected row's session (a team's
// row: the member Enter would jump to).
func (m Model) openDetail() (Model, tea.Cmd) {
	r, ok := m.current()
	switch {
	case !ok:
		return m, nil
	case m.mode != ModePopup || m.views["detail"] == nil:
		m.notice = "the agent detail opens in the popup (curia ui)"
		return m, nil
	}
	return m.showChild(m.views["detail"](r.target().ID))
}

func (DetailClosedMsg) closedChild() {}

func init() {
	registerCommand(command{keys: []string{"i"}, help: "i detail", order: 20, run: Model.openDetail})
}

// fromDetail is the dashboard's side of the detail view's Enter, a and A keys.
func (m Model) fromDetail(msg DetailJumpMsg) (Model, tea.Cmd) {
	if msg.Answer == "" && !msg.Assign {
		m.child, m.chain = nil, m.chain+1
		next, cmd := m.jump()
		return next, tea.Batch(cmd, next.refresh())
	}
	if msg.Assign {
		return m.openBoard(noticePickTask)
	}
	id, why := msg.Answer, ""
	switch c := m.counts[id]; {
	case c.Blocking+c.Assume == 0:
		why = "no open decisions"
	case m.views["decide"] == nil:
		why = noticeNoAnswer
		if m.noDecide != "" {
			why = m.noDecide
		}
	default:
		return m.showChild(m.views["decide"](id))
	}
	m.child, m.notice, m.chain = nil, why, m.chain+1
	return m, m.refresh()
}
