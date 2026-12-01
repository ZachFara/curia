package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const heldTimeout = 10 * time.Second

// HeldRow is one message held for a decision: where it would go and why.
type HeldRow struct {
	ID, Target, Text, Why string
}

// HeldSource lists the held messages (the web Say page's list) and acts on
// one: Send releases it (queued, then delivered), Cancel undoes it. The
// lines are what to show afterwards.
type HeldSource interface {
	List(ctx context.Context) ([]HeldRow, error)
	Send(ctx context.Context, id string) (string, error)
	Cancel(ctx context.Context, id string) (string, error)
}

// HeldClosedMsg is sent when the held-messages view closes.
type HeldClosedMsg struct{}

// HeldModel is the held-messages view: j/k, s sends after a confirmation,
// c cancels, r refreshes. readOnly is why sending is unavailable, or "".
type HeldModel struct {
	src      HeldSource
	now      func() time.Time
	readOnly string

	rows   []HeldRow
	cursor int
	asking bool
	gate   confirmGate
	busy   bool
	notice string
	err    error

	width, height int
}

// NewHeld returns the held-messages view over src.
func NewHeld(src HeldSource, now func() time.Time, readOnly string) HeldModel {
	return HeldModel{src: src, now: now, readOnly: readOnly}
}

type heldLoadedMsg struct {
	rows []HeldRow
	err  error
}

type heldDoneMsg struct {
	line string
	err  error
}

type heldConfirmMsg struct{ seq int }

// Init reads the held messages.
func (m HeldModel) Init() tea.Cmd {
	src := m.src
	return call(heldTimeout, func(ctx context.Context) tea.Msg {
		rows, err := src.List(ctx)
		return heldLoadedMsg{rows: rows, err: err}
	})
}

// Update handles one message.
func (m HeldModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case heldLoadedMsg:
		m.rows, m.err = msg.rows, msg.err
		m.cursor = min(m.cursor, max(len(m.rows)-1, 0))
	case heldDoneMsg:
		m.busy, m.notice = false, msg.line
		if msg.err != nil {
			m.notice = "not done: " + cleanLine(msg.err.Error(), 160)
		}
		return m, m.Init()
	case heldConfirmMsg:
		if m.gate.due(msg.seq) {
			return m.act(false)
		}
	case tea.KeyMsg:
		m.gate.keyed(m.now())
		return m.key(msg)
	}
	return m, nil
}

func (m HeldModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case m.busy:
		return m, nil
	case m.gate.waiting():
		if m.gate.late() {
			m.notice = noticeTooSoon
			return m, nil
		}
		return m.act(false)
	case m.asking:
		return m.askKey(msg)
	}
	m.notice = ""
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "q", "esc":
		return m, func() tea.Msg { return HeldClosedMsg{} }
	case "j", "down":
		m.cursor = min(m.cursor+1, max(len(m.rows)-1, 0))
	case "k", "up":
		m.cursor = max(m.cursor-1, 0)
	case "r":
		return m, m.Init()
	case "c":
		return m.act(true)
	case "s":
		switch {
		case len(m.rows) == 0:
		case m.readOnly != "":
			m.notice = m.readOnly
		default:
			m.asking = true
			m.gate.open(m.now())
		}
	}
	return m, nil
}

// askKey takes the y that sends the message; the gate refuses a hasty one.
func (m HeldModel) askKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Paste || msg.String() != "y" {
		m.asking, m.notice = false, "canceled"
		return m, nil
	}
	if now := m.now(); m.gate.soon(now) {
		m.gate.refuse(now)
		m.notice = noticeTooSoon
		return m, nil
	}
	seq := m.gate.take(m.now())
	return m, tea.Tick(burstGap, func(time.Time) tea.Msg { return heldConfirmMsg{seq: seq} })
}

// act cancels (cancel) or sends the selected message.
func (m HeldModel) act(cancel bool) (tea.Model, tea.Cmd) {
	if m.cursor >= len(m.rows) {
		return m, nil
	}
	if !cancel && m.readOnly != "" {
		return m, nil
	}
	m.gate.confirmAt, m.asking, m.busy = time.Time{}, false, true
	src, id := m.src, m.rows[m.cursor].ID
	return m, call(heldTimeout, func(ctx context.Context) tea.Msg {
		do := src.Send
		if cancel {
			do = src.Cancel
		}
		line, err := do(ctx, id)
		return heldDoneMsg{line: line, err: err}
	})
}

const heldHelp = "j/k move  s send  c cancel  r refresh  q back"

// View draws one line per held message with its target and why, the text
// under the one selected. Every string is cleaned and bounded.
func (m HeldModel) View() string {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	head := "HELD MESSAGES"
	if m.readOnly != "" {
		head += " (read-only: " + cleanLine(m.readOnly, 80) + ")"
	}
	out := []string{head}
	if m.err != nil {
		out = append(out, "read failed: "+cleanLine(m.err.Error(), 120))
	}
	for i, r := range m.rows {
		out = append(out, fmt.Sprintf("%s%s  to %s  (%s)", cursorMark(i == m.cursor), cleanLine(r.ID, 20), cleanLine(r.Target, 50), cleanLine(r.Why, 60)))
		if i == m.cursor {
			out = append(out, "    "+cleanLine(r.Text, 300))
		}
	}
	if len(m.rows) == 0 && m.err == nil {
		out = append(out, "nothing is held")
	}
	for m.height > 0 && len(out) < m.height-1 {
		out = append(out, "")
	}
	out = append(out, m.status())
	clip := lipgloss.NewStyle().MaxWidth(w)
	for i, l := range out {
		out[i] = clip.Render(l)
	}
	return strings.Join(out, "\n")
}

func (m HeldModel) status() string {
	switch {
	case m.asking && m.cursor < len(m.rows):
		return "y sends " + cleanLine(m.rows[m.cursor].ID, 20) + ", any key cancels. " + cleanLine(m.notice, 60)
	case m.notice != "":
		return cleanLine(m.notice, 200)
	}
	return heldHelp
}

// WithHeld returns m with the m key enabled in the popup: m shows the model
// open builds until it sends HeldClosedMsg.
func (m Model) WithHeld(open func() tea.Model) Model {
	return m.withView("held", func(string) tea.Model { return open() })
}

// openHeld shows the held-messages view, or says it opens in the popup.
func (m Model) openHeld() (Model, tea.Cmd) {
	open := m.views["held"]
	if open == nil {
		m.notice = "held messages open in the popup (curia ui)"
		return m, nil
	}
	return m.showChild(open(""))
}

func (HeldClosedMsg) closedChild() {}

func init() {
	registerCommand(command{keys: []string{"m"}, help: "m held", order: 176, run: Model.openHeld})
}
