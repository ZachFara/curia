package main

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"sort"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The "Just interesting" tab of /charts: a year of agent hours, what the
// agents did while you were away, and a scrubbable replay of a day.

func init() {
	registerChartTab(chartTab{Key: "fun", Title: "Just interesting", Order: 70, Tmpl: "tab-fun", Build: buildFun})
}

const (
	funDayKey     = "2006-01-02"
	funLiveDays   = 7              // local days the events still hold; replays and live hours use them
	funCalStep    = 13             // a calendar cell and its gap, in SVG units
	funCalLeft    = 26             // room for the weekday labels
	funSessionCap = 12 * time.Hour // fallback hours: one session counts at most this much of a day
)

type funData struct {
	Cal     funCalendar
	Nights  []funNight
	Replays []funReplay
	Legend  []legendItem
	Since   string // how far back the nights go
}

func buildFun(ctx context.Context, w *serveWeb, f chartFilter) (any, error) {
	today := funMidnight(f.Now)
	since := today.AddDate(0, 0, 1-funLiveDays)
	items, err := activityItems(ctx, w.Store, f.Now, since, activityRulesFor(w.Activity.Rules), max(cmp.Or(w.Activity.IdleCap, 15*time.Minute), time.Minute), w.Activity.TaskTypes, activityOpts{})
	if err != nil {
		return nil, err
	}
	sessions, err := w.Store.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	view := loadView("", w.Activity)
	var out funData
	if out.Cal, err = funCalendarOf(ctx, w.Store, f, items, sessions, today); err != nil {
		return nil, err
	}
	if out.Nights, err = funNightsOf(ctx, w.Store, f, items, since, view); err != nil {
		return nil, err
	}
	weight := map[string]int64{}
	out.Replays = funReplays(f, items, today, view, weight)
	out.Legend = legendOf(view, weight)
	return out, nil
}

func funMidnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// funWanted is sessionWanted for a rollup row, which carries the task kind itself.
func funWanted(f chartFilter, repo, mod, kind string) bool {
	return (f.Project == "" || repo == f.Project) && (f.Model == "" || mod == f.Model) && (f.Kind == "" || kind == f.Kind)
}

// funTimelineHref is the Audit page for a day. It has only relative windows, so it opens on the last 7 days
// and carries the day for when it learns one (older days have no events anyway).
func funTimelineHref(day string) string { return "/timeline?since=7d&day=" + url.QueryEscape(day) }

// --- Year calendar ---

type funCalCell struct {
	X, Y, Level int
	Title, Href string
}

type funCalendar struct {
	Cells                   []funCalCell
	Months                  []servewebTick
	Width, Height           int
	Finding, Note           string
	Rollups, Live, Sessions int // days by where their hours came from
}

type funDay struct {
	sec    float64
	byRepo map[string]float64
	src    string
}

func (d *funDay) add(repo string, sec float64) {
	d.sec += sec
	d.byRepo[repo] += sec
}

// funDays are the agent seconds per day of the last 365 days. A day's hours come from the daily rollups
// when it has them (UTC days, so a late evening can land on the next date), else from the live events
// (the last 7 days), else from the sessions' start and last-update times: wall time, not agent time.
func funDays(ctx context.Context, st *store.Store, f chartFilter, items []activityItem, sessions []model.Session, today time.Time) (map[string]*funDay, error) {
	rows, err := st.Rollups(ctx, today.AddDate(-1, 0, -1), today.AddDate(0, 0, 2))
	if err != nil {
		return nil, err
	}
	a := funAcc{days: map[string]*funDay{}, rolled: map[string]bool{}, live: map[string]bool{}}
	a.addRollups(rows, f)
	a.addLive(items, f)
	a.addSessions(sessions, f)
	return a.days, nil
}

type funAcc struct {
	days         map[string]*funDay
	rolled, live map[string]bool // days a source holds, whatever the filter
}

const funSrcSessions = "session times"

func (a *funAcc) get(key, src string) *funDay {
	if a.days[key] == nil {
		a.days[key] = &funDay{byRepo: map[string]float64{}, src: src}
	}
	return a.days[key]
}

func (a *funAcc) addRollups(rows []store.DayRollup, f chartFilter) {
	for _, r := range rows {
		key := r.Day.UTC().Format(funDayKey)
		a.rolled[key] = true
		if funWanted(f, r.Repo, r.Model, r.Kind) {
			for _, n := range r.Seconds {
				a.get(key, "daily rollups").add(r.Repo, float64(n))
			}
		}
	}
}

func (a *funAcc) addLive(items []activityItem, f chartFilter) {
	for _, it := range items {
		for _, s := range it.t.Spans {
			if s.Class == usage.ClassIdle {
				continue
			}
			funSplit(s.Start, s.End, func(key string, d time.Duration) {
				if a.rolled[key] {
					return
				}
				a.live[key] = true
				if f.sessionWanted(it.s) {
					a.get(key, "live events").add(it.s.Repo, d.Seconds())
				}
			})
		}
	}
}

