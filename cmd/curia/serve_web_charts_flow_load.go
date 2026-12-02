package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// The agents-at-once chart: sessions working per minute, with the CPU and
// memory of the agents' processes under it. Resource samples are kept 24
// hours, so the chart never reaches back further.
const (
	flowLoadX0 = 70
	flowLoadW  = 930
	flowLoadH  = 60
)

type flowLoad struct {
	Agents, CPU, Mem string // closed SVG paths
	Hovers           []flowHover
	Ticks            []flowTick
	H, AxisY         int
	Tops             [3]string // the scale of each panel
	Finding          string
	Empty            bool
}

type flowHover struct {
	X, W        int
	Title, Href string
}

// flowWorking says whether a class is the agent at work (not waiting).
func flowWorking(class string) bool {
	switch class {
	case usage.ClassWaitingMe, usage.ClassIdle, usage.ClassWaitingTask, usage.ClassCI, usage.ClassLooping:
		return false
	}
	return true
}

func flowLoadOf(f chartFilter, byID map[string]model.Session, items []activityItem, samples []store.ResourceSample) flowLoad {
	span := min(f.Window, 24*time.Hour)
	since, mins := f.Now.Add(-span), int(span/time.Minute)
	minute := func(t time.Time) int { return min(max(int(t.Sub(since)/time.Minute), 0), mins-1) }
	agents := make([]float64, mins)
	mark := func(spans []usage.Span) {
		seen := make([]bool, mins)
		for _, sp := range spans {
			if flowWorking(sp.Class) && sp.End.After(since) {
				for i := minute(sp.Start); i <= minute(sp.End); i++ {
					seen[i] = true
				}
			}
		}
		for i, ok := range seen {
			if ok {
				agents[i]++
			}
		}
	}
	for _, it := range items {
		mark(it.t.Spans)
		for _, sub := range it.agents { // each sub-agent counts as an agent
			mark(sub.Spans)
		}
	}
	cpu, mem := flowResourceMinutes(f, byID, samples, since, mins, minute)
	return flowLoadDraw(f, since, agents, cpu, mem)
}

// flowResourceMinutes sums, per minute, each wanted session's average CPU
// percent and memory in MiB.
func flowResourceMinutes(f chartFilter, byID map[string]model.Session, samples []store.ResourceSample, since time.Time, mins int, minute func(time.Time) int) (cpu, mem []float64) {
	type acc struct{ cpu, mem, n float64 }
	type key struct {
		sid string
		i   int
	}
	by := map[key]*acc{}
	for _, s := range samples {
		if ses, ok := byID[s.SessionID]; !ok || !f.sessionWanted(ses) || s.At.Before(since) {
			continue
		}
		k := key{s.SessionID, minute(s.At)}
		if by[k] == nil {
			by[k] = &acc{}
		}
		a := by[k]
		a.cpu, a.mem, a.n = a.cpu+s.CPU, a.mem+float64(s.RSSMB), a.n+1
	}
	cpu, mem = make([]float64, mins), make([]float64, mins)
	for k, a := range by {
		cpu[k.i] += a.cpu / a.n
		mem[k.i] += a.mem / a.n
	}
	return cpu, mem
}

// flowLoadDraw groups the minutes into at most 120 columns (each its peak) and draws the three panels.
func flowLoadDraw(f chartFilter, since time.Time, agents, cpu, mem []float64) flowLoad {
	mins := len(agents)
	chunk := (mins + 119) / 120
	cols := (mins + chunk - 1) / chunk
	peak := func(v []float64) (out []float64, top float64, at int) {
		out = make([]float64, cols)
		for i, x := range v {
			out[i/chunk] = max(out[i/chunk], x)
			if x > top {
				top, at = x, i
			}
		}
		return out, top, at
	}
	pa, ta, ata := peak(agents)
	pc, tc, atc := peak(cpu)
	pm, tm, _ := peak(mem)
	out := flowLoad{H: 260, AxisY: 250, Empty: ta == 0 && tc == 0}
	if out.Empty {
		return out
	}
	out.Agents = flowStepPath(pa, max(ta, 1), 10)
	out.CPU = flowStepPath(pc, max(tc, 100), 90)
	out.Mem = flowStepPath(pm, max(tm, 1), 170)
	out.Tops = [3]string{fmt.Sprint(int(max(ta, 1))), fmt.Sprintf("%d%%", int(max(tc, 100))), fmt.Sprintf("%.1f GB", max(tm, 1)/1024)}
	link := "/timeline?since=24h"
	if f.Window <= time.Hour {
		link = "/timeline?since=1h"
	}
	for i := range cols {
		t := since.Add(time.Duration(i*chunk) * time.Minute).In(f.Now.Location())
		out.Hovers = append(out.Hovers, flowHover{
			X: flowLoadX0 + i*flowLoadW/cols, W: max(flowLoadW/cols, 1), Href: link,
			Title: fmt.Sprintf("%s: up to %d agents working, CPU up to %d%%, memory up to %.1f GB", t.Format("15:04"), int(pa[i]), int(pc[i]), pm[i]/1024),
		})
	}
	for i := range 5 {
		out.Ticks = append(out.Ticks, flowTick{X: flowLoadX0 + i*flowLoadW/4, Label: since.Add(f.Now.Sub(since) * time.Duration(i) / 4).In(f.Now.Location()).Format("15:04")})
	}
	out.Finding = fmt.Sprintf("Up to %d agents worked at once (%s)", int(ta), since.Add(time.Duration(ata)*time.Minute).In(f.Now.Location()).Format("15:04"))
	if tc > 0 {
		out.Finding += fmt.Sprintf("; CPU peaked at %d%% of one core (%s) and memory at %.1f GB", int(tc), since.Add(time.Duration(atc)*time.Minute).In(f.Now.Location()).Format("15:04"), tm/1024)
	}
	out.Finding += "."
	return out
}

// flowStepPath is a step line over vals scaled to top, closed down to the baseline of a panel at y0.
func flowStepPath(vals []float64, top float64, y0 int) string {
	var b strings.Builder
	base := y0 + flowLoadH
	for i, v := range vals {
		xs, xe := flowLoadX0+i*flowLoadW/len(vals), flowLoadX0+(i+1)*flowLoadW/len(vals)
		y := base - int(v/top*flowLoadH+0.5)
		if i == 0 {
			fmt.Fprintf(&b, "M%d %d", xs, base)
		}
		fmt.Fprintf(&b, "V%dH%d", y, xe)
	}
	fmt.Fprintf(&b, "V%dZ", base)
	return b.String()
}
