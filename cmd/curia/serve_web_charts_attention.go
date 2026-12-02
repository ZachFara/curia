package main

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// The attention tab of /charts: where the owner was the bottleneck, over time.
// Agents waiting right now are the Inbox's; this tab is history.

func init() {
	registerChartTab(chartTab{Key: "attention", Title: "Attention", Order: 10, Tmpl: "tab-attention", Build: attentionBuild})
}

// Hook events are kept 7 days, so the hour-by-hour figures come from them for
// the last attentionLiveDays local days and from day rollups before that.
const (
	attentionLiveDays = 7
	attentionMaxDots  = 1500
	attentionMedianN  = 15
	attentionMinWait  = 5 * time.Second // shorter turn-end waits are noise, not an ask
)

// attentionInput is everything the tab reads, already fetched.
type attentionInput struct {
	F        chartFilter
	Items    []activityItem // live sessions, filtered
	Rollups  []store.DayRollup
	Sessions map[string]model.Session
	Decs     []model.Decision
	Perms    []store.AppPermWait
	Evs      map[string][]usage.ActivityEvent // by session, for the owner's interrupts
}

type attentionView struct {
	Heat   attentionHeat
	Resp   attentionResp
	Interr []attentionBar
	Span   string
}

type attentionHeat struct {
	Hours   []string
	Rows    []attentionRow
	Finding string
}

type attentionRow struct {
	Label, Total, Title, Href string
	Cells                     []attentionCell
	Coarse                    bool // an old day: only its total is kept
}

type attentionCell struct {
	Level       int // 0 none, 1-4 by share of the busiest cell
	Title, Href string
}

type attentionBar struct {
	Label, Title, Value, Href string
	Width                     float64
}

type attentionDot struct {
	X, Y                float64
	Kind, Title, Href   string
	Dur                 time.Duration
	At                  time.Time
	What, Asked, Answer string
}

type attentionResp struct {
	W, H, L, T, R, B float64
	RX, LY           float64 // the plot's right edge and the x labels' baseline
	Dots             []attentionDot
	Median           string // polyline points
	YTicks, XTicks   []attentionTick
	Kinds            []attentionKind
	Finding          string
}

type attentionTick struct {
	Pos   float64
	Label string
}

type attentionKind struct{ Key, Label, Def string }

var attentionKinds = []attentionKind{
	{"decision", "Decision", "A blocking decision ticket: asked until answered"},
	{"app", "App permission", "A permission prompt in an app session: asked until answered"},
	{"terminal", "Terminal prompt", "A permission prompt in a terminal session, until the next event"},
	{"review", "Review", "A finished piece of work waiting for your review"},
}

func attentionBuild(ctx context.Context, w *serveWeb, f chartFilter) (any, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	liveFrom := attentionLiveFrom(f)
	since := f.Since
	if since.Before(liveFrom) {
		since = liveFrom
	}
	items, err := activityItems(ctx, w.Store, f.Now, since, activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes, activityOpts{})
	if err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(it activityItem) bool { return !f.sessionWanted(it.s) })
	in := attentionInput{F: f, Items: items, Sessions: map[string]model.Session{}}
	sessions, err := w.Store.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	for _, s := range sessions {
		in.Sessions[s.ID] = s
	}
	if f.Since.Before(liveFrom) {
		if in.Rollups, err = w.Store.Rollups(ctx, f.Since, liveFrom); err != nil {
			return nil, err
		}
	}
	if in.Decs, err = w.Store.ListDecisions(ctx, store.DecisionFilter{}); err != nil {
		return nil, err
	}
	if in.Perms, err = w.Store.AppPermWaits(ctx, f.Since); err != nil {
		return nil, err
	}
	if in.Evs, err = w.Store.ActivityEvents(ctx, since, ""); err != nil {
		return nil, err
	}
	return attentionData(in), nil
}