func (a *funAcc) addSessions(sessions []model.Session, f chartFilter) {
	for _, s := range sessions {
		if !f.sessionWanted(s) || s.StartedAt.IsZero() {
			continue
		}
		per := map[string]time.Duration{}
		funSplit(s.StartedAt, maxTime(s.UpdatedAt, s.StartedAt), func(key string, d time.Duration) { per[key] += d })
		for key, d := range per {
			if !a.rolled[key] && !a.live[key] {
				a.get(key, funSrcSessions).add(s.Repo, min(d, funSessionCap).Seconds())
			}
		}
	}
}

// funSplit calls fn for each local day the stretch touches, with the time it spends in that day.
func funSplit(a, b time.Time, fn func(key string, d time.Duration)) {
	for d := funMidnight(a); d.Before(b); d = d.AddDate(0, 0, 1) {
		if o := minTime(b, d.AddDate(0, 0, 1)).Sub(maxTime(a, d)); o > 0 {
			fn(d.Format(funDayKey), o)
		}
	}
}

// funLevels are the hours that split the active days into four shades.
func funLevels(days map[string]*funDay) [3]float64 {
	var hours []float64
	for _, d := range days {
		if d.sec > 0 {
			hours = append(hours, d.sec/3600)
		}
	}
	sort.Float64s(hours)
	var q [3]float64
	for i := range q {
		if len(hours) > 0 {
			q[i] = hours[len(hours)*(i+1)/4]
		}
	}
	return q
}

func funCalendarOf(ctx context.Context, st *store.Store, f chartFilter, items []activityItem, sessions []model.Session, today time.Time) (funCalendar, error) {
	days, err := funDays(ctx, st, f, items, sessions, today)
	if err != nil {
		return funCalendar{}, err
	}
	first := today.AddDate(0, 0, -364)
	grid := first.AddDate(0, 0, -((int(first.Weekday()) + 6) % 7)) // the Monday of the first week
	q := funLevels(days)
	cal := funCalendar{Height: 7*funCalStep + 12} // 12 for the month labels above
	var stats funStats
	lastMonth := time.Month(0)
	for k := 0; ; k++ {
		d := grid.AddDate(0, 0, k)
		if d.After(today) {
			cal.Width = funCalLeft + (k/7+1)*funCalStep
			break
		}
		if k%7 == 0 && d.Month() != lastMonth {
			lastMonth = d.Month()
			cal.Months = append(cal.Months, servewebTick{funCalLeft + k/7*funCalStep, d.Format("Jan")})
		}
		if d.Before(first) {
			continue
		}
		key := d.Format(funDayKey)
		c := funCalCell{X: funCalLeft + k/7*funCalStep, Y: k % 7 * funCalStep, Href: funTimelineHref(key)}
		c.Level, c.Title = funCellOf(d, days[key], q, &stats)
		cal.count(days[key])
		cal.Cells = append(cal.Cells, c)
	}
	cal.Finding = "No agent time in the last year yet."
	if stats.active > 0 {
		cal.Finding = fmt.Sprintf("%d active days, %.0f agent hours in all. Busiest day: %s with %.1f h.", stats.active, stats.total, stats.busiest, stats.most)
	}
	if cal.Sessions > 0 {
		cal.Finding += fmt.Sprintf(" %d older days are shaded from session times only (an upper bound) and left out of these figures.", cal.Sessions)
	}
	cal.Note = fmt.Sprintf("Hours per day come from daily rollups (%d days), live events (%d days; the last 7 only) and, for days before either existed, session start and last-update times (%d days; wall time, so an upper bound).", cal.Rollups, cal.Live, cal.Sessions)
	return cal, nil
}

type funStats struct {
	busiest     string
	most, total float64
	active      int
}

// funCellOf is a day's shade and hover text; it adds the day to st.
func funCellOf(d time.Time, day *funDay, q [3]float64, st *funStats) (level int, title string) {
	title = d.Format("Mon 2 Jan 2006") + ": no agent time"
	if day == nil || day.sec <= 0 {
		return 0, title
	}
	h := day.sec / 3600
	level = 1
	for _, t := range q {
		if h > t {
			level++
		}
	}
	if day.src != funSrcSessions { // wall time is an upper bound: shaded, never a headline figure
		st.active++
		st.total += h
		if h > st.most {
			st.most, st.busiest = h, d.Format("Mon 2 Jan")
		}
	}
	return level, fmt.Sprintf("%s: %.1f h, mostly %s (%s)", d.Format("Mon 2 Jan 2006"), h, funTop(day.byRepo), day.src)
}

func (c *funCalendar) count(day *funDay) {
	if day == nil || day.sec <= 0 {
		return
	}
	switch day.src {
	case "daily rollups":
		c.Rollups++
	case "live events":
		c.Live++
	default:
		c.Sessions++
	}
}

// funTop is the project with the most seconds, by its short name.
func funTop(m map[string]float64) string {
	best, name := -1.0, ""
	for r, s := range m {
		if s > best || (s == best && r < name) {
			best, name = s, r
		}
	}
	if name == "" {
		return "no project"
	}
	return servewebText(ui.RepoName(name), 40)
}
