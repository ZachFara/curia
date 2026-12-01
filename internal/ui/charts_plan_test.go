package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type chartsFake struct {
	tabs []int
	wins []time.Duration
}

func (f *chartsFake) src(_ context.Context, tab int, win time.Duration) (ChartData, error) {
	f.tabs, f.wins = append(f.tabs, tab), append(f.wins, win)
	if tab == 0 {
		return ChartData{
			Rows:   []ChartRow{{Label: "Nov 30", Text: "$4.00", Value: 4, Segs: []float64{3, 0.5, 0.5}}, {Label: "Nov 29", Text: "$1.00", Value: 1, Segs: []float64{1, 0, 0}}},
			Legend: []string{"T-1", "T-2", "Other"},
		}, nil
	}
	return ChartData{Rows: []ChartRow{{Label: "Opus 5.5\x1b[31m", Text: "$9.00", Value: 9, Note: "1.2k in sub-agents"}}}, nil
}

func chartsOpen(f *chartsFake) tea.Model {
	m := NewCharts(f.src)
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	return timelinePump(tm, m.Init())
}

func TestChartsPerDayStacksAndFits(t *testing.T) {
	out := chartsOpen(&chartsFake{}).View()
	for _, want := range []string{"[1 per day]", "Nov 30", "$4.00", "█", "▓", "▒", "▒ Other"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	lines := strings.Split(out, "\n")
	if len(lines) > 12 {
		t.Errorf("%d lines", len(lines))
	}
	for _, l := range lines {
		if lipgloss.Width(l) > 60 {
			t.Errorf("line is %d columns: %q", lipgloss.Width(l), l)
		}
	}
}

func TestChartsKeysSwitchTabAndWindow(t *testing.T) {
	f := &chartsFake{}
	m := chartsOpen(f)
	m, cmd := timelineKey(m, "4")
	m = timelinePump(m, cmd)
	m, cmd = timelineKey(m, "w")
	m = timelinePump(m, cmd)
	out := m.View()
	if strings.Contains(out, "\x1b") || !strings.Contains(out, "[4 per model]") || !strings.Contains(out, "last 7d") || !strings.Contains(out, "1.2k in sub-agents") {
		t.Errorf("model tab:\n%s", out)
	}
	if last := len(f.tabs) - 1; f.tabs[last] != 3 || f.wins[last] != 7*24*time.Hour {
		t.Errorf("source asked tab %v window %v", f.tabs, f.wins)
	}
	if _, cmd = timelineKey(m, "q"); cmd == nil {
		t.Fatal("q gave no command")
	}
	if _, ok := cmd().(ChartsClosedMsg); !ok {
		t.Errorf("q did not close the view")
	}
}

type planFake struct {
	started []PlanForm
	fail    error
}

func (f *planFake) List(context.Context) ([]string, []PlanRow, error) {
	return []string{"/r/app"}, []PlanRow{{Name: "Shop", Repo: "/r/app", Session: "s1"}, {Name: "Old", Repo: "/r/old"}}, nil
}

func (f *planFake) Start(_ context.Context, p PlanForm) (string, error) {
	f.started = append(f.started, p)
	return "M-1 started an agent", f.fail
}

func planType(m tea.Model, s string) tea.Model {
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
	return m
}

func planOpen(f *planFake) tea.Model {
	m := NewPlan(f)
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 70, Height: 12})
	return timelinePump(tm, m.Init())
}

func TestPlanListsPlans(t *testing.T) {
	out := planOpen(&planFake{}).View()
	if !strings.Contains(out, "Shop") || !strings.Contains(out, "running") || !strings.Contains(out, "ended") {
		t.Errorf("list:\n%s", out)
	}
}

func TestPlanFormStartsWithCtrlS(t *testing.T) {
	f := &planFake{}
	m, _ := timelineKey(planOpen(f), "n")
	m = planType(m, "Blog")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}) // folder, prefilled with the first repo
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = planType(m, "A blog.")
	if out := m.View(); !strings.Contains(out, "NEW PLAN") || !strings.Contains(out, "/r/app") {
		t.Errorf("form:\n%s", out)
	}
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // Enter only moves on: a paste cannot start a plan
	if cmd != nil || len(f.started) != 0 {
		t.Fatal("Enter started the plan")
	}
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = timelinePump(m, cmd)
	if len(f.started) != 1 || f.started[0] != (PlanForm{Name: "Blog", Folder: "/r/app", Idea: "A blog."}) {
		t.Fatalf("started %+v", f.started)
	}
	if out := m.View(); !strings.Contains(out, "M-1 started an agent") || strings.Contains(out, "NEW PLAN") {
		t.Errorf("after start:\n%s", out)
	}
}

func TestPlanFailedStartKeepsTheForm(t *testing.T) {
	f := &planFake{fail: errors.New("the folder is not an existing git repository")}
	m, _ := timelineKey(planOpen(f), "n")
	m = planType(m, "Blog")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = timelinePump(m, cmd)
	if out := m.View(); !strings.Contains(out, "not started: the folder is not") || !strings.Contains(out, "Blog") {
		t.Errorf("failed start:\n%s", out)
	}
}
