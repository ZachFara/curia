package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

// The friction tab of /charts: where the fleet loses time and what to do about it.
// Days are local days. Events live 7 days, so the last 7 days come from live
// activity and older days from store.Rollups (which have no loops or failing commands by name).
// shortcut: rollups are stored by UTC day, so an older day is drawn on the local day its UTC midnight falls on.

func init() {
	registerChartTab(chartTab{Key: "friction", Title: "Friction", Order: 20, Tmpl: "tab-friction", Build: frictionBuild})
}

const (
	frictionLive       = 7 * oneDay
	frictionBackCap    = 4 * time.Hour // shortcut: a sent-back review's rework is capped, the next review may be days later
	frictionRows       = 30
	frictionTopPrompts = 10
)

type frictionLink struct{ Label, Href string }

type frictionCell struct {
	Level                 int // 0 none, 1-4 heat
	Min, Ses, Title, Href string
}

type frictionRow struct {
	Label, Hint, Total, Cost string
	Fix                      frictionLink
	Cells                    []frictionCell
	Empty                    bool
	d                        time.Duration
}

type frictionPrompt struct {
	Tool, Pattern, Example, Rule, Last string
	Count, Sessions, Allowed, Denied   int
	Open                               string
}

type frictionLoop struct {
	Command, Session, Runs, Fails, Wasted, Cost, At string
	Href, TimelineHref                              string
	Failing                                         bool
	w                                               time.Duration
}

type frictionFail struct {
	Key, Example, Error, Last, Open string
	Count, Sessions                 int
}

type frictionView struct {
	Headline string
	Days     []string
	Rows     []frictionRow
	Prompts  []frictionPrompt // the top frictionTopPrompts
	More     []frictionPrompt // the rest, behind "show all"
	NPrompts int
	Loops    []frictionLoop
	Fails    []frictionFail
	Over7    bool // the window is longer than the events are kept
}

// fCell and fRow are a row of the map while it is built.
type fCell struct {
	d    time.Duration
	sess map[string]bool
	cost float64
}

type fRow struct {
	label, hint, fixLabel, fixDefault string
	cells                             []fCell
	fix                               map[string]time.Duration // link -> weight: the heaviest is the Fix link
	cost                              float64
	timeless                          bool // counts only, no minutes (cold cache)
}

type frictionBoard struct {
	f     chartFilter
	first time.Time
	rows  map[string]*fRow
	order []string
}

