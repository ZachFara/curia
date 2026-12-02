package main

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

// The Inbox (MIT-597): one list of everything that waits on the owner, most
// urgent first. It only reads; each row's buttons post to the handlers the
// other screens already have (/w/decision/answer, /w/review/approve,
// /w/review/changes, /code/perm, /code/unqueue) with back=/inbox.

func init() {
	registerWebScreen(webScreen{
		Name: "inbox", Path: "/inbox", Title: "Inbox", Order: 5, Tmpl: webTmpl("inbox"), Assets: []string{"inbox.css"},
		Page: webInbox, Panels: map[string]webData{"main": webInbox},
	})
}

// Ranks, most urgent first.
const (
	inboxPerm = iota
	inboxBlocking
	inboxReview
	inboxMessage
	inboxPR
	inboxRest
)

// inboxStuck is how long a queued message may wait before it counts as stuck.
const inboxStuck = 5 * time.Minute

type webInboxItem struct {
	Kind, Label, Title, Detail string
	Project, Who, WhoHref      string
	Age, Href                  string // Href opens the thing itself
	ID, Session, Head, Short   string // what the answer forms post
	Options                    []webDecisionOption
	Urgent                     bool
	rank                       int
	at                         time.Time
}

type webInboxPage struct {
	Items []webInboxItem
	Write bool // the answer forms are shown
	Code  bool // permission and message buttons need the Code routes
}

func webInbox(w *serveWeb, c *webCtx) (any, error) {
	items, err := w.inboxItems(c, true)
	return webInboxPage{Items: items, Write: c.Write, Code: w.Code}, err
}

// inboxWho names the session and project a row belongs to; each session is read once per page.
type inboxWho struct {
	st   *store.Store
	ctx  context.Context
	seen map[string]model.Session
}

func (l *inboxWho) of(it *webInboxItem, sessionID, repo string) {
	s, ok := l.seen[sessionID]
	if !ok && sessionID != "" {
		if got, found, err := l.st.GetSession(l.ctx, sessionID); err == nil && found {
			s, ok = got, true
			l.seen[sessionID] = s
		}
	}
	if ok {
		it.Who, it.WhoHref, it.Session = sessionLabel(s), "/code/"+url.PathEscape(s.ID), s.ID
		repo = cmp.Or(repo, s.Repo)
	}
	if repo != "" {
		it.Project = servewebText(filepath.Base(repo), 40)
	}
}

// inboxItems reads every kind. full adds the branch head an approval binds to;
// the header badge only counts, so it skips the git call.
func (w *serveWeb) inboxItems(c *webCtx, full bool) ([]webInboxItem, error) {
	l := &inboxWho{w.Store, c.Ctx, map[string]model.Session{}}
	var all []webInboxItem
	var errs []error
	for _, f := range []func(*serveWeb, *webCtx, *inboxWho, bool) ([]webInboxItem, error){inboxPerms, inboxDecisions, inboxReviews, inboxMessages, inboxPRs, inboxSessions} {
		it, err := f(w, c, l, full)
		all, errs = append(all, it...), append(errs, err)
	}
	slices.SortStableFunc(all, func(a, b webInboxItem) int { return cmp.Or(cmp.Compare(a.rank, b.rank), a.at.Compare(b.at)) })
	return all, errors.Join(errs...)
}

func inboxPerms(w *serveWeb, c *webCtx, l *inboxWho, _ bool) ([]webInboxItem, error) {
	ps, err := w.Store.PendingAppPermissions(c.Ctx, "")
	var out []webInboxItem
	for _, p := range ps {
		it := webInboxItem{
			Kind: "permission", Label: "Permission", Title: servewebText(p.ToolName, 60), Detail: servewebText(appPermSummary(p.Input), servewebTextLimit),
			ID: strconv.FormatInt(p.ID, 10), Age: ui.Age(p.CreatedAt, c.Now), Urgent: true, rank: inboxPerm, at: p.CreatedAt,
		}
		l.of(&it, p.SessionID, "")
		it.Href = it.WhoHref
		out = append(out, it)
	}
	return out, err
}

func inboxDecisions(w *serveWeb, c *webCtx, l *inboxWho, _ bool) ([]webInboxItem, error) {
	ds, err := w.Store.ListDecisions(c.Ctx, store.DecisionFilter{Statuses: []model.DecisionStatus{model.StatusOpen}})
	var out []webInboxItem
	for _, d := range ds {
		it := webInboxItem{
			Kind: "decision", Label: "Decision", Title: servewebText(d.Question, servewebTextLimit), ID: d.ID, Age: ui.Age(d.CreatedAt, c.Now),
			Href: "/decisions/" + url.PathEscape(d.ID), rank: inboxRest, at: d.CreatedAt,
		}
		if d.Mode == model.ModeBlocking {
			it.Urgent, it.rank, it.Detail = true, inboxBlocking, "The agent is waiting for this."
		} else {
			it.Detail = "The agent went ahead on an assumption. Confirm it or choose differently."
		}
		for _, o := range d.Options {
			it.Options = append(it.Options, webDecisionOption{Key: servewebText(o.Key, 20), Label: servewebText(o.Label, 60), Recommended: o.Key == d.Recommendation})
		}
		l.of(&it, d.SessionID, d.Repo)
		out = append(out, it)
	}
	return out, err
}

