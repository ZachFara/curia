package ui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// skillsTimeout bounds one read; skillsSendTimeout the typing into sessions.
const (
	skillsTimeout     = 5 * time.Second
	skillsSendTimeout = 30 * time.Second
	skillsMaxTargets  = 20 // the web form's limit
)

// SkillRow is one skill Claude Code can see.
type SkillRow struct{ Name, Desc, Source string }

// SkillTarget is one live session to type a skill into.
type SkillTarget struct{ ID, Label, State string }

// SkillsSource is the skills view's data and its one write: the web's skill
// list, its live sessions, and the guarded typing of /<skill> into some of
// them, answered as one line per session.
type SkillsSource interface {
	Skills(ctx context.Context) ([]SkillRow, error)
	Sessions(ctx context.Context) ([]SkillTarget, error)
	Send(ctx context.Context, skill string, ids []string) ([]string, error)
}

// SkillsClosedMsg is sent when the skills view closes.
type SkillsClosedMsg struct{}

type skillsStep int

const (
	skillsPick    skillsStep = iota // choosing the skill
	skillsTargets                   // ticking sessions
	skillsAsk                       // waiting for y
	skillsBusy                      // typing in flight
	skillsDone                      // the result lines are shown
)

// SkillsModel is the skills view: pick a skill, tick sessions with space,
// confirm with y, read what each session did.
type SkillsModel struct {
	src      SkillsSource
	now      func() time.Time
	readOnly string // why sending is unavailable; "": it is available

	step    skillsStep
	skills  []SkillRow
	targets []SkillTarget
	picked  map[string]bool
	cursor  int // in the skills, or in the targets
	chosen  string
	gate    confirmGate
	result  []string
	notice  string
	err     error

	width, height int
}

// NewSkills returns the skills view over src; readOnly is the reason sending
// is unavailable (the user guard refused), or "".
func NewSkills(src SkillsSource, now func() time.Time, readOnly string) SkillsModel {
	return SkillsModel{src: src, now: now, readOnly: readOnly, picked: map[string]bool{}}
}

type skillsLoadedMsg struct {
	skills  []SkillRow
	targets []SkillTarget
	err     error
}

type skillsSentMsg struct {
	lines []string
	err   error
}

type skillsConfirmMsg struct{ seq int }

// Init reads the skills and the live sessions.
func (m SkillsModel) Init() tea.Cmd {
	src := m.src
	return call(skillsTimeout, func(ctx context.Context) tea.Msg {
		sk, err := src.Skills(ctx)
		if err != nil {
			return skillsLoadedMsg{err: err}
		}
		ts, err := src.Sessions(ctx)
		return skillsLoadedMsg{skills: sk, targets: ts, err: err}
	})
}

// size is how many rows the current step lists.
func (m SkillsModel) size() int {
	if m.step == skillsTargets {
		return len(m.targets)
	}
	return len(m.skills)
}

// Update handles one message.
func (m SkillsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case skillsLoadedMsg:
		m.skills, m.targets, m.err = msg.skills, msg.targets, msg.err
	case skillsSentMsg:
		m.step, m.result = skillsDone, msg.lines
		if msg.err != nil {
			m.result = []string{"not sent: " + cleanLine(msg.err.Error(), 160)}
		}
	case skillsConfirmMsg:
		if m.gate.due(msg.seq) {
			return m.send()
		}
	case tea.KeyMsg:
		m.gate.keyed(m.now())
		return m.key(msg)
	}
	return m, nil
}

func (m SkillsModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case m.step == skillsBusy:
		return m, nil
	case m.gate.waiting():
		return m.keyAfterConfirm()
	case m.step == skillsAsk:
		return m.askKey(msg)
	}
	m.notice = ""
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "q":
		return m, func() tea.Msg { return SkillsClosedMsg{} }
	case "esc":
		return m.back()
	case "j", "down":
		m.cursor = min(m.cursor+1, max(m.size()-1, 0))
	case "k", "up":
		m.cursor = max(m.cursor-1, 0)
	case " ":
		return m.tick(), nil
	case "enter":
		return m.enter(), nil
	}
	return m, nil
}

