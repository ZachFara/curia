package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

const skillsHelp = "j/k move  enter choose  space tick  esc back  q close"

// View draws the step: the skills, the live sessions with their ticks, the
// confirmation or the result. Every string is cleaned and bounded, every line
// at most the window width.
func (m SkillsModel) View() string {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	head := "RUN A SKILL"
	if m.chosen != "" && m.step != skillsPick {
		head += ": /" + cleanLine(m.chosen, 60)
	}
	if m.readOnly != "" {
		head += " (read-only: " + cleanLine(m.readOnly, 80) + ")"
	}
	out := []string{head}
	if m.err != nil {
		out = append(out, "read failed: "+cleanLine(m.err.Error(), 120))
	}
	out = append(out, m.body()...)
	for m.height > 0 && len(out) < m.height-1 {
		out = append(out, "")
	}
	out = append(out, m.status())
	clip := lipgloss.NewStyle().MaxWidth(w)
	for i, l := range out {
		out[i] = clip.Render(l)
	}
	return strings.Join(out, "\n")
}

func (m SkillsModel) body() []string {
	var lines []string
	switch m.step {
	case skillsPick:
		for i, s := range m.skills {
			lines = append(lines, fmt.Sprintf("%s%s  %s  %s", cursorMark(i == m.cursor), cleanLine(s.Name, 40), cleanLine(s.Source, 30), cleanLine(s.Desc, 80)))
		}
		if len(m.skills) == 0 {
			lines = append(lines, "no skills found")
		}
	case skillsTargets, skillsAsk, skillsBusy:
		for i, t := range m.targets {
			box := "[ ]"
			if m.picked[t.ID] {
				box = "[x]"
			}
			lines = append(lines, fmt.Sprintf("%s%s %s  %s  %s", cursorMark(i == m.cursor), box, cleanLine(t.ID, 12), cleanLine(t.Label, 50), cleanLine(t.State, 20)))
		}
		if len(m.targets) == 0 {
			lines = append(lines, "no live sessions")
		}
	case skillsDone:
		for _, l := range m.result {
			lines = append(lines, cleanLine(l, 160))
		}
	}
	if room := m.height - 3; room > 0 && len(lines) > room { // the head, a possible error line, the status
		top := min(max(m.cursor-room/2, 0), len(lines)-room)
		lines = lines[top : top+room]
	}
	return lines
}

func cursorMark(on bool) string {
	if on {
		return "> "
	}
	return "  "
}

func (m SkillsModel) status() string {
	switch {
	case m.step == skillsAsk:
		return fmt.Sprintf("y types /%s into %d sessions, any key cancels. %s", cleanLine(m.chosen, 40), len(m.picked), cleanLine(m.notice, 60))
	case m.step == skillsBusy:
		return "typing..."
	case m.step == skillsDone:
		return "enter back  q close"
	case m.notice != "":
		return cleanLine(m.notice, 200)
	}
	return skillsHelp
}