func inboxReviews(w *serveWeb, c *webCtx, l *inboxWho, full bool) ([]webInboxItem, error) {
	rs, err := w.Store.ListReviews(c.Ctx, store.ReviewFilter{Statuses: []model.ReviewStatus{model.ReviewPending}})
	var out []webInboxItem
	for _, r := range rs { // same rule as the Review list: a dropped task's review is not shown
		t, found, terr := w.Store.GetTask(c.Ctx, r.TaskID)
		if terr != nil || !found || t.Status == model.TaskDropped {
			err = cmp.Or(err, terr)
			continue
		}
		it := webInboxItem{
			Kind: "review", Label: "Review", Title: servewebText(t.Title, servewebTextLimit), Detail: servewebText(reviewsFirstLine(r.Summary), servewebTextLimit),
			ID: r.ID, Age: ui.Age(r.CreatedAt, c.Now), Href: "/review/" + url.PathEscape(r.ID), rank: inboxReview, at: r.CreatedAt,
		}
		if full {
			if head, herr := gitops.BranchHead(c.Ctx, t); herr == nil {
				it.Head, it.Short = head, head[:min(len(head), 8)]
			}
		}
		l.of(&it, r.SessionID, t.Repo)
		out = append(out, it)
	}
	return out, err
}

// inboxMessages are the owner's messages still queued after inboxStuck: the agent has not read them.
func inboxMessages(w *serveWeb, c *webCtx, l *inboxWho, _ bool) ([]webInboxItem, error) {
	ms, err := w.Store.ListMessages(c.Ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgQueued}})
	var out []webInboxItem
	for _, m := range ms {
		if m.Sender != model.SenderUser || c.Now.Sub(m.CreatedAt) < inboxStuck {
			continue
		}
		it := webInboxItem{
			Kind: "message", Label: "Message", Title: servewebText(m.Text, servewebTextLimit), Detail: "Queued. The agent has not read it.",
			ID: m.ID, Age: ui.Age(m.CreatedAt, c.Now), rank: inboxMessage, at: m.CreatedAt,
		}
		l.of(&it, m.TargetSession, m.TargetRepo)
		it.Href = it.WhoHref
		out = append(out, it)
	}
	return out, err
}

// inboxPRs are open pull requests whose checks failed or that conflict, read from the PRs
// screen's cache only: the inbox never waits on gh.
func inboxPRs(w *serveWeb, c *webCtx, _ *inboxWho, _ bool) ([]webInboxItem, error) {
	repos, err := prsRepos(c.Ctx, w.Store)
	var out []webInboxItem
	for _, repo := range repos {
		v, _ := webPRsCache.Load(repo)
		e, ok := v.(webPRCached)
		if !ok {
			continue
		}
		for _, p := range e.repo.Open {
			if p.Phase != "checks failed" && p.Phase != "conflicted" {
				continue
			}
			at, _ := time.Parse(time.RFC3339, p.updated)
			out = append(out, webInboxItem{
				Kind: "pr", Label: "Pull request", Title: "#" + strconv.Itoa(p.Number) + " " + p.Title, Detail: cmp.Or(p.Summary, p.Phase),
				Project: e.repo.Repo, Age: ui.Age(at, c.Now), Href: cmp.Or(p.URL, "/prs"), rank: inboxPR, at: at,
			})
		}
	}
	return out, err
}

// inboxSessions are live sessions that wait for the owner with no ticket or permission prompt behind them.
func inboxSessions(w *serveWeb, c *webCtx, l *inboxWho, _ bool) ([]webInboxItem, error) {
	ss, err := w.Store.ListSessions(c.Ctx, store.ListFilter{})
	perms, perr := w.Store.PendingAppPermissions(c.Ctx, "")
	var out []webInboxItem
	for _, s := range ss {
		if s.State != model.StateWaiting || slices.ContainsFunc(perms, func(p store.AppPermission) bool { return p.SessionID == s.ID }) {
			continue
		}
		it := webInboxItem{
			Kind: "session", Label: "Session", Title: sessionLabel(s) + " is waiting for you", Detail: servewebText(s.LastUpdate, servewebTextLimit),
			Age: ui.Age(s.UpdatedAt, c.Now), Href: "/code/" + url.PathEscape(s.ID), rank: inboxRest, at: s.UpdatedAt,
		}
		l.of(&it, s.ID, s.Repo)
		out = append(out, it)
	}
	return out, cmp.Or(err, perr)
}
