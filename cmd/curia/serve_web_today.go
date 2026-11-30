package main

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/fleet"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/ui"
)

func init() {
	registerWebScreen(webScreen{
		Name: "today", Path: "/", Title: "Today", Order: 10, Tmpl: webTmpl("today"),
		Page: webToday, Panels: map[string]webData{"main": webToday},
		Writes: map[string]webWrite{"dismiss": {Prepare: webTodayPrepareDismiss, Run: webTodayRunDismiss}},
	})
}

type servewebTodayRow struct{ ID, Title, Repo, Status, Href string }

type servewebTodaySection struct {
	Heading string
	Rows    []servewebTodayRow
	Count   int // all the section's items; Rows may be capped
	More    int // items left out of Rows, shown as a link to the board
	Note    string
}

// servewebTodayNext caps Up next: Today is a glance, the board holds the rest.
const servewebTodayNext = 8

// servewebAwayGap is how long a device must stay away before Today greets it with the card.
const servewebAwayGap = 8 * time.Hour

// servewebVisit is what Today remembers of one device. shortcut: in memory, so
// a restart of `curia serve` forgets it (no card for that one visit); upgrade
// to a stored last-visit time if that matters.
type servewebVisit struct {
	last, from, until time.Time // the last visit; the gap card's window start and expiry
}

var (
	servewebVisitsMu sync.Mutex
	servewebVisits   = map[string]servewebVisit{}
)

// servewebTodayCard is the "While you were away" card: the text `curia back` prints.
type servewebTodayCard struct{ ID, Text string }

type servewebToday struct {
	Card     *servewebTodayCard
	Sections []servewebTodaySection
}

// webToday shows the lists of `curia task today`, built by the same
// taskTodayOf, and the agents' own work (live sessions, sessions ended since
// yesterday: most sessions have no task); a row links to its pull request,
// else to its session. A card on top sums up an away period or a long gap.
// Merged PRs and finished reviews are the done tasks; Cairn closures are not
// in the store, so they are not shown.
func webToday(w *serveWeb, c *webCtx) (any, error) {
	card, cerr := webTodayCard(w, c)
	cards, err := taskCards(c.Ctx, w.Store, c.Now)
	l := taskTodayOf(cards, c.Now.Add(-servewebSince))
	agents, aerr := webTodayAgents(w, c)
	out := []servewebTodaySection{agents[0]} // what is running comes first
	for _, s := range []struct {
		head  string
		cards []task.Card
	}{{"In progress", l.inProgress}, {"Up next", l.upNext}, {"Done since yesterday", l.doneSince}} {
		limit := servewebColumnCap
		if s.head == "Up next" {
			limit = servewebTodayNext
		}
		sec := servewebTodaySection{Heading: s.head, Count: len(s.cards), More: max(0, len(s.cards)-limit)}
		for _, k := range s.cards[:min(len(s.cards), limit)] {
			href := ""
			if u := k.Review.PRURL; strings.HasPrefix(u, "https://") {
				href = servewebText(u, 300)
			} else if len(k.Sessions) > 0 {
				href = "/sessions#s-" + servewebText(k.Sessions[0].ID, 80)
			}
			sec.Rows = append(sec.Rows, servewebTodayRow{
				servewebText(k.Task.ID, 20), servewebText(k.Task.Title, servewebTextLimit),
				servewebText(filepath.Base(k.Task.Repo), 40), string(k.Status), href,
			})
		}
		out = append(out, sec)
	}
	return servewebToday{card, append(out, agents[1])}, errors.Join(err, aerr, cerr)
}