// attentionLiveFrom is the local midnight from which hook events still exist.
func attentionLiveFrom(f chartFilter) time.Time {
	n := f.Now.AddDate(0, 0, -(attentionLiveDays - 1))
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, f.Now.Location())
}

// attentionData turns the fetched rows into the three charts.
func attentionData(in attentionInput) attentionView {
	in.Rollups = slices.DeleteFunc(slices.Clone(in.Rollups), func(r store.DayRollup) bool {
		f := in.F
		return (f.Project != "" && r.Repo != f.Project) || (f.Model != "" && r.Model != f.Model) || (f.Kind != "" && r.Kind != f.Kind)
	})
	return attentionView{Heat: attentionHeatmap(in), Resp: attentionResponse(in), Interr: attentionInterrupts(in), Span: in.F.Span()}
}

// ---- 1. Waiting on you: hour of day by day ----

type heatCell struct {
	secs float64
	by   map[string]float64 // session label -> seconds
}

const attentionDayKey = "2006-01-02"

// attentionLiveCells is the waiting seconds per local day and hour, from hook events.
func attentionLiveCells(in attentionInput) map[string]*[24]heatCell {
	live := map[string]*[24]heatCell{}
	for _, it := range in.Items {
		name := sessionLabel(it.s)
		for _, wt := range usage.OwnerWaits(it.t) {
			if wt.Kind == usage.WaitIdle { // a finished turn blocks nobody: Friction counts the same waits (MIT-634)
				continue
			}
			attentionSplitHours(wt, in.F.Since, in.F.Now.Location(), func(day string, hour int, secs float64) {
				if live[day] == nil {
					live[day] = new([24]heatCell)
				}
				c := &live[day][hour]
				if c.by == nil {
					c.by = map[string]float64{}
				}
				c.secs += secs
				c.by[name] += secs
			})
		}
	}
	return live
}

func attentionHeatmap(in attentionInput) attentionHeat {
	live := attentionLiveCells(in)
	old := map[string]float64{}
	for _, r := range in.Rollups {
		old[r.Day.Format(attentionDayKey)] += float64(r.Seconds[usage.ClassWaitingMe])
	}
	var peak float64
	var hourSum [24]float64
	for _, row := range live {
		for h, c := range row {
			peak = max(peak, c.secs)
			hourSum[h] += c.secs
		}
	}
	h := attentionHeat{}
	for i := range 24 {
		h.Hours = append(h.Hours, fmt.Sprintf("%02d", i))
	}
	loc := in.F.Now.Location()
	first := time.Date(in.F.Since.Year(), in.F.Since.Month(), in.F.Since.Day(), 0, 0, 0, 0, loc)
	var busyDay string
	var busySecs float64
	for d := first; !d.After(in.F.Now); d = d.AddDate(0, 0, 1) {
		key := d.Format(attentionDayKey)
		row, total := live[key], old[key]
		if row != nil || !d.Before(attentionLiveFrom(in.F)) {
			total = 0
		}
		r := attentionDayRow(d, row, peak, in)
		if row != nil {
			for _, c := range row {
				total += c.secs
			}
		}
		r.Total = attentionMin(total)
		r.Title = fmt.Sprintf("%s: %s waiting on you in all", r.Label, r.Total)
		if r.Coarse {
			r.Title += " (the hour is not kept for days this old)"
		}
		if total > busySecs {
			busyDay, busySecs = r.Label, total
		}
		h.Rows = append(h.Rows, r)
	}
	h.Finding = attentionHeatFinding(hourSum, busyDay, busySecs)
	return h
}

// attentionDayRow is a day's 24 cells; a day older than the hook events has none (Coarse).
func attentionDayRow(d time.Time, row *[24]heatCell, peak float64, in attentionInput) attentionRow {
	r := attentionRow{Label: d.Format("Mon 2 Jan"), Href: attentionTimeline(in.F.Now.Sub(d), "")}
	if row == nil && d.Before(attentionLiveFrom(in.F)) {
		r.Coarse = true
		return r
	}
	if row == nil {
		row = new([24]heatCell)
	}
	for hr, c := range row {
		r.Cells = append(r.Cells, attentionHeatCell(c, peak, d, hr, in.F.Now))
	}
	return r
}