// frictionDay is the local midnight that starts t's local day.
func frictionDay(t time.Time) time.Time {
	y, m, d := t.Local().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// frictionIndex is the column of t: the whole local days from first (DST shifts a day by an hour, so round).
func frictionIndex(first, t time.Time) int {
	return int(math.Round(frictionDay(t).Sub(first).Hours() / 24))
}

func newFrictionBoard(f chartFilter) *frictionBoard {
	b := &frictionBoard{f: f, first: frictionDay(f.Since), rows: map[string]*fRow{}}
	n := frictionIndex(b.first, f.Now) + 1
	for _, r := range []fRow{
		{label: "Waiting for your answer", hint: "Sessions stopped until you replied, decided or reviewed.", fixLabel: "Answer from Inbox", fixDefault: "/inbox"},
		{label: "Permission prompts", hint: "Sessions stopped on an allow or deny question.", fixLabel: "Allow this", fixDefault: "#friction-perms"},
		{label: "Same failing command again", hint: "A command that failed three times or more in one turn.", fixLabel: "Open session"},
		{label: "Waiting on CI", hint: "Time spent watching checks run.", fixLabel: "Open session"},
		{label: "Sent back from review", hint: "Rework time after you asked for changes (at most 4 hours each).", fixLabel: "See review notes"},
		{label: "Cold cache rebuilds", hint: "Sessions whose prompt cache went cold; the cost is what a rebuild writes now.", fixLabel: "Open session", timeless: true},
	} {
		r.cells, r.fix = make([]fCell, n), map[string]time.Duration{}
		b.order = append(b.order, r.label)
		b.rows[r.label] = &r
	}
	return b
}

// add puts d of session sess on day at in the row, with href as a candidate for its Fix link.
func (b *frictionBoard) add(row string, at time.Time, sess string, d time.Duration, href string) {
	i := frictionIndex(b.first, at)
	r := b.rows[row]
	if i < 0 || i >= len(r.cells) {
		return
	}
	c := &r.cells[i]
	if c.sess == nil {
		c.sess = map[string]bool{}
	}
	c.d += d
	c.sess[sess] = true
	if href != "" {
		r.fix[href] += d + 1
	}
}

const (
	rowAnswer = "Waiting for your answer"
	rowPerm   = "Permission prompts"
	rowLoop   = "Same failing command again"
	rowCI     = "Waiting on CI"
	rowBack   = "Sent back from review"
	rowCache  = "Cold cache rebuilds"
)

func frictionBuild(ctx context.Context, w *serveWeb, f chartFilter) (any, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	sessions, err := w.Store.ListSessions(ctx, store.ListFilter{IncludeEnded: true})
	if err != nil {
		return nil, err
	}
	byID := frictionByID(sessions)
	liveSince := f.Since
	if f.Window > frictionLive {
		liveSince = f.Now.Add(-frictionLive)
	}
	items, err := activityItems(ctx, w.Store, f.Now, liveSince, activityRulesFor(cfg.Activity.Rules), max(cfg.Activity.IdleCap, time.Minute), cfg.Activity.TaskTypes, activityOpts{})
	if err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(it activityItem) bool { return !f.sessionWanted(it.s) })
	b := newFrictionBoard(f)
	b.addSpans(items)
	v := frictionView{Over7: f.Since.Before(liveSince)}
	if v.Over7 {
		var rolls []store.DayRollup
		if rolls, err = w.Store.Rollups(ctx, f.Since, liveSince); err != nil {
			return nil, err
		}
		b.addRollups(rolls)
	}
	evs, err := w.Store.ActivityEvents(ctx, liveSince, "")
	if err != nil {
		return nil, err
	}
	subs, err := w.Store.ListSubagents(ctx)
	if err != nil {
		return nil, err
	}
	if v.Loops, v.Fails, err = b.addEvents(ctx, w.Store, items, evs, subs, liveSince); err != nil {
		return nil, err
	}
	reviews, err := w.Store.ListReviews(ctx, store.ReviewFilter{})
	if err != nil {
		return nil, err
	}
	b.addReviews(reviews, byID)
	b.addCache(sessions)
	v.Rows, v.Headline = b.view()
	v.Days = b.dayLabels()
	if err = v.loadPrompts(ctx, w.Store, f, byID); err != nil {
		return nil, err
	}
	return v, nil
}

// loadPrompts fills the permission table: the top rows, and the rest behind "show all".
func (v *frictionView) loadPrompts(ctx context.Context, st *store.Store, f chartFilter, byID map[string]model.Session) error {
	all, err := frictionPrompts(ctx, st, f, byID)
	v.NPrompts = len(all)
	v.Prompts = all[:min(len(all), frictionTopPrompts)]
	v.More = all[len(v.Prompts):]
	return err
}

func frictionByID(sessions []model.Session) map[string]model.Session {
	m := map[string]model.Session{}
	for _, s := range sessions {
		m[s.ID] = s
	}
	return m
}

func (b *frictionBoard) addSpans(items []activityItem) {
	for _, it := range items {
		href := "/code/" + it.s.ID
		for _, sp := range it.t.Spans {
			d := sp.End.Sub(sp.Start)
			switch {
			case sp.Class == usage.ClassWaitingMe && sp.Why == usage.WaitPermission:
				b.add(rowPerm, sp.Start, it.s.ID, d, "")
			case sp.Class == usage.ClassWaitingMe:
				b.add(rowAnswer, sp.Start, it.s.ID, d, "")
			case sp.Class == usage.ClassCI:
				b.add(rowCI, sp.Start, it.s.ID, d, href)
			}
		}
	}
}

func (b *frictionBoard) addRollups(rolls []store.DayRollup) {
	for _, r := range rolls {
		f := b.f
		if (f.Project != "" && r.Repo != f.Project) || (f.Model != "" && r.Model != f.Model) || (f.Kind != "" && r.Kind != f.Kind) {
			continue
		}
		at := r.Day
		secs := func(n int) time.Duration { return time.Duration(n) * time.Second }
		if n := r.Seconds[usage.ClassWaitingMe] - r.WaitPermission; n > 0 {
			b.add(rowAnswer, at, r.SessionID, secs(n), "")
		}
		if r.WaitPermission > 0 {
			b.add(rowPerm, at, r.SessionID, secs(r.WaitPermission), "")
		}
		if n := r.Seconds[usage.ClassCI]; n > 0 {
			b.add(rowCI, at, r.SessionID, secs(n), "/code/"+r.SessionID)
		}
	}
}

