package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type stubView struct{}

func (stubView) Init() tea.Cmd                         { return nil }
func (s stubView) Update(tea.Msg) (tea.Model, tea.Cmd) { return s, nil }
func (stubView) View() string                          { return "" }

// Each view of the tmux parity set opens by its key and is named in the help line.
func TestDashboardOpensEachParityView(t *testing.T) {
	open := func() tea.Model { return stubView{} }
	for k, with := range map[string]func(Model) Model{
		"y": func(m Model) Model { return m.WithToday(open) },
		"C": func(m Model) Model { return m.WithCharts(open) },
		"N": func(m Model) Model { return m.WithPlan(open) },
		"p": func(m Model) Model { return m.WithPRs(open) },
		"K": func(m Model) Model { return m.WithSkills(open) },
		"m": func(m Model) Model { return m.WithHeld(open) },
	} {
		m0, _, _ := newTest(t, ModePopup, threeSessions()...)
		tm, _ := with(detailAsModel(t, m0)).Update(key(k))
		if detailAsModel(t, tm).child == nil {
			t.Errorf("%s did not open its view", k)
		}
	}
	help := Model{mode: ModePopup}.helpText()
	for _, w := range []string{"y today", "C charts", "N plan", "p PRs", "K skills", "m held"} {
		if !strings.Contains(help, w) {
			t.Errorf("help line lacks %q", w)
		}
	}
}

// The help line is derived from the registered commands, so no key can be
// left out of it (T, S, L, P and n were).
func TestHelpLineListsEveryRegisteredKey(t *testing.T) {
	help := Model{mode: ModePopup}.helpText()
	for _, c := range commands {
		if c.help != "" && !strings.Contains(help, "  "+c.help) {
			t.Errorf("help line %q lacks %q", help, c.help)
		}
	}
	for _, want := range []string{"T timeline", "S settings", "L log", "P pause", "n spawn"} {
		if !strings.Contains(help, want) {
			t.Errorf("help line %q lacks %q", help, want)
		}
	}
}