// attentionSplitHours calls add once per local clock hour the wait covers.
func attentionSplitHours(wt usage.Wait, since time.Time, loc *time.Location, add func(day string, hour int, secs float64)) {
	start := wt.Start
	if start.Before(since) {
		start = since
	}
	for start.Before(wt.End) {
		s := start.In(loc)
		next := time.Date(s.Year(), s.Month(), s.Day(), s.Hour()+1, 0, 0, 0, loc)
		end := wt.End
		if next.Before(end) {
			end = next
		}
		add(s.Format(attentionDayKey), s.Hour(), end.Sub(start).Seconds())
		start = end
	}
}

func attentionHeatCell(c heatCell, peak float64, day time.Time, hour int, now time.Time) attentionCell {
	at := time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, day.Location())
	cell := attentionCell{Href: attentionTimeline(now.Sub(at), "")}
	cell.Title = fmt.Sprintf("%s %02d:00: nothing waited on you", day.Format("Mon 2 Jan"), hour)
	if c.secs < 30 || peak == 0 {
		return cell
	}
	cell.Level = max(1, min(4, int(math.Ceil(4*c.secs/peak))))
	type kv struct {
		k string
		v float64
	}
	var top []kv
	for k, v := range c.by {
		top = append(top, kv{k, v})
	}
	slices.SortFunc(top, func(a, b kv) int { return cmp.Or(cmp.Compare(b.v, a.v), cmp.Compare(a.k, b.k)) })
	var parts []string
	for _, e := range top[:min(5, len(top))] {
		parts = append(parts, fmt.Sprintf("%s %s", e.k, attentionMin(e.v)))
	}
	cell.Title = fmt.Sprintf("%s %02d:00: %s of agent time waiting on you\n%s\nClick to see that period on the Audit page", day.Format("Mon 2 Jan"), hour, attentionMin(c.secs), strings.Join(parts, "\n"))
	return cell
}

// attentionTimeline links to the Audit page's smallest window reaching back age.
func attentionTimeline(age time.Duration, project string) string {
	label := "7d"
	for _, w := range tlWindows {
		if w.Span >= age {
			label = w.Label
			break
		}
	}
	q := url.Values{"since": {label}}
	if project != "" {
		q.Set("project", project)
	}
	return "/timeline?" + q.Encode()
}

func attentionMin(secs float64) string {
	m := int(math.Round(secs / 60))
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%dh %02dm", m/60, m%60)
}

func attentionHeatFinding(hourSum [24]float64, busyDay string, busySecs float64) string {
	best := 0
	for h, v := range hourSum {
		if v > hourSum[best] {
			best = h
		}
	}
	if hourSum[best] == 0 && busySecs == 0 {
		return ""
	}
	out := ""
	if hourSum[best] > 0 {
		out = fmt.Sprintf("You were the bottleneck most between %02d:00 and %02d:00 (%s of agent waiting). ", best, (best+1)%24, attentionMin(hourSum[best]))
	}
	return out + fmt.Sprintf("Busiest day: %s, %s.", busyDay, attentionMin(busySecs))
}

// ---- 2. Response time ----

type attentionAsk struct {
	At, End         time.Time
	Kind, What, Ref string // Ref is a decision id or a session id
}

// attentionDecisionWanted: an answered blocking ticket in the window that passes the filter (by its session, else by its repo).
func attentionDecisionWanted(in attentionInput, d model.Decision) bool {
	f := in.F
	if d.Mode != model.ModeBlocking || d.AnsweredAt.IsZero() || d.CreatedAt.Before(f.Since) {
		return false
	}
	if s, known := in.Sessions[d.SessionID]; known {
		return f.sessionWanted(s)
	}
	return f.Model == "" && f.Kind == "" && (f.Project == "" || d.Repo == f.Project)
}