// addEvents finds the loops and the failures of the wanted sessions. Only a loop that failed is friction (a repeat
// that passed is not); its cost is the session's cost growth over the loop.
func (b *frictionBoard) addEvents(ctx context.Context, st *store.Store, items []activityItem, evs map[string][]usage.ActivityEvent, subs map[string][]model.Subagent, since time.Time) ([]frictionLoop, []frictionFail, error) {
	var loops []frictionLoop
	for _, it := range items {
		es := evs[it.s.ID]
		attributeAgents(es, it.s, subs[it.s.ID], since)
		href := "/code/" + it.s.ID
		for _, l := range usage.LoopRuns(es) {
			if !l.Failing {
				continue
			}
			cost, err := st.SessionCostBetween(ctx, it.s.ID, l.First, l.Last)
			if err != nil {
				return nil, nil, err
			}
			loops = append(loops, frictionLoop{
				Command: servewebText(store.BashCommand(l.Command), 60), Session: sessionLabelAt(it.s), Runs: fmt.Sprint(l.Count), Fails: fmt.Sprint(l.Fails),
				Wasted: usage.ActivityDuration(l.Wasted), Cost: fmt.Sprintf("$%.2f", cost), At: l.First.Local().Format("Mon 15:04"), Href: href,
				TimelineHref: frictionTimeline(b.f, l.First, b.f.Now), Failing: l.Failing, w: l.Wasted,
			})
			b.add(rowLoop, l.First, it.s.ID, l.Wasted, href)
		}
	}
	slices.SortFunc(loops, func(a, c frictionLoop) int { return cmp.Compare(c.w, a.w) })
	return loops[:min(len(loops), frictionRows)], frictionFailures(items, evs), nil
}

// frictionFailures groups the failed Bash calls of the wanted sessions by kind (FailureClass): how many, in how many
// sessions, the latest one, and the kind's most common error text.
func frictionFailures(items []activityItem, evs map[string][]usage.ActivityEvent) []frictionFail {
	fails := map[string]*frictionFail{}
	failSess := map[string]map[string]bool{}
	failErr := map[string]map[string]int{}
	failAt := map[string]time.Time{}
	for _, it := range items {
		href := "/code/" + it.s.ID
		for _, fc := range usage.FailedCommands(evs[it.s.ID]) {
			k, reason := usage.FailureClass(fc.Command), fc.Reason
			if strings.HasPrefix(reason, worktreeBlock) {
				k, reason = "left its worktree", "Claude Code blocked a command outside the agent's worktree"
			}
			if k == "" {
				continue
			}
			g := fails[k]
			if g == nil {
				g, failSess[k], failErr[k] = &frictionFail{Key: k, Example: fc.Command}, map[string]bool{}, map[string]int{}
				fails[k] = g
			}
			g.Count++
			failSess[k][it.s.ID] = true
			failErr[k][frictionErrorKey(reason)]++
			if fc.At.After(failAt[k]) {
				failAt[k], g.Open, g.Example = fc.At, href, fc.Command
			}
		}
	}
	var fl []frictionFail
	for k, g := range fails {
		g.Sessions, g.Last, g.Error = len(failSess[k]), failAt[k].Local().Format("Mon 15:04"), topCount(failErr[k])
		fl = append(fl, *g)
	}
	slices.SortFunc(fl, func(a, c frictionFail) int {
		return cmp.Or(cmp.Compare(c.Count, a.Count), strings.Compare(a.Key, c.Key))
	})
	return fl[:min(len(fl), frictionRows)]
}

// frictionErrorKey is an error text with its digits dropped, so "exit 2" and "exit 1" are one error.
// worktreeBlock starts the error Claude Code gives a worktree-isolated sub-agent whose command reached outside it.
const worktreeBlock = "This agent is isolated in the worktree"

