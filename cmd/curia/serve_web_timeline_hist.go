package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// The stacked histogram (owner, 2026-12-01): per slot of the window, what the whole
// stack was doing, stacked by the view's buckets in the pie's order. A bar's height is
// the average number of agents in each state during the slot, so a bar of 3 means three
// agents' worth of time. Every lane counts, sub-agents included (unlike the pie, where a
// sub-agent's time sits inside its session's), and only time spent in a state: the gaps
// the lanes draw as idle are left out, so a quiet slot is a short bar, not a full one.
// The view's hidden states and the rows unticked in the pie are left out too.

const (
	tlHistN     = 48  // slots in the window
	tlHistPlot  = 120 // plot height in px
	tlHistTop   = 10  // room above the tallest bar
	tlHistFailH = 12  // the failure row under the baseline
)

type tlHistSeg struct {
	Bucket string
	Y, H   int
}

type tlHistBar struct {
	X, W  int
	Segs  []tlHistSeg
	Title string
}

type tlHistGrid struct {
	Y     int
	Label string
}

// tlHistFail is the failure mark under one slot: the failed or interrupted calls in it.
type tlHistFail struct {
	X, Y, N int
	Title   string
}

type tlHist struct {
	Bars   []tlHistBar
	Fails  []tlHistFail // a row of marks under the baseline; the bars do not change
	TickY  int          // where the time labels sit, under the failure row
	Grid   []tlHistGrid
	BaseY  int    // the baseline; the time ticks sit under it
	Height int    // the SVG height
	Step   string // the slot length, e.g. "7.5 min"
}

// tlHistOf slots the time of the top-level lanes into tlHistN bars; order is the
// bucket order bottom up (the pie's), labels the bucket names for the tooltips.
func tlHistOf(lanes []*servewebLane, t tlView, order []string, labels map[string]string, since time.Time, span time.Duration) tlHist {
	step := span / tlHistN
	acc := make([]map[string]time.Duration, tlHistN)
	for _, l := range lanes {
		tlHistLane(acc, l, t, since, step)
	}
	peak := 0.0
	for _, m := range acc {
		var sum time.Duration
		for _, d := range m {
			sum += d
		}
		peak = max(peak, float64(sum)/float64(step))
	}
	if peak == 0 {
		return tlHist{}
	}
	top := math.Ceil(peak)
	h := tlHist{BaseY: tlHistTop + tlHistPlot, Height: tlHistTop + tlHistPlot + tlHistFailH + tlAxisH, Step: tlHistStep(step)}
	h.TickY = h.BaseY + tlHistFailH
	h.Fails = tlHistFails(lanes, since, step, span, h.BaseY+3)
	every := math.Ceil(top / 5) // a line per agent, at most five lines
	for v := top; v > 0; v -= every {
		h.Grid = append(h.Grid, tlHistGrid{Y: h.BaseY - int(v/top*tlHistPlot), Label: tlHistAgents(v)})
	}
	for i, m := range acc {
		from := since.Add(time.Duration(i) * step)
		x0, x1 := tlX(from, since, span), tlX(from.Add(step), since, span)
		b := tlHistBar{X: x0, W: max(1, x1-x0-2)} // a 2px gap between bars
		sum, parts := tlHistStack(&b, m, order, labels, float64(step), top, h.BaseY)
		b.Title = fmt.Sprintf("%s–%s · %s", from.Local().Format("15:04"), from.Add(step).Local().Format("15:04"), tlHistAgents(sum))
		if len(parts) > 0 {
			b.Title += ": " + strings.Join(parts, ", ")
		}
		h.Bars = append(h.Bars, b)
	}
	return h
}

// tlHistStack stacks one slot's buckets bottom up in order; it returns the slot's agents and the tooltip parts.
func tlHistStack(b *tlHistBar, m map[string]time.Duration, order []string, labels map[string]string, step, top float64, baseY int) (float64, []string) {
	y := baseY
	var parts []string
	var sum float64
	for _, id := range order {
		v := float64(m[id]) / step
		if v <= 0 {
			continue
		}
		sum += v
		if px := int(math.Round(v / top * tlHistPlot)); px >= 1 {
			b.Segs = append(b.Segs, tlHistSeg{Bucket: id, Y: y - px, H: max(1, px-1)}) // a 1px gap between segments
			y -= px
		}
		parts = append(parts, fmt.Sprintf("%s %.1f", labels[id], v))
	}
	return sum, parts
}

// tlHistFails counts the failed or interrupted calls of every lane per slot: one mark per slot that has any.
func tlHistFails(lanes []*servewebLane, since time.Time, step, span time.Duration, y int) []tlHistFail {
	var n [tlHistN]int
	for _, l := range lanes {
		for _, at := range l.fails {
			if i := int(at.Sub(since) / step); !at.Before(since) && i < tlHistN {
				n[i]++
			}
		}
	}
	var out []tlHistFail
	for i, c := range n {
		if c == 0 {
			continue
		}
		from := since.Add(time.Duration(i) * step)
		x0, x1 := tlX(from, since, span), tlX(from.Add(step), since, span)
		what := "1 failed or interrupted call"
		if c > 1 {
			what = fmt.Sprintf("%d failed or interrupted calls", c)
		}
		out = append(out, tlHistFail{X: (x0+x1)/2 - 4, Y: y, N: c, Title: fmt.Sprintf("%s–%s · %s", from.Local().Format("15:04"), from.Add(step).Local().Format("15:04"), what)})
	}
	return out
}

// tlHistLane adds one lane's spans to the slots (not the idle gaps between them).
func tlHistLane(acc []map[string]time.Duration, l *servewebLane, t tlView, since time.Time, step time.Duration) {
	add := func(a, b time.Time, kind string) {
		id, shown := t.bucket(kind)
		if !shown || t.Res.PieOff[kind] {
			return
		}
		end := since.Add(step * tlHistN)
		a, b = maxTime(a, since), minTime(b, end)
		for i := int(a.Sub(since) / step); i < tlHistN && a.Before(b); i++ {
			slotEnd := minTime(since.Add(time.Duration(i+1)*step), b)
			if acc[i] == nil {
				acc[i] = map[string]time.Duration{}
			}
			acc[i][id] += slotEnd.Sub(a)
			a = slotEnd
		}
	}
	for _, s := range l.spans {
		add(s.Start, s.End, tlFine(tlClass(s), s))
	}
}

func tlHistStep(d time.Duration) string {
	if d < time.Hour {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", d.Minutes()), ".0") + " min"
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", d.Hours()), ".0") + " h"
}

func tlHistAgents(v float64) string {
	s := strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0")
	if s == "1" {
		return "1 agent"
	}
	return s + " agents"
}