func attentionAsks(in attentionInput) []attentionAsk {
	var out []attentionAsk
	f := in.F
	for _, d := range in.Decs {
		if attentionDecisionWanted(in, d) {
			out = append(out, attentionAsk{d.CreatedAt, d.AnsweredAt, "decision", d.ID + ": " + servewebText(d.Question, 80), d.ID})
		}
	}
	for _, p := range in.Perms {
		if s, known := in.Sessions[p.SessionID]; known && f.sessionWanted(s) && p.Status != "timeout" {
			out = append(out, attentionAsk{p.Asked, p.Answered, "app", "Allow " + servewebText(p.Tool, 40) + "? (" + p.Status + ")", p.SessionID})
		}
	}
	for _, it := range in.Items {
		out = append(out, attentionWaitAsks(it, f.Since)...)
	}
	slices.SortFunc(out, func(a, b attentionAsk) int { return a.At.Compare(b.At) })
	return out
}

// attentionWaitAsks are a session's terminal prompts, review waits and turn-end waits.
func attentionWaitAsks(it activityItem, since time.Time) []attentionAsk {
	var out []attentionAsk
	for _, wt := range usage.OwnerWaits(it.t) {
		kind := map[string]string{usage.WaitPermission: "terminal", usage.WaitReview: "review", usage.WaitIdle: "idle"}[wt.Kind]
		if kind == "" || wt.Start.Before(since) || (kind == "idle" && wt.End.Sub(wt.Start) < attentionMinWait) {
			continue // decisions come from the decisions table
		}
		out = append(out, attentionAsk{wt.Start, wt.End, kind, sessionLabel(it.s), it.s.ID})
	}
	return out
}

var attentionYTicks = []time.Duration{time.Second, 10 * time.Second, time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour}

func attentionDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%.1f h", d.Hours())
	}
	return fmt.Sprintf("%.1f days", d.Hours()/24)
}

func attentionMedian(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(ds))
	return s[len(s)/2]
}

func attentionTicks(f chartFilter, ymax time.Duration, x func(time.Time) float64, y func(time.Duration) float64) (ys, xs []attentionTick) {
	for _, t := range attentionYTicks {
		if t <= ymax {
			ys = append(ys, attentionTick{y(t), attentionDur(t)})
		}
	}
	layout := "15:04"
	if f.Window > 24*time.Hour {
		layout = "2 Jan"
	}
	for i := range 5 {
		t := f.Since.Add(f.Now.Sub(f.Since) * time.Duration(i) / 4)
		xs = append(xs, attentionTick{x(t), t.Local().Format(layout)})
	}
	return ys, xs
}

