package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func prsFixture(projects *[]string) PRsSource {
	return func(_ context.Context, project string) (PRsData, error) {
		*projects = append(*projects, project)
		d := PRsData{Projects: []string{"api", "web"}, Repos: []PRRepo{{
			Name: "api",
			Open: []PRItem{{Number: 12, Title: "Fix refresh \x1b[31m日本語日本語日本語日本語日本語日本語日本語日本語日本語日本語日本語", Phase: "checks running", Bar: "~~~~++", Since: "3m", Checks: "2 of 5 passed", Cost: "$1.20"}},
			Done: []PRItem{{Number: 9, Title: "Old one", State: "merged"}},
		}}, Waiting: []PRWaiting{{Task: "T-42", Title: "Not yet", Review: "R-3", Tests: "passed", Cost: "$0.50"}}}
		if project == "web" {
			d.Repos = []PRRepo{{Name: "web", Note: "Could not read pull requests from GitHub"}}
		}
		return d, nil
	}
}

func TestPRsViewRendersAndFilters(t *testing.T) {
	var asked []string
	m := NewPRs(prsFixture(&asked))
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 80, Height: 14})
	tm = timelinePump(tm, m.Init())
	out := tm.View()
	for _, want := range []string{"PULL REQUESTS", "#12 checks running [~~~~++] 3m", "2 of 5 passed", "#9 merged", "Not in a pull request yet", "R-3 T-42"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("escape not cleaned:\n%q", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if lipgloss.Width(l) > 80 {
			t.Errorf("line is %d columns: %q", lipgloss.Width(l), l)
		}
	}
	tm, c := timelineKey(tm, "f")
	tm = timelinePump(tm, c)
	if out = tm.View(); !strings.Contains(out, "PULL REQUESTS api") {
		t.Errorf("first project:\n%s", out)
	}
	tm, c = timelineKey(tm, "f")
	tm = timelinePump(tm, c)
	if out = tm.View(); !strings.Contains(out, "PULL REQUESTS web") || !strings.Contains(out, "Could not read") {
		t.Errorf("second project:\n%s", out)
	}
	if want := []string{"", "api", "web"}; strings.Join(asked, ",") != strings.Join(want, ",") {
		t.Errorf("projects asked = %q, want %q", asked, want)
	}
	if _, c = tm.Update(tea.KeyMsg{Type: tea.KeyEsc}); c == nil || c() != (PRsClosedMsg{}) {
		t.Errorf("esc did not close")
	}
}
