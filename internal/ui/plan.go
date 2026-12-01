package ui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The dashboard's Plan view: the web Plan screen. It lists the plans started
// and `n` opens a form (name, folder, idea, Cairn key); ctrl+s starts a
// planning agent in the folder. The form is the confirmation: a paste cannot
// send ctrl+s, so no y prompt follows.

// PlanRow is one plan started: its name, folder and live session ("" when it has ended).
type PlanRow struct{ Name, Repo, Session string }

// PlanForm is what the form collects.
type PlanForm struct{ Name, Folder, Idea, Key string }

// PlanSource reads the plans and starts one; Start returns what happened, in a line.
type PlanSource interface {
	List(ctx context.Context) (repos []string, plans []PlanRow, err error)
	Start(ctx context.Context, f PlanForm) (string, error)
}

// PlanClosedMsg is sent when the Plan view closes.
type PlanClosedMsg struct{}

// planStartTimeout bounds starting a plan: a new window and the agent's first report.
const planStartTimeout = 30 * time.Second

var planFields = []string{"name", "folder", "idea", "Cairn key (optional)"}

// PlanModel is the Plan view.
type PlanModel struct {
	src    PlanSource
	repos  []string
	plans  []PlanRow
	sel    int
	form   bool
	field  int
	vals   [4]string // name, folder, idea, key
	note   string    // the last start's result or the reason it failed
	gen    int
	err    error
	width  int
	height int
}

// NewPlan returns the Plan view over src.
func NewPlan(src PlanSource) PlanModel { return PlanModel{src: src} }

type planLoadedMsg struct {
	gen   int
	repos []string
	plans []PlanRow
	err   error
}

type planStartedMsg struct {
	note string
	err  error
}

// Init reads the plans.
func (m PlanModel) Init() tea.Cmd { return m.load() }

func (m PlanModel) load() tea.Cmd {
	src, gen := m.src, m.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		repos, plans, err := src.List(ctx)
		return planLoadedMsg{gen: gen, repos: repos, plans: plans, err: err}
	}
}

func (m PlanModel) start() tea.Cmd {
	src, f := m.src, PlanForm{m.vals[0], m.vals[1], m.vals[2], m.vals[3]}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), planStartTimeout)
		defer cancel()
		note, err := src.Start(ctx, f)
		return planStartedMsg{note: note, err: err}
	}
}

// Update handles one message.
func (m PlanModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case planLoadedMsg:
		if msg.gen == m.gen {
			m.repos, m.plans, m.err = msg.repos, msg.plans, msg.err
			m.sel = min(m.sel, max(len(m.plans)-1, 0))
		}
	case planStartedMsg:
		if msg.err != nil { // the form stays, so the text is not lost
			m.note = "not started: " + msg.err.Error()
			return m, nil
		}
		m.form, m.note, m.vals = false, msg.note, [4]string{}
		m.gen++
		return m, m.load()
	case tea.KeyMsg:
		if m.form {
			return m.formKey(msg)
		}
		return m.key(msg)
	}
	return m, nil
}

func (m PlanModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "q", "esc":
		return m, func() tea.Msg { return PlanClosedMsg{} }
	case "j", "down":
		m.sel = min(m.sel+1, max(len(m.plans)-1, 0))
	case "k", "up":
		m.sel = max(m.sel-1, 0)
	case "n":
		m.form, m.field, m.note = true, 0, ""
		if m.vals[1] == "" && len(m.repos) > 0 {
			m.vals[1] = m.repos[0]
		}
	case "r":
		m.gen++
		return m, m.load()
	}
	return m, nil
}

// formKey edits the field in focus; ctrl+s starts the plan.
func (m PlanModel) formKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.form = false
	case tea.KeyCtrlS:
		return m, m.start()
	case tea.KeyTab, tea.KeyDown, tea.KeyEnter:
		m.field = (m.field + 1) % len(m.vals)
	case tea.KeyShiftTab, tea.KeyUp:
		m.field = (m.field + len(m.vals) - 1) % len(m.vals)
	case tea.KeyBackspace:
		if r := []rune(m.vals[m.field]); len(r) > 0 {
			m.vals[m.field] = string(r[:len(r)-1])
		}
	case tea.KeyRunes, tea.KeySpace:
		if len(m.vals[m.field]) < 600 {
			m.vals[m.field] += string(msg.Runes)
		}
	}
	return m, nil
}

// WithPlan returns m with the N key enabled in the popup: N shows the model
// open builds until it sends PlanClosedMsg.
func (m Model) WithPlan(open func() tea.Model) Model {
	return m.withView("plan", func(string) tea.Model { return open() })
}

// openPlan shows the Plan view, or says it opens in the popup.
func (m Model) openPlan() (Model, tea.Cmd) {
	open := m.views["plan"]
	if open == nil {
		m.notice = "the plan view opens in the popup (curia ui)"
		return m, nil
	}
	return m.showChild(open(""))
}

func (PlanClosedMsg) closedChild() {}

func init() {
	registerCommand(command{keys: []string{"N"}, help: "N plan", order: 170, run: Model.openPlan})
}