func attentionResponse(in attentionInput) attentionResp {
	r := attentionResp{W: 760, H: 260, L: 56, T: 10, R: 14, B: 30, Kinds: attentionKinds}
	r.RX, r.LY = r.W-r.R, r.H-8
	// Turn ends are most of the asks and hide the signal, so the dots are the real asks only (MIT-636).
	// A prompt answered in under attentionMinWait was auto-answered, not asked of the owner.
	asks := slices.DeleteFunc(attentionAsks(in), func(a attentionAsk) bool {
		return a.Kind == "idle" || a.End.Sub(a.At) < attentionMinWait
	})
	if len(asks) > attentionMaxDots {
		asks = asks[len(asks)-attentionMaxDots:]
	}
	top := time.Minute
	for _, a := range asks {
		top = max(top, a.End.Sub(a.At))
	}
	ymax := attentionYTicks[len(attentionYTicks)-1]
	for _, t := range attentionYTicks {
		if t >= top {
			ymax = t
			break
		}
	}
	plotW, plotH := r.W-r.L-r.R, r.H-r.T-r.B
	y := func(d time.Duration) float64 {
		d = max(d, time.Second)
		return r.T + (1-math.Log(float64(d)/float64(time.Second))/math.Log(float64(ymax)/float64(time.Second)))*plotH
	}
	x := func(t time.Time) float64 {
		return r.L + max(0, min(1, float64(t.Sub(in.F.Since))/float64(in.F.Now.Sub(in.F.Since))))*plotW
	}
	r.YTicks, r.XTicks = attentionTicks(in.F, ymax, x, y)
	var all []time.Duration
	var pts []string
	byKind := map[string][]time.Duration{}
	for _, a := range asks {
		d := a.End.Sub(a.At)
		all = append(all, d)
		byKind[a.Kind] = append(byKind[a.Kind], d)
		recent := all[max(0, len(all)-attentionMedianN):]
		pts = append(pts, fmt.Sprintf("%.1f,%.1f", x(a.At), y(attentionMedian(recent))))
		r.Dots = append(r.Dots, attentionDotOf(a, d, x(a.At), y(d)))
	}
	r.Median = strings.Join(pts, " ")
	r.Finding = attentionRespFinding(all, byKind)
	return r
}

func attentionDotOf(a attentionAsk, d time.Duration, x, y float64) attentionDot {
	dot := attentionDot{X: x, Y: y, Kind: a.Kind, Dur: d, At: a.At, What: a.What}
	label := ""
	for _, k := range attentionKinds {
		if k.Key == a.Kind {
			label = k.Label
		}
	}
	dot.Title = fmt.Sprintf("%s: %s\nAsked %s, answered after %s", label, a.What, a.At.Local().Format("Mon 2 Jan 15:04"), attentionDur(d))
	if a.Kind == "decision" {
		dot.Href = "/decisions/" + a.Ref
		dot.Title += "\nClick to open the decision"
	} else {
		dot.Href = "/code/" + a.Ref
		dot.Title += "\nClick to open the session"
	}
	return dot
}

func attentionRespFinding(all []time.Duration, byKind map[string][]time.Duration) string {
	if len(all) == 0 {
		return ""
	}
	out := fmt.Sprintf("Median time to answer: %s over %d asks.", attentionDur(attentionMedian(all)), len(all))
	var slow string
	var slowD time.Duration
	for _, k := range attentionKinds {
		if m := attentionMedian(byKind[k.Key]); len(byKind[k.Key]) >= 3 && m > slowD {
			slow, slowD = k.Label, m
		}
	}
	if slow != "" {
		out += fmt.Sprintf(" Slowest kind: %s, median %s.", strings.ToLower(slow), attentionDur(slowD))
	}
	return out
}

// ---- 3. Interruptions ----

func attentionInterrupts(in attentionInput) []attentionBar {
	n := map[string]int{}
	for _, r := range in.Rollups {
		n[r.Repo] += r.Interrupts
	}
	for _, it := range in.Items {
		n[it.s.Repo] += ownerInterrupts(in.Evs[it.s.ID])
	}
	var repos []string
	most := 0
	for p, c := range n {
		if c > 0 {
			repos = append(repos, p)
			most = max(most, c)
		}
	}
	slices.SortFunc(repos, func(a, b string) int { return cmp.Or(cmp.Compare(n[b], n[a]), cmp.Compare(a, b)) })
	var out []attentionBar
	for _, p := range repos {
		name := "No project"
		if p != "" {
			name = servewebText(p[strings.LastIndex(p, "/")+1:], 40)
		}
		out = append(out, attentionBar{
			Label: name, Value: fmt.Sprint(n[p]), Width: 100 * float64(n[p]) / float64(most),
			Title: fmt.Sprintf("%s: %d times you interrupted an agent, %s. Click for the Audit page of that project (it shows at most 7 days).", p, n[p], in.F.Span()),
			Href:  attentionTimeline(in.F.Window, p),
		})
	}
	return out
}
