package main

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The models tab: how each model and setting performs. Hook events live 7
// days (mcpPruneAge), so agent time, loops and skills cover at most that.

func init() {
	registerChartTab(chartTab{Key: "models", Title: "Models", Order: 60, Tmpl: "tab-models", Build: modelsBuild})
}

const (
	modelsEventDays = 7 // how far back the hook events go
	modelsMaxRevs   = 6 // settings changes shown
	modelsMaxLinks  = 5 // sessions linked under a "should have run" signal
)

// modelsIn is everything the tab reads, already cut to the filter.
type modelsIn struct {
	F        chartFilter
	Sessions []model.Session   // wanted by the filter, any time
	Done     map[string]bool   // task id or ticket key -> finished (Cairn Done, or a Curia task done)
	Link     map[string]string // session id -> the ticket its prompts name
	Titles   map[string]string // task id -> title, for a kind guess
	Reviews  []modelsReview
	Spans    map[string][]usage.Span
	Events   map[string][]usage.ActivityEvent
	Effort   map[string]string
	Uses     []store.SkillUse
	Revs     []store.ConfigRevision
}

// modelsReview is a closed review with the model and session it is charged to.
type modelsReview struct {
	At       time.Time
	Session  string
	Model    string
	SentBack bool
}

// modelsView is what the template draws.
type modelsView struct {
	Heads         []modelsHead
	Rows          []modelsRow
	Finding       string
	Sessions      []modelsLink // the filtered model's sessions
	Effort        []modelsEffortRow
	Revs          []modelsRev
	SideLabels    []string
	SkillsRan     []modelsBar
	Signals       []modelsSignal
	Kinds         modelsKinds
	RetentionNote string
}

type modelsHead struct{ Name, Href, Sub string }

type modelsRow struct {
	Label string
	Cells []modelsCell
}

// modelsCell is a value, its hover text with the counts, and a bar width (0 to 100).
type modelsCell struct {
	Text, Title string
	W           int
}

type modelsLink struct{ Href, Text, Title string }

type modelsBar struct {
	Label, Value, Note, Title string
	W                         int
}

// modelsRev is one settings change with the metrics for an equal span either side.
type modelsRev struct {
	N                    int64
	At, Key, Actor       string
	Old, New, Href, Span string
	Overlap              string
	Short                bool // too recent for an "after"
	Before, After        []modelsSide
}

type modelsSide struct{ Text, Title string }

type modelsSignal struct {
	Title       string
	Did, Missed int
	Links       []modelsLink
}

// modelsKinds is the 100% stacked bar of sessions by task kind.
type modelsKinds struct {
	Step    string
	Legend  []webSeg
	Cols    []modelsKindCol
	Finding string
}

type modelsKindCol struct {
	Label, Title, Href string
	X                  int
	Rects              []modelsRect
}

type modelsRect struct {
	Y, H  float64
	Class string
}

// addTickets marks the Curia tasks that are done and every ticket Cairn closed as finished, and
// links sessions to their tickets.
func (in *modelsIn) addTickets(ctx context.Context, st *store.Store, all []model.Session) error {
	tasks, err := st.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	for _, t := range tasks {
		in.Done[t.ID], in.Titles[t.ID] = t.Status == model.TaskDone, t.Title
	}
	out, err := loadOutcomes(ctx, st, chartFilter{Now: in.F.Now, Since: in.F.Since, Window: in.F.Window}, all)
	if err != nil {
		return err
	}
	in.Link = out.Link
	for k := range out.Closed {
		in.Done[k] = true
	}
	return nil
}

