package ui

import (
	"context"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
)

// The PRs view (the web PRs page): each repository's pull requests with their CI checks and
// merge-phase bar, and the reviews that are not in a pull request yet. It only reads.

// PRItem is one pull request. Every string is untrusted.
type PRItem struct {
	Number                              int
	Title, State, Review, Checks, Phase string
	Bar                                 string // the phases it has been in, one cell per slice of time
	Since, Cost                         string // how long in the phase; what its task cost
}

// PRRepo is one repository's pull requests; Note is why there are none to show.
type PRRepo struct {
	Name, Note string
	Open, Done []PRItem
}

// PRWaiting is a review that is not in a pull request yet.
type PRWaiting struct{ Task, Title, Review, Tests, Cost string }

// PRsData is what the view shows; Projects are the names the filter cycles through.
type PRsData struct {
	Projects []string
	Repos    []PRRepo
	Waiting  []PRWaiting
}

// PRsSource reads the data of the project ("" for all); it may take seconds (gh).
type PRsSource func(ctx context.Context, project string) (PRsData, error)

// PRsClosedMsg is sent when the PRs view closes.
type PRsClosedMsg struct{}

// PRsModel is the read-only PRs view.
type PRsModel struct {
	src     PRsSource
	project string
	data    PRsData
	loaded  bool
	err     error
	gen     int
	at      int // first line on screen
	width   int
	height  int
}

// NewPRs returns the PRs view over src.
func NewPRs(src PRsSource) PRsModel { return PRsModel{src: src} }

type prsLoadedMsg struct {
	gen  int
	data PRsData
	err  error
}

// Init reads the pull requests.
func (m PRsModel) Init() tea.Cmd { return m.load() }

func (m PRsModel) load() tea.Cmd {
	src, project, gen := m.src, m.project, m.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), reviewDetailTimeout)
		defer cancel()
		d, err := src(ctx, project)
		return prsLoadedMsg{gen: gen, data: d, err: err}
	}
}

// reload reads again, dropping any read in flight.
func (m PRsModel) reload() (PRsModel, tea.Cmd) {
	m.gen++
	m.at = 0
	return m, m.load()
}

// Update handles one message.
func (m PRsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case prsLoadedMsg:
		if msg.gen == m.gen {
			m.data, m.err, m.loaded = msg.data, msg.err, true
		}
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m PRsModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "q", "esc":
		return m, func() tea.Msg { return PRsClosedMsg{} }
	case "j", "down":
		m.at++
	case "k", "up":
		m.at = max(m.at-1, 0)
	case "f": // the next project, then all
		i := slices.Index(m.data.Projects, m.project)
		m.project = ""
		if i+1 < len(m.data.Projects) {
			m.project = m.data.Projects[i+1]
		}
		return m.reload()
	case "r":
		return m.reload()
	}
	return m, nil
}

// WithPRs returns m with the p key enabled in the popup: p shows the model open builds until it sends PRsClosedMsg.
func (m Model) WithPRs(open func() tea.Model) Model {
	return m.withView("prs", func(string) tea.Model { return open() })
}

// openPRs shows the PRs view, or says it opens in the popup.
func (m Model) openPRs() (Model, tea.Cmd) {
	open := m.views["prs"]
	if open == nil {
		m.notice = "the pull requests open in the popup (curia ui)"
		return m, nil
	}
	return m.showChild(open(""))
}

func (PRsClosedMsg) closedChild() {}

func init() {
	registerCommand(command{keys: []string{"p"}, help: "p PRs", order: 155, run: Model.openPRs})
}
