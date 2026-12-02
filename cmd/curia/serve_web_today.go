package main

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/transcript"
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
	Solo    string // the repo every row shares: its column is hidden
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
type servewebTodayCard = todayCard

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
	info, err := todayData(c.Ctx, w.Store, c.Now)
	l := info.Lists
	agents, aerr := webTodayAgents(c.Ctx, w.Store, info, c.Now)
	if aerr != nil {
		return nil, errors.Join(err, cerr, aerr)
	}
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
	out = append(out, agents[1])
	for i := range out {
		out[i].Solo = webSoloRepo(out[i].Rows)
	}
	return servewebToday{card, out}, errors.Join(err, cerr)
}

// webTodayTitle is the title of a session's row: its task's title, else the first line of the
// last prompt its user typed. Never the last tool call, which is a raw command with paths.
func webTodayTitle(ctx context.Context, st *store.Store, s model.Session) (string, error) {
	if s.TaskID != "" {
		t, ok, err := st.GetTask(ctx, s.TaskID)
		if err != nil || ok {
			return t.Title, err
		}
	}
	return webTodayPrompt(s.TranscriptPath)
}

// webTodayPrompt is the first line of the last prompt the user typed in the transcript, "" when
// there is none (or no transcript). System turns and the summary Claude Code writes after
// compacting are not typed prompts.
func webTodayPrompt(path string) (string, error) {
	w, err := transcript.Chat(path, 0, 40)
	for i := len(w.Entries) - 1; i >= 0; i-- {
		e := w.Entries[i]
		if e.Kind == "user" && !message.SystemTurn(e.Text) && !strings.HasPrefix(e.Text, "This session is being continued from a previous conversation") {
			return transcript.FirstLine(e.Text), err
		}
	}
	return "", err
}

// webTodayAgents lists the agents working now and those that ended since yesterday.
func webTodayAgents(ctx context.Context, st *store.Store, info todayInfo, now time.Time) ([]servewebTodaySection, error) {
	cur, done := servewebTodaySection{Heading: "Agents now"}, servewebTodaySection{Heading: "Agents finished since yesterday"}
	if info.Longest != nil {
		cur.Note = servewebText("Longest wait: "+sessionLabel(*info.Longest)+", waiting "+ui.Age(info.Longest.UpdatedAt, now), 160)
	}
	for _, g := range []struct {
		sec *servewebTodaySection
		ss  []model.Session
	}{{&cur, info.Working}, {&done, info.Ended}} {
		for _, s := range g.ss[:min(len(g.ss), servewebColumnCap)] {
			_, label := ui.SessionGlyph(s)
			title, err := webTodayTitle(ctx, st, s)
			if err != nil {
				return nil, err
			}
			g.sec.Rows = append(g.sec.Rows, servewebTodayRow{
				sessionLabel(s), servewebText(title, servewebTextLimit), servewebText(ui.RepoName(s.Repo)+branchAt(s.Branch), 80), label,
				"/session/" + url.PathEscape(s.ID),
			})
		}
		g.sec.Count = len(g.sec.Rows)
	}
	return []servewebTodaySection{cur, done}, nil
}

// webTodayCard is the card to show: the ended away period the user has not
// seen, else, after a gap of servewebAwayGap since the device's last visit,
// the summary of the gap. It marks nothing seen; dismissing does.
func webTodayCard(w *serveWeb, c *webCtx) (*servewebTodayCard, error) {
	if card, err := todayAwayCard(c.Ctx, w.Store); err != nil || card != nil {
		return card, err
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
	return todayGapCard(c.Ctx, w.Store, v.from, c.Now)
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

// webSoloRepo is the repo all rows share, or "" when they differ or there are none.
func webSoloRepo(rows []servewebTodayRow) string {
	if len(rows) == 0 || slices.ContainsFunc(rows, func(r servewebTodayRow) bool { return r.Repo != rows[0].Repo }) {
		return ""
	}
	return rows[0].Repo
}
