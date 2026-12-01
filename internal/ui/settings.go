package ui

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// settingsTimeout bounds one read or write of the settings.
const settingsTimeout = 5 * time.Second

// SettingRow is one config key as `curia config list` shows it.
type SettingRow struct {
	Key, Value string
	Source     string // default, user, repo or flag
	Refused    string // a repository value that was ignored, and why; "" when none
	Editable   bool   // a scalar the dashboard may change
}

// SettingsSource is the settings view's data and its one write: the same
// rows `config list` prints, and the function `config set` uses.
type SettingsSource interface {
	Rows(ctx context.Context) ([]SettingRow, error)
	Set(ctx context.Context, key, value string) (string, error) // the line to show
}

// AutoSkillRow is one repository's switch under a pinned skill: whether
// agents run it before submitting a review (review.auto_repos).
type AutoSkillRow struct {
	Repo, Skill string
	On          bool
}

// AutoSkillSource is the optional second half of a SettingsSource: the
// per-repository skill switches and the write that flips one. The view asks
// with a type assertion, so a source without it shows only the keys.
type AutoSkillSource interface {
	AutoSkills(ctx context.Context) ([]AutoSkillRow, error)
	SetAutoSkill(ctx context.Context, repo, skill string, on bool) (string, error) // the line to show
}

// SettingsClosedMsg is sent when the settings view closes.
type SettingsClosedMsg struct{}

// SettingsModel is the settings view (spec F28): every key with its value
// and layer; with no readOnly reason, `e` changes a scalar after a
// confirmation.
type SettingsModel struct {
	src      SettingsSource
	now      func() time.Time
	readOnly string // why editing is unavailable; "": it is available

	rows   []SettingRow
	auto   []AutoSkillRow // listed after the keys; the cursor runs on into them
	cursor int
	notice string
	err    error

	typing bool // typing the new value
	input  string
	asking bool // the value is typed; waiting for y
	gate   confirmGate
	busy   bool

	width, height int
}

// NewSettings returns the settings view over src; readOnly is the reason
// editing is unavailable (the user guard refused), or "".
func NewSettings(src SettingsSource, now func() time.Time, readOnly string) SettingsModel {
	return SettingsModel{src: src, now: now, readOnly: readOnly}
}

type settingsLoadedMsg struct {
	rows []SettingRow
	auto []AutoSkillRow
	err  error
}

type settingsSetMsg struct {
	line string
	err  error
}

type settingsConfirmMsg struct{ seq int }

// Init reads the rows.
func (m SettingsModel) Init() tea.Cmd { return m.load() }

func (m SettingsModel) load() tea.Cmd {
	src := m.src
	return call(settingsTimeout, func(ctx context.Context) tea.Msg {
		rows, err := src.Rows(ctx)
		var auto []AutoSkillRow
		if as, ok := src.(AutoSkillSource); ok && err == nil {
			auto, _ = as.AutoSkills(ctx) // a failure here leaves the section out; the keys still show
		}
		return settingsLoadedMsg{rows: rows, auto: auto, err: err}
	})
}

func (m SettingsModel) row() (SettingRow, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return SettingRow{}, false
	}
	return m.rows[m.cursor], true
}

// autoRow is the switch under the cursor, when the cursor is past the keys.
func (m SettingsModel) autoRow() (AutoSkillRow, bool) {
	i := m.cursor - len(m.rows)
	if i < 0 || i >= len(m.auto) {
		return AutoSkillRow{}, false
	}
	return m.auto[i], true
}

// last is the index of the last line the cursor may reach.
func (m SettingsModel) last() int { return max(len(m.rows)+len(m.auto)-1, 0) }

// Update handles one message.
func (m SettingsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case settingsLoadedMsg:
		m.err = msg.err
		if msg.err == nil {
			first := m.rows == nil
			m.rows, m.auto = msg.rows, msg.auto
			m.cursor = min(m.cursor, m.last())
			if first { // start on something that can be changed
				for i, r := range m.rows {
					if r.Editable {
						m.cursor = i
						break
					}
				}
			}
		}
	case settingsSetMsg:
		m.busy, m.notice = false, msg.line
		if msg.err != nil {
			m.notice = "not changed: " + cleanLine(msg.err.Error(), 160)
		}
		return m, m.load()
	case settingsConfirmMsg:
		if m.gate.due(msg.seq) {
			return m.startSet()
		}
	case tea.KeyMsg:
		m.gate.keyed(m.now())
		return m.key(msg)
	}
	return m, nil
}