func modelsBuild(ctx context.Context, w *serveWeb, f chartFilter) (any, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	evSince := f.Now.Add(-modelsEventDays * 24 * time.Hour)
	items, err := activityItems(ctx, w.Store, f.Now, evSince, activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes, activityOpts{})
	if err != nil {
		return nil, err
	}
	in := modelsIn{F: f, Spans: map[string][]usage.Span{}, Done: map[string]bool{}, Titles: map[string]string{}}
	for _, it := range items {
		in.Spans[it.s.ID] = it.t.Spans
	}
	if in.Events, err = w.Store.ActivityEvents(ctx, evSince, ""); err != nil {
		return nil, err
	}
	if in.Effort, err = w.Store.SessionEfforts(ctx, evSince); err != nil {
		return nil, err
	}
	if in.Uses, err = w.Store.SkillUses(ctx, laterOf(f.Since, evSince)); err != nil {
		return nil, err
	}
	all, err := w.Store.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	if err = in.addTickets(ctx, w.Store, all); err != nil {
		return nil, err
	}
	reviews, err := w.Store.ListReviews(ctx, store.ReviewFilter{})
	if err != nil {
		return nil, err
	}
	in.Sessions, in.Reviews = modelsReviews(all, reviews, f)
	revs, err := w.Store.ConfigRevisions(ctx, 100)
	if err != nil {
		return nil, err
	}
	in.Revs = modelsRecentRevs(revs, f.Since)
	return modelsViewOf(in, cfg.Activity.TaskTypes), nil
}

// modelsRecentRevs keeps the newest few behavior-setting changes since the given time.
func modelsRecentRevs(revs []store.ConfigRevision, since time.Time) []store.ConfigRevision {
	var out []store.ConfigRevision
	for _, r := range revs {
		if !r.At.Before(since) && len(out) < modelsMaxRevs && !modelsDisplayKey(r.Key) {
			out = append(out, r)
		}
	}
	return out
}

// modelsDisplayKey is a setting that changes how Curia looks or which editor opens, not how agents behave: cost and loops cannot follow from it.
func modelsDisplayKey(k string) bool { return strings.HasPrefix(k, "web.") || k == "editor" }

// modelsReviews keeps the sessions the filter wants and charges each closed
// review to the model of its session, else of the session that ran its task.
func modelsReviews(all []model.Session, reviews []model.Review, f chartFilter) ([]model.Session, []modelsReview) {
	byID, byTask := map[string]model.Session{}, map[string]model.Session{}
	var wanted []model.Session
	for _, s := range all {
		byID[s.ID] = s
		if s.TaskID != "" {
			byTask[s.TaskID] = s
		}
		if f.sessionWanted(s) {
			wanted = append(wanted, s)
		}
	}
	var out []modelsReview
	for _, r := range reviews {
		if r.Status == model.ReviewPending {
			continue
		}
		s, ok := byID[r.SessionID]
		if !ok {
			s, ok = byTask[r.TaskID]
		}
		if ok && f.sessionWanted(s) {
			out = append(out, modelsReview{r.CreatedAt, s.ID, s.Model, r.Status == model.ReviewChanges})
		}
	}
	return wanted, out
}

func modelsViewOf(in modelsIn, kinds []string) modelsView {
	v := modelsView{RetentionNote: "Agent time, loops and skills come from hook events, which Curia keeps for 7 days.", SideLabels: []string{"Cost per day", "Waiting on you", "Loops", "Sent back"}}
	v.Heads, v.Rows, v.Finding = modelsScorecard(in)
	if in.F.Model != "" {
		v.Sessions = modelsSessionLinks(in)
	}
	v.Effort = modelsEffort(in)
	v.Revs = modelsRevs(in)
	v.SkillsRan, v.Signals = modelsSkills(in)
	v.Kinds = modelsKindsOf(in, kinds)
	return v
}

type modelStat struct {
	id                  string
	sessions, tasks     int
	cost                float64
	agent               time.Duration
	reviews, sentBack   int
	loops, loopSessions int
	loopHit             int       // sessions with at least one failing loop
	perHour, owner      []float64 // per session: cost per active hour, owner messages
	calls, fails        int       // tool calls, and those that failed or were interrupted
}

func inWindow(s model.Session, f chartFilter) bool { return !s.UpdatedAt.Before(f.Since) }

// spanSum is the agent time in [from, to), optionally only waiting on me.
func spanSum(spans []usage.Span, from, to time.Time, waitOnly bool) time.Duration {
	var d time.Duration
	for _, s := range spans {
		if (waitOnly && s.Class != usage.ClassWaitingMe) || s.Class == usage.ClassIdle {
			continue
		}
		if a, b := max(s.Start.UnixNano(), from.UnixNano()), min(s.End.UnixNano(), to.UnixNano()); b > a {
			d += time.Duration(b - a)
		}
	}
	return d
}