func frictionErrorKey(reason string) string {
	s := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) || unicode.Is(unicode.So, r) || (r >= 0x2500 && r <= 0x259f) { // digits, emoji, box drawing (hook banners)
			return -1
		}
		return r
	}, reason)), " ")
	if s == "" {
		return "no error text"
	}
	return servewebText(s, 80)
}

// topCount is the key with the highest count; a tie goes to the smaller key.
func topCount(m map[string]int) string {
	best, bn := "", 0
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if m[k] > bn {
			best, bn = k, m[k]
		}
	}
	return best
}

// addReviews counts each change request in the window; its lost time runs to the task's next review.
func (b *frictionBoard) addReviews(reviews []model.Review, byID map[string]model.Session) {
	next := map[string]time.Time{} // review n -> created time of the next review of the task
	last := map[string]model.Review{}
	for _, r := range reviews { // by n, oldest first
		if p, ok := last[r.TaskID]; ok {
			next[fmt.Sprint(p.N)] = r.CreatedAt
		}
		last[r.TaskID] = r
	}
	for _, r := range reviews {
		s, ok := byID[r.SessionID]
		if r.Status != model.ReviewChanges || r.ClosedAt.Before(b.f.Since) || (ok && !b.f.sessionWanted(s)) || (!ok && (b.f.Project != "" || b.f.Model != "" || b.f.Kind != "")) {
			continue
		}
		var d time.Duration
		if n, ok := next[fmt.Sprint(r.N)]; ok && n.After(r.ClosedAt) {
			d = min(n.Sub(r.ClosedAt), frictionBackCap)
		}
		b.add(rowBack, r.ClosedAt, r.SessionID, d, "/review/"+r.ID)
	}
}

// addCache counts the sessions whose cache is cold now and would cost money to rebuild.
func (b *frictionBoard) addCache(sessions []model.Session) {
	for _, s := range sessions {
		if !b.f.sessionWanted(s) || s.CacheRebuildUSD <= 0 || s.CacheExpiresAt.IsZero() || s.CacheExpiresAt.After(b.f.Now) || s.CacheExpiresAt.Before(b.f.Since) {
			continue
		}
		b.add(rowCache, s.CacheExpiresAt, s.ID, 0, "/code/"+s.ID)
		i := frictionIndex(b.first, s.CacheExpiresAt)
		if i >= 0 && i < len(b.rows[rowCache].cells) {
			b.rows[rowCache].cells[i].cost += s.CacheRebuildUSD
			b.rows[rowCache].cost += s.CacheRebuildUSD
		}
	}
}

func (b *frictionBoard) dayLabels() []string {
	out := make([]string, len(b.rows[rowAnswer].cells))
	for i := range out {
		out[i] = b.first.AddDate(0, 0, i).Format("Mon 2")
	}
	return out
}

// frictionTimeline is the Audit page for a day: today is the last 24 hours, an earlier day the last 7 days.
func frictionTimeline(f chartFilter, day, now time.Time) string {
	q := url.Values{"since": {"7d"}}
	if frictionDay(day).Equal(frictionDay(now)) {
		q.Set("since", "24h")
	}
	if f.Project != "" {
		q.Set("project", f.Project)
	}
	return "/timeline?" + q.Encode()
}

func (b *frictionBoard) view() ([]frictionRow, string) {
	var rows []frictionRow
	var total, perm time.Duration
	for _, name := range b.order {
		row := b.row(b.rows[name])
		if !b.rows[name].timeless {
			total += row.d
		}
		if name == rowPerm {
			perm = row.d
		}
		rows = append(rows, row)
	}
	return rows, frictionHeadline(b.f, total, perm)
}

// row is one row of the map as drawn: heat per day, scaled to the row's busiest day.
func (b *frictionBoard) row(r *fRow) frictionRow {
	row := frictionRow{Label: r.label, Hint: r.hint, Fix: frictionLink{r.fixLabel, r.fixDefault}, Empty: true}
	if href := topKey(r.fix); href != "" {
		row.Fix.Href = href
	}
	var peak float64
	for _, c := range r.cells {
		row.d += c.d
		peak = max(peak, float64(c.d), float64(len(c.sess)))
	}
	for i, c := range r.cells {
		day := b.first.AddDate(0, 0, i)
		cell := frictionCell{Href: frictionTimeline(b.f, day, b.f.Now)}
		// A minutes cell that would read 0m is not time, so it is not shaded (MIT-636).
		if len(c.sess) > 0 && (r.timeless || c.d >= 30*time.Second) {
			cell = frictionHeat(cell, c, day, peak, r.timeless)
			row.Empty = false
		}
		row.Cells = append(row.Cells, cell)
	}
	row.Total = usage.ActivityDuration(row.d)
	if r.timeless || row.Empty {
		row.Total = "–"
	}
	if r.timeless && r.cost > 0 {
		row.Cost = fmt.Sprintf("$%.2f", r.cost)
	}
	return row
}

