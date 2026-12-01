package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/ZachFara/curia/internal/sanitize"
)

const (
	todayHelp      = "j/k move  enter jump  d dismiss card  r refresh  y back"
	todayTextLimit = 300
)

// View draws the card and the sections, every line at most the window width
// and the whole at most its height. Every string is cleaned first.
func (m TodayModel) View() string {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	var lines []string
	if c := m.data.Card; c != nil {
		for _, l := range strings.Split(strings.TrimSpace(c.Text), "\n") {
			lines = append(lines, helpStyle.Render(sanitize.Line(l, todayTextLimit)))
		}
		lines = append(lines, "")
	}
	body, at := m.bodyLines()
	lines = append(lines, body...)
	at += len(lines) - len(body)
	if n := m.height - 1; n > 0 && len(lines) > n {
		first := max(min(at-n+1, len(lines)-n), 0)
		lines = lines[first : first+n]
	}
	for m.height > 0 && len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	lines = append(lines, helpStyle.Render(m.status()))
	clip := lipgloss.NewStyle().MaxWidth(w)
	for i, l := range lines {
		lines[i] = clip.Render(l)
	}
	return strings.Join(lines, "\n")
}

func (m TodayModel) status() string {
	switch {
	case m.notice != "":
		return sanitize.Line(m.notice, 120)
	case m.err != nil:
		return "read failed: " + sanitize.Line(m.err.Error(), 120)
	}
	return todayHelp
}

// bodyLines is the sections and the line index of the selected row.
func (m TodayModel) bodyLines() (lines []string, at int) {
	if m.loaded && len(m.rows) == 0 {
		return []string{"nothing running, nothing in progress"}, 0
	}
	last := ""
	for i, r := range m.rows {
		if r.section != last {
			lines = append(lines, fmt.Sprintf("%s %d", r.section, m.count(r.section)))
			last = r.section
		}
		mark := " "
		if i == m.cursor {
			mark, at = ">", len(lines)
		}
		lines = append(lines, fmt.Sprintf("%s %-10s %s", mark, sanitize.Line(r.label, 40), sanitize.Line(r.text, todayTextLimit)))
	}
	return lines, at
}

func (m TodayModel) count(section string) (n int) {
	for _, r := range m.rows {
		if r.section == section {
			n++
		}
	}
	return n
}