func modelsStats(in modelsIn) []modelStat {
	by := map[string]*modelStat{}
	get := func(m string) *modelStat {
		if by[m] == nil {
			by[m] = &modelStat{id: m}
		}
		return by[m]
	}
	seen := map[string]bool{}
	for _, s := range in.Sessions {
		if !inWindow(s, in.F) {
			continue
		}
		st := get(s.Model)
		st.sessions++
		if tk := sessionTicket(s, in.Link); tk != "" && in.Done[tk] {
			k := s.Model + "/" + tk
			st.tasks += btoi(!seen[k])
			seen[k] = true
			st.cost += s.CostUSD
			st.agent += spanSum(in.Spans[s.ID], in.F.Since, in.F.Now, false)
		}
		if evs, ok := in.Events[s.ID]; ok {
			st.addEvents(evs)
		}
		if h, ok := modelsActiveHours(in, s.ID); ok {
			st.perHour = append(st.perHour, s.CostUSD/h)
		}
	}
	for _, r := range in.Reviews {
		if !r.At.Before(in.F.Since) {
			st := get(r.Model)
			st.reviews++
			st.sentBack += btoi(r.SentBack)
		}
	}
	out := make([]modelStat, 0, len(by))
	for _, st := range by {
		out = append(out, *st)
	}
	slices.SortFunc(out, func(a, b modelStat) int {
		if a.sessions != b.sessions {
			return b.sessions - a.sessions
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

// addEvents folds one session's hook events into the stat.
func (st *modelStat) addEvents(evs []usage.ActivityEvent) {
	st.loopSessions++
	n := len(usage.LoopRuns(evs))
	st.loops += n
	st.loopHit += btoi(n > 0)
	owner := 0
	for _, e := range evs {
		owner += btoi(e.Kind == model.UserPromptSubmit && e.Agent == "" && !message.SystemTurn(e.Prompt))
		st.calls += btoi(e.Kind == model.PreToolUse)
		st.fails += btoi(e.Interrupted && e.Kind != model.Stop && e.Kind != model.StopFailure)
	}
	st.owner = append(st.owner, float64(owner))
}

// modelsMinActive keeps a session out of a cost-per-hour median until it has worked a while (a minute of work would read as $1000 an hour).
const modelsMinActive = 6 * time.Minute

// modelsActiveHours is the session's agent hours in the window, false when too few.
func modelsActiveHours(in modelsIn, id string) (float64, bool) {
	d := spanSum(in.Spans[id], in.F.Since, in.F.Now, false)
	return d.Hours(), d >= modelsMinActive
}

// chartsCount is "1 session" or "3 sessions": the number and the word, in the plural it needs.
func chartsCount(n int, word string) string { return fmt.Sprintf("%d %s", n, exportPlural(n, word)) }

// median is the middle of vs (the mean of the two middle ones), 0 for none.
func median(vs []float64) float64 {
	if len(vs) == 0 {
		return 0
	}
	c := slices.Sorted(slices.Values(vs))
	if len(c)%2 == 1 {
		return c[len(c)/2]
	}
	return (c[len(c)/2-1] + c[len(c)/2]) / 2
}

func costPerHour(s modelStat) (float64, string, string, bool) {
	if len(s.perHour) == 0 {
		return 0, "", "No session with 6 or more active minutes (n=0)", false
	}
	v := median(s.perHour)
	return v, fmt.Sprintf("$%.2f", v), fmt.Sprintf("Median $%.2f per active hour, over %s", v, chartsCount(len(s.perHour), "session")), true
}

func ownerMessages(s modelStat) (float64, string, string, bool) {
	if len(s.owner) == 0 {
		return 0, "", "No sessions with hook events in the kept 7 days (n=0)", false
	}
	v := median(s.owner)
	return v, fmt.Sprintf("%.0f", v), fmt.Sprintf("Median %.0f owner messages per session, over %s", v, chartsCount(len(s.owner), "session")), true
}

func toolFailRate(s modelStat) (float64, string, string, bool) {
	if s.calls == 0 {
		return 0, "", "No tool calls in the kept 7 days (n=0)", false
	}
	v := float64(s.fails) / float64(s.calls) * 100
	return v, fmt.Sprintf("%.1f%%", v), fmt.Sprintf("%d of %s failed or were interrupted", s.fails, chartsCount(s.calls, "tool call")), true
}

type modelsMetric func(modelStat) (v float64, text, title string, ok bool)

func perTask(s modelStat) (float64, string, string, bool) {
	if s.tasks == 0 {
		return 0, "", fmt.Sprintf("No finished task yet (n=0 tasks, %d sessions)", s.sessions), false
	}
	v := s.cost / float64(s.tasks)
	return v, fmt.Sprintf("$%.2f", v), fmt.Sprintf("$%.2f over %d finished tasks (n=%d)", v, s.tasks, s.tasks), true
}

func timePerTask(s modelStat) (float64, string, string, bool) {
	if s.tasks == 0 || s.agent == 0 {
		return 0, "", fmt.Sprintf("No agent time on finished tasks (n=%d tasks)", s.tasks), false
	}
	d := s.agent / time.Duration(s.tasks)
	return float64(d), usage.ActivityDuration(d), fmt.Sprintf("%s over %d finished tasks (n=%d)", usage.ActivityDuration(d), s.tasks, s.tasks), true
}

func sentBackRate(s modelStat) (float64, string, string, bool) {
	if s.reviews == 0 {
		return 0, "", "No reviews yet (n=0)", false
	}
	v := float64(s.sentBack) / float64(s.reviews) * 100
	return v, fmt.Sprintf("%.0f%%", v), fmt.Sprintf("%d of %d reviews sent back (n=%d)", s.sentBack, s.reviews, s.reviews), true
}

func loopRate(s modelStat) (float64, string, string, bool) {
	if s.loopSessions == 0 {
		return 0, "", "No sessions with tool events in the kept 7 days (n=0)", false
	}
	v := float64(s.loopHit) / float64(s.loopSessions) * 100
	return v, fmt.Sprintf("%.0f%%", v), fmt.Sprintf("%d of %d sessions repeated a failing command (%d loops, n=%d)", s.loopHit, s.loopSessions, s.loops, s.loopSessions), true
}

func sessionCount(s modelStat) (float64, string, string, bool) {
	return float64(s.sessions), fmt.Sprint(s.sessions), chartsCount(s.sessions, "session"), true
}

func modelsScorecard(in modelsIn) (heads []modelsHead, rows []modelsRow, finding string) {
	stats := modelsStats(in)
	for _, st := range stats {
		q := url.Values{"tab": {"models"}, "window": {in.F.win().Label}, "model": {st.id}}
		heads = append(heads, modelsHead{webModelName(st.id), "/charts?" + q.Encode(), chartsCount(st.sessions, "session")})
	}
	for _, m := range []struct {
		label string
		f     modelsMetric
	}{{"Cost per closed ticket", perTask}, {"Agent time per finished task", timePerTask}, {"Sent back", sentBackRate}, {"Cost per active hour (median)", costPerHour}, {"Owner messages per session (median)", ownerMessages}, {"Tool failure rate", toolFailRate}, {"Sessions with a failing loop", loopRate}, {"Sessions", sessionCount}} {
		rows = append(rows, modelsRowOf(m.label, stats, m.f))
	}
	best, bestV := "", 0.0
	for _, s := range stats {
		if v, _, _, ok := perTask(s); ok && (best == "" || v < bestV) {
			best, bestV = s.id, v
		}
	}
	if best != "" && len(stats) > 1 {
		finding = fmt.Sprintf("%s was the cheapest per finished task, at $%.2f.", webModelName(best), bestV)
	}
	return heads, rows, finding
}

// modelsRowOf is one metric across the models; each bar is scaled to the row's largest value.
func modelsRowOf(label string, stats []modelStat, f modelsMetric) modelsRow {
	r := modelsRow{Label: label}
	vals := make([]float64, len(stats))
	top := 0.0
	for i, s := range stats {
		v, text, title, ok := f(s)
		vals[i] = v
		top = max(top, v)
		if !ok {
			text = "–"
		}
		r.Cells = append(r.Cells, modelsCell{Text: text, Title: title})
	}
	for i := range r.Cells {
		if top > 0 && vals[i] > 0 {
			r.Cells[i].W = max(int(vals[i]/top*100), 1)
		}
	}
	return r
}

// modelsSessionLinks lists the filtered model's newest sessions, each linking to its Code page.
func modelsSessionLinks(in modelsIn) []modelsLink {
	var ss []model.Session
	for _, s := range in.Sessions {
		if inWindow(s, in.F) {
			ss = append(ss, s)
		}
	}
	slices.SortFunc(ss, func(a, b model.Session) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	var out []modelsLink
	for _, s := range ss[:min(len(ss), 15)] {
		out = append(out, modelsLink{"/code/" + url.PathEscape(s.ID), servewebText(ui.RepoName(s.Repo)+"@"+s.Branch, 60), fmt.Sprintf("%s, $%.2f, %s", s.ID, s.CostUSD, s.UpdatedAt.Format("Jan 2 15:04"))})
	}
	return out
}

var modelsEffortOrder = []string{"low", "medium", "high", "xhigh", "max"}

// modelsEffortRow is one effort setting in the effort table; "–" where there is no number.
type modelsEffortRow struct {
	Label, Cost, Hour, Sent string
	Sessions                int
}

func modelsEffort(in modelsIn) []modelsEffortRow {
	type agg struct {
		reviews, back int
		cost, perHour []float64
	}
	by := map[string]*agg{}
	get := func(session string) *agg {
		e := in.Effort[session]
		if e == "" {
			e = "not recorded"
		}
		if by[e] == nil {
			by[e] = &agg{}
		}
		return by[e]
	}
	for _, s := range in.Sessions {
		if inWindow(s, in.F) {
			a := get(s.ID)
			a.cost = append(a.cost, s.CostUSD)
			if h, ok := modelsActiveHours(in, s.ID); ok {
				a.perHour = append(a.perHour, s.CostUSD/h)
			}
		}
	}
	for _, r := range in.Reviews {
		if !r.At.Before(in.F.Since) {
			a := get(r.Session)
			a.reviews++
			a.back += btoi(r.SentBack)
		}
	}
	keys := slices.SortedFunc(maps.Keys(by), func(a, b string) int { return cmpInt(modelsEffortRank(a), modelsEffortRank(b)) })
	var rows []modelsEffortRow
	for _, k := range keys {
		a := by[k]
		if len(a.cost) == 0 { // reviews of sessions outside the window: no row without sessions
			continue
		}
		row := modelsEffortRow{Label: k, Cost: fmt.Sprintf("$%.2f", median(a.cost)), Hour: "–", Sent: "–", Sessions: len(a.cost)}
		if len(a.perHour) > 0 {
			row.Hour = fmt.Sprintf("$%.2f", median(a.perHour))
		}
		if a.reviews > 0 {
			row.Sent = fmt.Sprintf("%.0f%%", float64(a.back)/float64(a.reviews)*100)
		}
		rows = append(rows, row)
	}
	return rows
}

func modelsEffortRank(k string) int {
	if i := slices.Index(modelsEffortOrder, k); i >= 0 {
		return i
	}
	return len(modelsEffortOrder) // unknown names and "not recorded" last
}

func cmpInt(a, b int) int { return a - b }

func modelsScale(bars []modelsBar, vals []float64) {
	top := 0.0
	for _, v := range vals {
		top = max(top, v)
	}
	for i, v := range vals {
		if top > 0 && v > 0 {
			bars[i].W = max(int(v/top*100), 1)
		}
	}
}

func modelsRevs(in modelsIn) []modelsRev {
	var out []modelsRev
	for _, r := range in.Revs {
		d := min(in.F.Window, modelsEventDays*24*time.Hour, in.F.Now.Sub(r.At))
		v := modelsRev{
			N: r.N, At: r.At.Format("Jan 2 15:04"), Key: servewebText(r.Key, 60), Old: servewebText(r.Old, 60), New: servewebText(r.New, 60),
			Actor: servewebText(r.Actor, 20), Href: in.F.Href("models") + "&rev=" + fmt.Sprint(r.N), Short: d < time.Hour,
		}
		if !v.Short {
			v.Span = usage.ActivityDuration(d)
			v.Before = modelsSideOf(in, r.At.Add(-d), r.At)
			v.After = modelsSideOf(in, r.At, r.At.Add(d))
			v.Overlap = modelsOverlap(in, r.At, d)
		}
		out = append(out, v)
	}
	return out
}

// modelsOverlap says how many sessions started in each half and how many
// ran across the change, which blurs the comparison.
func modelsOverlap(in modelsIn, at time.Time, d time.Duration) string {
	var before, after, across int
	for _, s := range in.Sessions {
		switch {
		case !s.StartedAt.Before(at.Add(-d)) && s.StartedAt.Before(at):
			before++
		case !s.StartedAt.Before(at) && s.StartedAt.Before(at.Add(d)):
			after++
		}
		across += btoi(s.StartedAt.Before(at) && s.UpdatedAt.After(at))
	}
	return fmt.Sprintf("%s started before, %s after; %s running when it changed.", chartsCount(before, "session"), chartsCount(after, "session"), chartsCount(across, "session"))
}

// modelsSideOf is the four before/after metrics over [from, to).
func modelsSideOf(in modelsIn, from, to time.Time) []modelsSide {
	days := to.Sub(from).Hours() / 24
	var cost float64
	var n, loops, loopSessions, reviews, back int
	var wait, total time.Duration
	for _, s := range in.Sessions {
		if !s.StartedAt.Before(from) && s.StartedAt.Before(to) {
			cost += s.CostUSD
			n++
		}
		t := spanSum(in.Spans[s.ID], from, to, false)
		total += t
		wait += spanSum(in.Spans[s.ID], from, to, true)
		if evs, ok := in.Events[s.ID]; ok && t > 0 {
			loopSessions++
			loops += loopsBetween(evs, from, to)
		}
	}
	for _, r := range in.Reviews {
		if !r.At.Before(from) && r.At.Before(to) {
			reviews++
			back += btoi(r.SentBack)
		}
	}
	side := func(ok bool, text, title string) modelsSide {
		if !ok {
			return modelsSide{"–", title}
		}
		return modelsSide{text, title}
	}
	return []modelsSide{
		side(n > 0, fmt.Sprintf("$%.2f", cost/days), fmt.Sprintf("$%.2f over %.1f days, %s", cost, days, chartsCount(n, "session"))),
		side(total > 0, fmt.Sprintf("%.0f%%", float64(wait)/float64(total)*100), fmt.Sprintf("%s of %s agent time, %s", usage.ActivityDuration(wait), usage.ActivityDuration(total), chartsCount(loopSessions, "session"))),
		side(loopSessions > 0, fmt.Sprint(loops), fmt.Sprintf("%s in %s with events", chartsCount(loops, "loop"), chartsCount(loopSessions, "session"))),
		side(reviews > 0, fmt.Sprintf("%.0f%%", float64(back)/float64(reviews)*100), fmt.Sprintf("%d of %d reviews sent back (n=%d)", back, reviews, reviews)),
	}
}

// skillIs reports whether name is the skill want, with or without a "plugin:" prefix.
func skillIs(name, want string) bool {
	_, base, _ := strings.Cut(name, ":")
	return name == want || base == want
}

// modelsSkills counts the skills that ran and flags sessions that did
// something a skill covers without having run it. A skill loaded some other
// way than the Skill tool (a project rule, a hook) is not seen.
func modelsSkills(in modelsIn) ([]modelsBar, []modelsSignal) {
	live := map[string]bool{}
	for _, s := range in.Sessions {
		if inWindow(s, in.F) {
			live[s.ID] = true
		}
	}
	calls, sessions := map[string]int{}, map[string]map[string]bool{} // skill -> calls, sessions
	skills := map[string][]string{}                                   // session -> skills it ran
	htmlEdit := map[string]bool{}
	for _, u := range in.Uses {
		switch {
		case !live[u.Session]:
		case u.Tool == "Skill":
			calls[u.Name]++
			if sessions[u.Name] == nil {
				sessions[u.Name] = map[string]bool{}
			}
			sessions[u.Name][u.Session] = true
			skills[u.Session] = append(skills[u.Session], u.Name)
		case strings.HasSuffix(u.Name, ".html"), strings.HasSuffix(u.Name, ".css"):
			htmlEdit[u.Session] = true
		}
	}
	taskapp, decide := modelsEventDid(in, live)
	byID := map[string]model.Session{}
	for _, s := range in.Sessions {
		byID[s.ID] = s
	}
	return modelsSkillBars(calls, sessions), []modelsSignal{
		modelsSignalOf("Ran taskapp without the cairn skill", "cairn", taskapp, skills, byID),
		modelsSignalOf("Asked for a decision without the curia-decisions skill", "curia-decisions", decide, skills, byID),
		modelsSignalOf("Edited .html or .css without the design-taste-frontend skill", "design-taste-frontend", htmlEdit, skills, byID),
	}
}

func modelsSignalOf(title, want string, did map[string]bool, skills map[string][]string, byID map[string]model.Session) modelsSignal {
	sig := modelsSignal{Title: title}
	for _, id := range slices.Sorted(maps.Keys(did)) {
		if !did[id] {
			continue
		}
		sig.Did++
		if slices.ContainsFunc(skills[id], func(n string) bool { return skillIs(n, want) }) {
			continue
		}
		sig.Missed++
		if len(sig.Links) < modelsMaxLinks {
			sig.Links = append(sig.Links, modelsLink{"/code/" + url.PathEscape(id), servewebText(qualitySessionLabel(byID, id), 40), id})
		}
	}
	return sig
}

// modelsKindsOf counts sessions by task kind per day (per week beyond 30 days).
func modelsKindsOf(in modelsIn, types []string) modelsKinds {
	stepDays := 1
	if in.F.Window > 30*24*time.Hour {
		stepDays = 7
	}
	bucket := func(t time.Time) time.Time {
		t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, in.F.Now.Location())
		if stepDays == 7 {
			t = t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7)) // back to Monday
		}
		return t
	}
	counts := map[time.Time]map[string]int{}
	totals, all := map[string]int{}, 0
	for _, s := range in.Sessions {
		if s.StartedAt.Before(in.F.Since) || s.StartedAt.After(in.F.Now) {
			continue
		}
		k, b := modelsKindOf(in, s, types), bucket(s.StartedAt)
		if counts[b] == nil {
			counts[b] = map[string]int{}
		}
		counts[b][k]++
		totals[k]++
		all++
	}
	out := modelsKinds{Step: map[int]string{1: "day", 7: "week"}[stepDays]}
	if all == 0 {
		return out
	}
	names := slices.SortedFunc(maps.Keys(totals), func(a, b string) int {
		if totals[a] != totals[b] {
			return totals[b] - totals[a]
		}
		return strings.Compare(a, b)
	})
	top := names[:min(len(names), len(stackClasses))]
	for i, k := range top {
		out.Legend = append(out.Legend, webSeg{stackClasses[i], k})
	}
	if len(names) > len(top) {
		out.Legend = append(out.Legend, webSeg{"other", "other"})
	}
	out.Finding = fmt.Sprintf("Most sessions were %s work: %d of %d.", names[0], totals[names[0]], all)
	first := bucket(in.F.Since)
	n := int(bucket(in.F.Now).Sub(first).Hours()/24)/stepDays + 1
	for i := range n {
		b := first.AddDate(0, 0, i*stepDays)
		col := modelsKindColOf(b, counts[b], names, len(top))
		col.X, col.Href = i*10, "/timeline?since="+in.F.win().Label
		if i%max(n/10, 1) == 0 {
			col.Label = b.Format("Jan 2")
		}
		out.Cols = append(out.Cols, col)
	}
	return out
}

// modelsKindWords maps words of a first prompt or task title to a task kind, first match wins.
// shortcut: keyword guess, not a classifier; swap for a model call if it mislabels often.
var modelsKindWords = []struct {
	kind  string
	words []string
}{
	{"fix", []string{"fix", "bug", "broken", "crash", "error", "regression", "wrong"}},
	{"test", []string{"test"}},
	{"docs", []string{"doc", "readme", "explain", "write up"}},
	{"refactor", []string{"refactor", "rename", "clean up", "simplif"}},
	{"feat", []string{"add", "build", "implement", "create", "new ", "feature", "support"}},
}

// modelsKindOf is the session's task kind: its branch prefix, else a guess
// from the ticket title or the first thing the owner typed, else "untyped".
func modelsKindOf(in modelsIn, s model.Session, types []string) string {
	if k := usage.ActivityTaskType(s.Branch, types); k != "untyped" {
		return k
	}
	text := in.Titles[s.TaskID]
	for _, e := range in.Events[s.ID] {
		if text == "" && e.Kind == model.UserPromptSubmit && e.Agent == "" && !strings.HasPrefix(e.Prompt, "<") {
			text = e.Prompt
		}
	}
	text = strings.ToLower(text[:min(len(text), 200)])
	if first, _, ok := strings.Cut(text, ":"); ok && slices.Contains(types, first) { // "fix: ..." names its kind
		return first
	}
	for _, m := range modelsKindWords {
		if slices.Contains(types, m.kind) && slices.ContainsFunc(m.words, func(w string) bool { return strings.Contains(text, w) }) {
			return m.kind
		}
	}
	return "untyped"
}

// modelsKindColOf is one bucket's 100% column: the first nTop kinds get a class, the rest are "other".
func modelsKindColOf(b time.Time, c map[string]int, names []string, nTop int) modelsKindCol {
	sum := 0
	for _, v := range c {
		sum += v
	}
	col := modelsKindCol{Title: b.Format("Jan 2") + ": no sessions"}
	if sum == 0 {
		return col
	}
	var parts []string
	y, other := 0.0, 0
	for j, k := range names {
		if c[k] == 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %d", k, c[k]))
		if j >= nTop {
			other += c[k]
			continue
		}
		h := float64(c[k]) / float64(sum) * 100
		col.Rects = append(col.Rects, modelsRect{y, h, stackClasses[j]})
		y += h
	}
	if other > 0 {
		col.Rects = append(col.Rects, modelsRect{y, float64(other) / float64(sum) * 100, "other"})
	}
	col.Title = fmt.Sprintf("%s: %s (%s)", b.Format("Jan 2"), strings.Join(parts, ", "), chartsCount(sum, "session"))
	return col
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// loopsBetween counts the loops that began in [from, to).
func loopsBetween(evs []usage.ActivityEvent, from, to time.Time) int {
	n := 0
	for _, l := range usage.LoopRuns(evs) {
		n += btoi(!l.First.Before(from) && l.First.Before(to))
	}
	return n
}

// modelsSkillBars is one bar per skill, most calls first.
func modelsSkillBars(calls map[string]int, sessions map[string]map[string]bool) []modelsBar {
	var bars []modelsBar
	vals := []float64{}
	for _, name := range slices.SortedFunc(maps.Keys(calls), func(a, b string) int {
		if calls[a] != calls[b] {
			return calls[b] - calls[a]
		}
		return strings.Compare(a, b)
	}) {
		n := len(sessions[name])
		bars = append(bars, modelsBar{Label: servewebText(name, 40), Value: fmt.Sprint(calls[name]), Note: chartsCount(n, "session"), Title: fmt.Sprintf("%s: %s in %s", name, chartsCount(calls[name], "call"), chartsCount(n, "session"))})
		vals = append(vals, float64(calls[name]))
	}
	modelsScale(bars, vals)
	return bars
}

// modelsEventDid is the sessions that ran taskapp in Bash, and those that asked for a decision.
func modelsEventDid(in modelsIn, live map[string]bool) (taskapp, decide map[string]bool) {
	taskapp, decide = map[string]bool{}, map[string]bool{}
	for id, evs := range in.Events {
		for _, e := range evs {
			if !live[id] || e.Kind != model.PreToolUse {
				continue
			}
			taskapp[id] = taskapp[id] || strings.Contains(e.Command, "taskapp")
			decide[id] = decide[id] || strings.HasSuffix(e.Tool, "request_decision")
		}
	}
	return taskapp, decide
}