func frictionHeat(cell frictionCell, c fCell, day time.Time, peak float64, timeless bool) frictionCell {
	v := float64(c.d)
	if timeless {
		v = float64(len(c.sess))
	}
	cell.Level = 1 + min(3, int(3.999*v/peak))
	cell.Min, cell.Ses = usage.ActivityDuration(c.d), fmt.Sprint(len(c.sess))
	cell.Title = fmt.Sprintf("%s: %s, %d session(s)", day.Format("Mon 2 Jan"), cell.Min, len(c.sess))
	if timeless {
		cell.Min = fmt.Sprintf("$%.2f", c.cost)
		cell.Title = fmt.Sprintf("%s: %d session(s), $%.2f to rebuild", day.Format("Mon 2 Jan"), len(c.sess), c.cost)
	}
	return cell
}

func topKey(m map[string]time.Duration) string {
	best, bw := "", time.Duration(-1)
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if m[k] > bw {
			best, bw = k, m[k]
		}
	}
	return best
}

func frictionHeadline(f chartFilter, total, perm time.Duration) string {
	if total < time.Minute {
		return "Nothing lost to friction in the " + f.Span() + "."
	}
	return fmt.Sprintf("%s lost to friction in the %s. %s of it (%d%%) was permission prompts, which an allow rule removes in one click.",
		usage.ActivityDuration(total), f.Span(), usage.ActivityDuration(perm), int(100*perm/total))
}

// frictionPrompts groups the terminal prompts and the app sessions' asks of the wanted sessions.
func frictionPrompts(ctx context.Context, st *store.Store, f chartFilter, byID map[string]model.Session) ([]frictionPrompt, error) {
	ps, err := st.PermissionPrompts(ctx, f.Since)
	if err != nil {
		return nil, err
	}
	apps, err := st.AppPermissionsSince(ctx, f.Since)
	if err != nil {
		return nil, err
	}
	for _, a := range apps {
		p := store.PermissionPrompt{SessionID: a.SessionID, Tool: a.ToolName, Summary: appPermSummary(a.Input), At: a.CreatedAt}
		switch a.Status {
		case "allow":
			p.Outcome = store.PromptAllowed
		case "deny":
			p.Outcome = store.PromptDenied
		}
		ps = append(ps, p)
	}
	ps = slices.DeleteFunc(ps, func(p store.PermissionPrompt) bool {
		s, ok := byID[p.SessionID]
		return !ok || !f.sessionWanted(s)
	})
	slices.SortStableFunc(ps, func(a, c store.PermissionPrompt) int { return c.At.Compare(a.At) })
	var out []frictionPrompt
	for _, g := range store.GroupPermissionPrompts(ps) {
		out = append(out, frictionPrompt{
			Tool: g.Tool, Pattern: g.Pattern, Example: g.Example, Rule: permissionRule(g.Tool, g.Pattern), Last: g.Last.Local().Format("Mon 15:04"),
			Count: g.Count, Sessions: g.Sessions, Allowed: g.Allowed, Denied: g.Denied, Open: "/code/" + g.LastSession,
		})
	}
	return out[:min(len(out), frictionRows)], nil
}

// permissionRule is the Claude Code allow rule that stops a kind of prompt, to copy into permissions.allow.
func permissionRule(tool, pattern string) string {
	switch {
	case tool == "Bash":
		return "Bash(" + pattern + ":*)"
	case tool == "WebFetch" && !strings.Contains(pattern, "/"):
		return "WebFetch(domain:" + pattern + ")"
	case slices.Contains([]string{"Read", "Edit", "Write", "MultiEdit"}, tool) && strings.HasPrefix(pattern, "/"):
		return tool + "(" + strings.TrimSuffix(pattern, "/") + "/**)"
	}
	return tool
}
