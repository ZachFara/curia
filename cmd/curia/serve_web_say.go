package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/ZachFara/curia/internal/lifecycle"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/route"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

// The Talk page: type to one agent, or start a new session in a repository. A
// message's send and confirm still use the flat /say/* routes in
// serve_web_write.go (their tests pin them), not the generic /w/ store, because
// a held message lives in the messages table; starting a session is a /w/ write.
// The page is there with serve.web_write off too, its forms disabled.
func init() {
	registerWebScreen(webScreen{
		Name: "say", Path: "/say", Title: "Talk", Order: 15, Tmpl: webTmpl("say"),
		Page:   func(w *serveWeb, c *webCtx) (any, error) { return w.sayPage(c.Ctx, c.Now) },
		Writes: map[string]webWrite{"start": {Prepare: webSayStartPrepare, Run: webSayStartRun}},
	})
}

type servewebSay struct {
	Targets []servewebTarget
	Repos   []servewebTarget
	Held    []servewebHeld
}

// webSayRepo is the repository path of a "repo:<path>" candidate the form names.
func webSayRepo(ctx context.Context, w *serveWeb, ref string, now time.Time) (string, error) {
	cands, _, err := sayCandidates(ctx, w.Store, now)
	if err != nil {
		return "", err
	}
	for _, c := range cands {
		if c.Type == route.TargetRepo && c.Ref == ref {
			return c.Repo, nil
		}
	}
	return "", errors.New("that is not a repository Curia knows")
}

func webSayStartPrepare(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	repo, err := webSayRepo(c.Ctx, w, f.Get("repo"), c.Now)
	if err != nil {
		return "", err
	}
	text, err := message.Normalize(f.Get("text"))
	if err != nil {
		return "", sayTextError()
	}
	return "Start a new agent in " + filepath.Base(repo) + " with this first prompt: " + text, nil
}

// webSayStartRun is the new-session path of `curia say`, without waiting for
// the agent's first hook (a web request must not hang).
func webSayStartRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	repo, err := webSayRepo(c.Ctx, w, f.Get("repo"), c.Now)
	if err != nil {
		return "", err
	}
	text, err := message.Normalize(f.Get("text"))
	if err != nil {
		return "", sayTextError()
	}
	m := sayPlanRow(sayPlan{}, text, model.KindSession, model.MsgQueued, model.RoutedManual, c.Now)
	m.TargetRepo = repo
	m, err = w.Store.CreateMessage(c.Ctx, m)
	if err != nil {
		return "", err
	}
	pane, _, err := lifecycle.SpawnSession(c.Ctx, w.Store, w.Tmux, m, 0)
	if err != nil {
		_, _ = w.Store.CancelMessage(c.Ctx, m.ID)
		return "", fmt.Errorf("no window was opened: %w", err)
	}
	if _, err = w.Store.ApplyMessage(c.Ctx, m.ID, pane.ID, c.Now); err != nil {
		return "", err
	}
	return m.ID + " started an agent in a new window (" + pane.ID + ")", nil
}

// sayPage is the compose form and the held messages waiting for a confirmation.
func (w *serveWeb) sayPage(ctx context.Context, now time.Time) (servewebSay, error) {
	var p servewebSay
	cands, _, err := sayCandidates(ctx, w.Store, now)
	if err != nil {
		return p, err
	}
	labels := map[string]string{}
	for _, c := range cands {
		if c.Type == route.TargetRepo {
			p.Repos = append(p.Repos, servewebTarget{c.Ref, servewebText(c.Label, servewebTextLimit)})
		}
		if c.Type == route.TargetSession || c.Type == route.TargetTask {
			l := c.Label
			if c.Type == route.TargetSession { // repo@branch and the state, as the sessions page shows them
				l = fmt.Sprintf("%s@%s · %s", filepath.Base(c.Repo), c.Session.Branch, c.Session.State)
			}
			p.Targets = append(p.Targets, servewebTarget{c.Ref, servewebText(l, servewebTextLimit)})
			labels[c.Ref] = servewebText(l, servewebTextLimit)
		}
	}
	held, err := w.Store.ListMessages(ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgHeld}})
	for _, m := range held {
		if m.Sender != model.SenderUser || !now.Before(m.HoldUntil) {
			continue
		}
		to := "session:" + m.TargetSession
		p.Held = append(p.Held, servewebHeld{servewebText(m.ID, 20), labels[to], ui.Cell(sanitize.Line(m.Text, message.MaxText))})
	}
	return p, err
}