// webTodayAgents lists the agents working now and those that ended since yesterday.
func webTodayAgents(w *serveWeb, c *webCtx) ([]servewebTodaySection, error) {
	ss, err := w.Store.ListSessions(c.Ctx, store.ListFilter{IncludeEnded: true})
	now, done := servewebTodaySection{Heading: "Agents now"}, servewebTodaySection{Heading: "Agents finished since yesterday"}
	var longest *model.Session // the owner's item waiting longest (MIT-462)
	for i := range ss {
		if servewebNeedsYou(ss[i]) && (longest == nil || ss[i].UpdatedAt.Before(longest.UpdatedAt)) {
			longest = &ss[i]
		}
	}
	if longest != nil {
		now.Note = servewebText("Longest wait: "+sessionLabel(*longest)+", waiting "+ui.Age(longest.UpdatedAt, c.Now), 160)
	}
	for _, s := range fleet.RecentFirst(ss) {
		sec := &now
		switch {
		case s.State == model.StateEnded && !s.UpdatedAt.Before(c.Now.Add(-servewebSince)):
			sec = &done
		case s.State != model.StateWorking && s.State != model.StateWaiting && s.State != model.StateNeedsDecision:
			continue
		}
		if len(sec.Rows) < servewebColumnCap {
			_, label := ui.SessionGlyph(s)
			title := s.TaskID
			if title == "" { // no Curia task: the session's own last update says what it does
				title = s.LastUpdate
			}
			sec.Rows = append(sec.Rows, servewebTodayRow{
				sessionLabel(s), servewebText(title, servewebTextLimit), servewebText(ui.RepoName(s.Repo)+branchAt(s.Branch), 80), label,
				"/session/" + url.PathEscape(s.ID),
			})
		}
	}
	now.Count, done.Count = len(now.Rows), len(done.Rows)
	return []servewebTodaySection{now, done}, err
}

// webTodayCard is the card to show: the ended away period the user has not
// seen (the text `curia back` prints, from the same awaySummary), else, after
// a gap of servewebAwayGap since the device's last visit, the same summary of
// the gap. It marks nothing seen; dismissing does.
func webTodayCard(w *serveWeb, c *webCtx) (*servewebTodayCard, error) {
	run, ok, err := w.Store.UnshownAway(c.Ctx)
	if err != nil {
		return nil, err
	}
	if ok {
		if run.Summary == "" {
			if err = awayFinish(c.Ctx, w.Store, &run); err != nil {
				return nil, err
			}
		}
		return &servewebTodayCard{"away", run.Summary}, nil
	}
	servewebVisitsMu.Lock()
	v := servewebVisits[c.Device]
	if !v.last.IsZero() && c.Now.Sub(v.last) >= servewebAwayGap {
		v.from, v.until = v.last, c.Now.Add(time.Hour)
	}
	v.last = c.Now
	servewebVisits[c.Device] = v
	servewebVisitsMu.Unlock()
	if v.from.IsZero() || !c.Now.Before(v.until) {
		return nil, nil
	}
	text, err := awaySummary(c.Ctx, w.Store, store.AwayRun{StartedAt: v.from, EndedAt: c.Now, EndsAt: c.Now.Add(time.Nanosecond)})
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	// The first line names an away period and the last says how modes were restored: neither fits a plain gap.
	return &servewebTodayCard{"gap", "Since your last visit, " + v.from.Local().Format("2006-01-02 15:04") + ".\n" + strings.Join(lines[1:len(lines)-1], "\n") + "\n"}, nil
}

func webTodayPrepareDismiss(_ *serveWeb, _ *webCtx, f url.Values) (string, error) {
	if id := f.Get("id"); id != "away" && id != "gap" {
		return "", errors.New("nothing to dismiss")
	}
	return "Hide the While you were away card", nil
}

// webTodayRunDismiss marks the away period seen (as `curia back` does) or forgets the gap.
func webTodayRunDismiss(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	if f.Get("id") == "gap" {
		servewebVisitsMu.Lock()
		v := servewebVisits[c.Device]
		v.from = time.Time{}
		servewebVisits[c.Device] = v
		servewebVisitsMu.Unlock()
		return "Card hidden", nil
	}
	run, ok, err := w.Store.UnshownAway(c.Ctx)
	if err == nil && ok {
		err = w.Store.MarkAwayShown(c.Ctx, run.ID, c.Now)
	}
	return "Card hidden", err
}
