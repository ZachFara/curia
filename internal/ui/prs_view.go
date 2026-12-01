package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/ZachFara/curia/internal/sanitize"
)

const (
	prsHelp     = "j/k scroll  f project  r refresh  q back"
	prsDoneShow = 5 // closed pull requests listed per repository
)

// View draws the pull requests, every line at most the window width and the whole at most its height.
// Every string is cleaned and bounded first.
func (m PRsModel) View() string {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	lines := m.lines()
	if m.height > 0 {
		room := m.height - 1
		m.at = min(m.at, max(len(lines)-room, 0))
		lines = lines[m.at:min(m.at+room, len(lines))]
		for len(lines) < room {
			lines = append(lines, "")
		}
	}
	lines = append(lines, prsHelp)
	clip := lipgloss.NewStyle().MaxWidth(w)
	for i, l := range lines {
		lines[i] = clip.Render(l)
	}
	return strings.Join(lines, "\n")
}

func (m PRsModel) lines() []string {
	head := "PULL REQUESTS"
	if m.project != "" {
		head += " " + sanitize.Line(m.project, 40)
	}
	switch {
	case m.err != nil:
		return []string{head, "read failed: " + sanitize.Line(m.err.Error(), 120)}
	case !m.loaded:
		return []string{head, "reading from GitHub…"}
	}
	out := []string{head}
	for _, r := range m.data.Repos {
		out = append(out, "", sanitize.Line(r.Name, 60))
		if r.Note != "" {
			out = append(out, "  "+sanitize.Line(r.Note, 120))
		}
		for _, p := range r.Open {
			out = append(out, prLine(p, true))
		}
		for _, p := range r.Done[:min(len(r.Done), prsDoneShow)] {
			out = append(out, prLine(p, false))
		}
		if len(r.Open)+len(r.Done) == 0 && r.Note == "" {
			out = append(out, "  no pull requests")
		}
	}
	if len(m.data.Waiting) > 0 {
		out = append(out, "", "Not in a pull request yet")
	}
	for _, p := range m.data.Waiting {
		out = append(out, strings.TrimRight(fmt.Sprintf("  %s %s  %s  tests %s  %s", sanitize.Line(p.Review, 12), sanitize.Line(p.Task, 12),
			sanitize.Line(p.Title, 60), sanitize.Line(p.Tests, 20), sanitize.Line(p.Cost, 20)), " "))
	}
	return out
}

// prLine is "  #12 checks running [~~~~++] 3m  title  review  $1.20", and for an open one the checks under it.
func prLine(p PRItem, open bool) string {
	s := fmt.Sprintf("  #%d %s", p.Number, sanitize.Line(p.State, 12))
	if open {
		s = fmt.Sprintf("  #%d %s [%s] %s", p.Number, sanitize.Line(p.Phase, 16), sanitize.Line(p.Bar, 20), sanitize.Line(p.Since, 10))
		if p.Checks != "" {
			s += " · " + sanitize.Line(p.Checks, 80)
		}
	}
	s += "  " + sanitize.Line(p.Title, 72)
	if p.Review != "" {
		s += "  " + sanitize.Line(p.Review, 24)
	}
	if p.Cost != "" {
		s += "  " + sanitize.Line(p.Cost, 20)
	}
	return s
}
