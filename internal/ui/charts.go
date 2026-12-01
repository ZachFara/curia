package ui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The dashboard's Charts view: the web Charts screen as text bars. Tabs 1 to 4
// are cost per day, per task, per session and per model; w cycles the window
// of the last three (the per-day tab always shows the last two weeks).

// ChartRow is one bar: its label, value (the bar's length), the value as text,
// an optional muted note, and for a stacked bar the segments' values.
type ChartRow struct {
	Label, Text, Note string
	Value             float64
	Segs              []float64
}

// ChartData is one tab: its rows and, for a stacked tab, the names of the
// segments in order (the last is "Other").
type ChartData struct {
	Rows   []ChartRow
	Legend []string
	Note   string
}

// ChartsSource reads tab (0 to 3) over window.
type ChartsSource func(ctx context.Context, tab int, window time.Duration) (ChartData, error)

// ChartsClosedMsg is sent when the Charts view closes.
type ChartsClosedMsg struct{}

var (
	chartTabs    = []string{"per day", "per task", "per session", "per model"}
	chartWindows = []time.Duration{24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour}
)

// ChartsModel is the read-only Charts view.
type ChartsModel struct {
	src    ChartsSource
	tab    int
	window int // index into chartWindows
	data   ChartData
	gen    int
	err    error
	width  int
	height int
}

// NewCharts returns the Charts view over src, on the per-day tab.
func NewCharts(src ChartsSource) ChartsModel { return ChartsModel{src: src} }

type chartsLoadedMsg struct {
	gen  int
	data ChartData
	err  error
}

// Init reads the first tab.
func (m ChartsModel) Init() tea.Cmd { return m.load() }

func (m ChartsModel) load() tea.Cmd {
	src, gen, tab, win := m.src, m.gen, m.tab, chartWindows[m.window]
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()
		d, err := src(ctx, tab, win)
		return chartsLoadedMsg{gen: gen, data: d, err: err}
	}
}

// reload reads again, dropping any read in flight.
func (m ChartsModel) reload() (ChartsModel, tea.Cmd) {
	m.gen++
	return m, m.load()
}

// Update handles one message.
func (m ChartsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case chartsLoadedMsg:
		if msg.gen == m.gen {
			m.data, m.err = msg.data, msg.err
		}
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m ChartsModel) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k := msg.String(); k {
	case "ctrl+c":
		return m, tea.Quit
	case "q", "esc":
		return m, func() tea.Msg { return ChartsClosedMsg{} }
	case "1", "2", "3", "4":
		m.tab = int(k[0] - '1')
		return m.reload()
	case "w":
		m.window = (m.window + 1) % len(chartWindows)
		return m.reload()
	case "r":
		return m.reload()
	}
	return m, nil
}

// WithCharts returns m with the C key enabled in the popup: C shows the model
// open builds until it sends ChartsClosedMsg.
func (m Model) WithCharts(open func() tea.Model) Model {
	return m.withView("charts", func(string) tea.Model { return open() })
}

// openCharts shows the Charts view, or says it opens in the popup.
func (m Model) openCharts() (Model, tea.Cmd) {
	open := m.views["charts"]
	if open == nil {
		m.notice = "the charts open in the popup (curia ui)"
		return m, nil
	}
	return m.showChild(open(""))
}

func (ChartsClosedMsg) closedChild() {}

func init() {
	registerCommand(command{keys: []string{"C"}, help: "C charts", order: 165, run: Model.openCharts})
}