func (m SettingsModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case m.gate.waiting():
		return m.keyAfterConfirm()
	case m.asking:
		return m.askKey(msg)
	case m.typing:
		return m.typed(msg), nil
	}
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "q", "esc":
		return m, func() tea.Msg { return SettingsClosedMsg{} }
	case "j", "down":
		m.cursor = min(m.cursor+1, m.last())
	case "k", "up":
		m.cursor = max(m.cursor-1, 0)
	case "r":
		return m, m.load()
	case "e":
		return m.edit(), nil
	}
	return m, nil
}

// edit opens the value prompt for the selected key, or says why not.
func (m SettingsModel) edit() SettingsModel {
	r, ok := m.row()
	a, isAuto := m.autoRow()
	switch {
	case !ok && !isAuto:
	case m.readOnly != "":
		m.notice = m.readOnly
	case m.busy:
		m.notice = "still saving"
	case isAuto: // a switch flips after the confirmation, with no value to type
		m.asking, m.input, m.notice = true, onOff(!a.On), ""
		m.gate.open(m.now())
	case !r.Editable:
		m.notice = cleanLine(r.Key, 60) + " is not changed from here: use curia config set or edit"
	default:
		m.typing, m.input, m.notice = true, "", ""
	}
	return m
}

// typed handles a key while the new value is typed.
func (m SettingsModel) typed(msg tea.KeyMsg) SettingsModel {
	switch msg.Type {
	case tea.KeyEsc:
		m.typing = false
	case tea.KeyEnter:
		if m.input == "" {
			m.typing = false
			break
		}
		m.typing, m.asking = false, true
		m.gate.open(m.now())
	case tea.KeyBackspace:
		if r := []rune(m.input); len(r) > 0 {
			m.input = string(r[:len(r)-1])
		}
	case tea.KeyRunes, tea.KeySpace:
		if len(m.input) < 200 {
			m.input += string(msg.Runes)
		}
	}
	return m
}

// askKey takes the y of the confirmation: the wait since the prompt opened
// and the burst rule (a y within burstGap of another key) refuse it, and any
// other key or a paste cancels. A good y waits out burstGap (keyAfterConfirm).
func (m SettingsModel) askKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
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
	return m, tea.Tick(burstGap, func(time.Time) tea.Msg { return settingsConfirmMsg{seq: seq} })
}

// keyAfterConfirm: a key within burstGap of the y arrived with it, so the y
// is refused; a later one means the wait's message is late, and the change goes.
func (m SettingsModel) keyAfterConfirm() (tea.Model, tea.Cmd) {
	if m.gate.late() {
		m.notice = noticeTooSoon
		return m, nil
	}
	return m.startSet()
}

func (m SettingsModel) startSet() (tea.Model, tea.Cmd) {
	r, ok := m.row()
	a, isAuto := m.autoRow()
	if !ok && !isAuto {
		return m, nil
	}
	m.gate.confirmAt, m.asking, m.busy = time.Time{}, false, true
	src, key, value := m.src, r.Key, m.input
	if as, can := m.src.(AutoSkillSource); isAuto && can {
		return m, call(settingsTimeout, func(ctx context.Context) tea.Msg {
			line, err := as.SetAutoSkill(ctx, a.Repo, a.Skill, value == "on")
			return settingsSetMsg{line: line, err: err}
		})
	}
	return m, call(settingsTimeout, func(ctx context.Context) tea.Msg {
		line, err := src.Set(ctx, key, value)
		return settingsSetMsg{line: line, err: err}
	})
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// cleanLine is a bounded single line of untrusted text.
func cleanLine(s string, n int) string {
	s = strings.TrimSpace(clean(s))
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// WithSettings returns m with the S key enabled in the popup: S shows the
// model open builds until it sends SettingsClosedMsg.
func (m Model) WithSettings(open func() tea.Model) Model {
	return m.withView("settings", func(string) tea.Model { return open() })
}

// openSettings shows the settings view, or says it opens in the popup.
func (m Model) openSettings() (Model, tea.Cmd) {
	open := m.views["settings"]
	if open == nil {
		m.notice = "the settings open in the popup (curia ui)"
		return m, nil
	}
	return m.showChild(open(""))
}

func (SettingsClosedMsg) closedChild() {}

func init() {
	registerCommand(command{keys: []string{"S"}, help: "S settings", order: 170, run: Model.openSettings})
}
