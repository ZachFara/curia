package ui

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"

	"github.com/ZachFara/curia/internal/sanitize"
)

const chartsHelp = "1-4 chart  w window  r refresh  q back"

// chartSegs are the fills of a stacked bar's segments, in legend order; the
// last is "Other".
var chartSegs = []string{"█", "▓", "▒", "░", "▚", "·"}

// View draws the tabs, the bars and the legend, every line at most the window
// width and the whole at most its height. Every stored string is cleaned first.
func (m ChartsModel) View() string {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	tabs := make([]string, len(chartTabs))
	for i, t := range chartTabs {
		tabs[i] = fmt.Sprintf("%d %s", i+1, t)
		if i == m.tab {
			tabs[i] = "[" + tabs[i] + "]"
		}
	}
	lines := []string{"CHARTS  " + strings.Join(tabs, "  ")}
	if m.tab > 0 {
		lines = append(lines, "last "+chartWindowName(m.window))
	}
	if m.data.Note != "" {
		lines = append(lines, sanitize.Line(m.data.Note, 200))
	}
	switch {
	case m.err != nil:
		lines = append(lines, "read failed: "+sanitize.Line(m.err.Error(), 120))
	case len(m.data.Rows) == 0:
		lines = append(lines, "no cost in this window")
	}
	lines = append(lines, chartBars(m.data.Rows, w)...)
	if len(m.data.Legend) > 0 {
		lines = append(lines, "")
		for i, n := range m.data.Legend {
			lines = append(lines, chartSegs[min(i, len(chartSegs)-1)]+" "+sanitize.Line(n, 60))
		}
	}
	for m.height > 0 && len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	if m.height > 0 && len(lines) > m.height-1 {
		lines = lines[:m.height-1]
	}
	lines = append(lines, chartsHelp)
	clip := lipgloss.NewStyle().MaxWidth(w)
	for i, l := range lines {
		lines[i] = clip.Render(l)
	}
	return strings.Join(lines, "\n")
}

func chartWindowName(i int) string {
	if d := chartWindows[i]; d >= 48*time.Hour {
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return fmt.Sprintf("%dh", int(chartWindows[i].Hours()))
}

// chartBars is one line per row: padded label, a bar scaled so the largest
// row fills the room left in width (a positive value gets one cell), the value
// and the note. A row with segments is drawn as its stack.
func chartBars(rows []ChartRow, width int) []string {
	lw, vw, nw, top := 0, 0, 0, 0.0
	labels, texts := make([]string, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		labels[i], texts[i] = sanitize.Line(r.Label, 30), sanitize.Line(r.Text, 20)
		lw, vw, top = max(lw, utf8.RuneCountInString(labels[i])), max(vw, utf8.RuneCountInString(texts[i])), max(top, r.Value)
		if r.Note != "" {
			nw = max(nw, utf8.RuneCountInString(sanitize.Line(r.Note, 60))+2)
		}
	}
	room := max(width-lw-vw-nw-2, 1)
	out := make([]string, len(rows))
	for i, r := range rows {
		bar := chartBar(r, top, room)
		out[i] = labels[i] + strings.Repeat(" ", lw-utf8.RuneCountInString(labels[i])) + " " + bar +
			strings.Repeat(" ", room-utf8.RuneCountInString(bar)) + " " + texts[i]
		if r.Note != "" {
			out[i] += "  " + sanitize.Line(r.Note, 60)
		}
	}
	return out
}

func chartBar(r ChartRow, top float64, room int) string {
	if top <= 0 || r.Value <= 0 {
		return ""
	}
	n := max(int(math.Round(r.Value/top*float64(room))), 1)
	if len(r.Segs) == 0 {
		return strings.Repeat("█", n)
	}
	var b strings.Builder
	cum, done := 0.0, 0
	for i, v := range r.Segs {
		cum += v
		to := min(int(math.Round(cum/r.Value*float64(n))), n)
		b.WriteString(strings.Repeat(chartSegs[min(i, len(chartSegs)-1)], max(to-done, 0)))
		done = max(done, to)
	}
	return b.String()
}