// back goes one step back, or closes from the first.
func (m SkillsModel) back() (tea.Model, tea.Cmd) {
	if m.step == skillsPick {
		return m, func() tea.Msg { return SkillsClosedMsg{} }
	}
	return m.reset(), nil
}

// reset is the first step again, with nothing ticked.
func (m SkillsModel) reset() SkillsModel {
	m.step, m.cursor, m.result, m.picked = skillsPick, 0, nil, map[string]bool{}
	return m
}

// tick toggles the session under the cursor.
func (m SkillsModel) tick() SkillsModel {
	if m.step != skillsTargets || m.cursor >= len(m.targets) {
		return m
	}
	id := m.targets[m.cursor].ID
	switch {
	case m.picked[id]:
		delete(m.picked, id)
	case len(m.picked) >= skillsMaxTargets:
		m.notice = "at most 20 sessions"
	default:
		m.picked[id] = true
	}
	return m
}

// enter moves on: from the skill to the sessions, from the sessions to the confirmation.
func (m SkillsModel) enter() SkillsModel {
	switch {
	case m.step == skillsPick && m.cursor < len(m.skills):
		m.step, m.cursor, m.chosen = skillsTargets, 0, m.skills[m.cursor].Name
	case m.step == skillsDone:
		return m.reset()
	case m.step != skillsTargets:
	case m.readOnly != "":
		m.notice = m.readOnly
	case len(m.picked) == 0:
		m.notice = "space ticks a session first"
	default:
		m.step = skillsAsk
		m.gate.open(m.now())
	}
	return m
}

// askKey takes the y of the confirmation; the gate's wait and burst rules refuse a hasty one.
func (m SkillsModel) askKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Paste || msg.String() != "y" {
		m.step, m.notice = skillsTargets, "canceled"
		return m, nil
	}
	if now := m.now(); m.gate.soon(now) {
		m.gate.refuse(now)
		m.notice = noticeTooSoon
		return m, nil
	}
	seq := m.gate.take(m.now())
	return m, tea.Tick(burstGap, func(time.Time) tea.Msg { return skillsConfirmMsg{seq: seq} })
}

// keyAfterConfirm: a key within burstGap of the y arrived with it, so the y is refused.
func (m SkillsModel) keyAfterConfirm() (tea.Model, tea.Cmd) {
	if m.gate.late() {
		m.notice = noticeTooSoon
		return m, nil
	}
	return m.send()
}

func (m SkillsModel) send() (tea.Model, tea.Cmd) {
	m.gate.confirmAt, m.step = time.Time{}, skillsBusy
	src, skill := m.src, m.chosen
	ids := make([]string, 0, len(m.picked))
	for _, t := range m.targets { // in the table's order
		if m.picked[t.ID] {
			ids = append(ids, t.ID)
		}
	}
	return m, call(skillsSendTimeout, func(ctx context.Context) tea.Msg {
		lines, err := src.Send(ctx, skill, ids)
		return skillsSentMsg{lines: lines, err: err}
	})
}

// WithSkills returns m with the K key enabled in the popup: K shows the
// model open builds until it sends SkillsClosedMsg.
func (m Model) WithSkills(open func() tea.Model) Model {
	return m.withView("skills", func(string) tea.Model { return open() })
}

// openSkills shows the skills view, or says it opens in the popup.
func (m Model) openSkills() (Model, tea.Cmd) {
	open := m.views["skills"]
	if open == nil {
		m.notice = "run a skill from the popup (curia ui)"
		return m, nil
	}
	return m.showChild(open(""))
}

func (SkillsClosedMsg) closedChild() {}

func init() {
	registerCommand(command{keys: []string{"K"}, help: "K skills", order: 175, run: Model.openSkills})
}
