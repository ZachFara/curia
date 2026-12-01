package ui

import (
	"context"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/tmux"
)

// The Today view (y): the web Today screen in the terminal. Running agents,
// then In progress, Up next and Done since yesterday, and the "while you were
// away" card, which d dismisses. Enter jumps to the selected row's pane.

// TodayCard is the "While you were away" card: ID is "away" or "gap". Text is untrusted.
type TodayCard struct{ ID, Text string }

// TodayData is what the view shows; every string in it is untrusted.
type TodayData struct {
	Running    []model.Session // working, waiting or needing a decision
	InProgress []task.Card
	UpNext     []task.Card
	Done       []task.Card
	Card       *TodayCard // nil when there is none
}

// TodaySource reads Today and dismisses its card.
type TodaySource interface {
	Today(ctx context.Context) (TodayData, error)
	Dismiss(ctx context.Context, cardID string) error
}

// TodayClosedMsg is sent when the Today view closes.
type TodayClosedMsg struct{}

func (TodayClosedMsg) closedChild() {}

// todayRow is one selectable line: a session or a task card.
type todayRow struct {
	section string
	label   string // id, untrusted
	text    string // title or state, untrusted
	session model.Session
}

type (
	todayReadMsg struct {
		data TodayData
		err  error
	}
	todayDoneMsg struct{ err error }
)

// TodayModel is the Today view's Bubble Tea model.
type TodayModel struct {
	src  TodaySource
	tm   tmux.Client
	now  func() time.Time
	data TodayData
	rows []todayRow

	cursor        int
	loaded        bool
	notice        string
	err           error
	width, height int
}

// NewToday returns the Today view over src; tm is used only to jump to a pane.
func NewToday(src TodaySource, tm tmux.Client, now func() time.Time) TodayModel {
	return TodayModel{src: src, tm: tm, now: now}
}

// Init reads Today.
func (m TodayModel) Init() tea.Cmd { return m.read() }

func (m TodayModel) read() tea.Cmd {
	src := m.src
	return call(refreshTimeout, func(ctx context.Context) tea.Msg {
		d, err := src.Today(ctx)
		return todayReadMsg{d, err}
	})
}

// todayRows lays the data out in section order.
func todayRows(d TodayData) []todayRow {
	var rows []todayRow
	for _, s := range d.Running {
		rows = append(rows, todayRow{"Running now", s.ID, string(s.State), s})
	}
	for _, sec := range []struct {
		name  string
		cards []task.Card
	}{{"In progress", d.InProgress}, {"Up next", d.UpNext}, {"Done since yesterday", d.Done}} {
		for _, c := range sec.cards {
			r := todayRow{section: sec.name, label: c.Task.ID, text: c.Task.Title}
			if len(c.Sessions) > 0 {
				r.session = c.Sessions[0]
			}
			rows = append(rows, r)
		}
	}
	return rows
}

// Update handles one message.
func (m TodayModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case todayReadMsg:
		m.err = msg.err
		if msg.err == nil {
			m.data, m.rows, m.loaded = msg.data, todayRows(msg.data), true
			m.cursor = min(m.cursor, max(len(m.rows)-1, 0))
		}
	case todayDoneMsg:
		if m.err = msg.err; msg.err == nil {
			return m, m.read()
		}
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m TodayModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.notice = ""
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "q", "esc", "y":
		return m, func() tea.Msg { return TodayClosedMsg{} }
	case "j", "down":
		m.cursor = min(m.cursor+1, max(len(m.rows)-1, 0))
	case "k", "up":
		m.cursor = max(m.cursor-1, 0)
	case "r":
		return m, m.read()
	case "d":
		if m.data.Card == nil {
			m.notice = "no card to dismiss"
			return m, nil
		}
		src, id := m.src, m.data.Card.ID
		return m, call(refreshTimeout, func(ctx context.Context) tea.Msg { return todayDoneMsg{src.Dismiss(ctx, id)} })
	case "enter":
		return m.jump()
	}
	return m, nil
}

// jump switches to the selected row's pane and quits, as the dashboard's popup jump does.
func (m TodayModel) jump() (tea.Model, tea.Cmd) {
	if m.cursor >= len(m.rows) {
		return m, nil
	}
	s := m.rows[m.cursor].session
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	panes, _ := m.tm.ListPanes(ctx)
	if why := unreachable(s, panes); why != "" {
		m.notice = "jump failed: " + why
		return m, nil
	}
	if err := m.tm.SwitchTo(ctx, s.Pane); err != nil {
		m.notice = fmt.Sprintf("jump failed: %v", err)
		return m, nil
	}
	return m, tea.Quit
}

// WithToday returns m with the y key enabled in the popup: y shows the model
// open builds until it sends TodayClosedMsg.
func (m Model) WithToday(open func() tea.Model) Model {
	return m.withView("today", func(string) tea.Model { return open() })
}

func (m Model) openToday() (Model, tea.Cmd) {
	open := m.views["today"]
	if open == nil {
		m.notice = "Today opens in the popup (curia ui)"
		return m, nil
	}
	return m.showChild(open(""))
}

func init() {
	registerCommand(command{keys: []string{"y"}, help: "y today", order: 165, run: Model.openToday})
}
