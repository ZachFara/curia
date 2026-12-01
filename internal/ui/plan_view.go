package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/ZachFara/curia/internal/sanitize"
)

const (
	planHelp     = "j/k move  n new plan  r refresh  q back"
	planFormHelp = "Tab next field  ctrl+s start  Esc cancel"
)

// View draws the plans or the form, every line at most the window width and
// the whole at most its height. Every stored string is cleaned first.
func (m PlanModel) View() string {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	lines, status := m.listLines(), planHelp
	if m.form {
		lines, status = m.formLines(), planFormHelp
	}
	if m.note != "" {
		lines = append(lines, "", sanitize.Line(m.note, 200))
	}
	for m.height > 0 && len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	if m.height > 0 && len(lines) > m.height-1 {
		lines = lines[:m.height-1]
	}
	lines = append(lines, status)
	clip := lipgloss.NewStyle().MaxWidth(w)
	for i, l := range lines {
		lines[i] = clip.Render(l)
	}
	return strings.Join(lines, "\n")
}

func (m PlanModel) listLines() []string {
	lines := []string{"PLAN"}
	switch {
	case m.err != nil:
		lines = append(lines, "read failed: "+sanitize.Line(m.err.Error(), 120))
	case len(m.plans) == 0:
		lines = append(lines, "no plans started")
	}
	for i, p := range m.plans {
		mark, live := " ", "ended"
		if i == m.sel {
			mark = ">"
		}
		if p.Session != "" {
			live = "running"
		}
		lines = append(lines, fmt.Sprintf("%s%-24s %-8s %s", mark, sanitize.Line(p.Name, 24), live, sanitize.Line(p.Repo, 120)))
	}
	return lines
}

func (m PlanModel) formLines() []string {
	lines := []string{"NEW PLAN"}
	for i, f := range planFields {
		mark, cur := " ", ""
		if i == m.field {
			mark, cur = ">", "_"
		}
		lines = append(lines, fmt.Sprintf("%s%-22s %s%s", mark, f, sanitize.Line(m.vals[i], 600), cur))
	}
	if len(m.repos) > 0 {
		lines = append(lines, "", "folders: "+sanitize.Line(strings.Join(m.repos, "  "), 300))
	}
	return lines
}
