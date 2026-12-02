package main

import (
	"fmt"
	"net/url"

	"github.com/ZachFara/curia/internal/fleet"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/ui"
)

// Jump (MIT-460): bring a session's tmux window forward, as `curia next` does.
// It is a held write because the framework runs every new POST through the
// held flow (serve_web_hold.go); it changes only which window the attached
// client shows. The Back of the confirm page is "/", since a screen with a
// {id} path has no page of its own.
func init() {
	registerWebScreen(webScreen{
		Name: "jump", Path: "/jump/{id}", Title: "Jump", Tmpl: `{{define "body"}}{{end}}`,
		Off:    func(*serveWeb) bool { return true }, // no page and no nav entry; only the write
		Page:   func(*serveWeb, *webCtx) (any, error) { return nil, errWebNotFound },
		Writes: map[string]webWrite{"switch": {Prepare: jumpPrepare, Run: jumpRun}},
	})
}

// jumpSession is the session the form names, when its window is live on this
// tmux server; otherwise the reason it cannot be jumped to.
func jumpSession(w *serveWeb, c *webCtx, form url.Values) (model.Session, error) {
	s, found, err := w.Store.GetSession(c.Ctx, form.Get("session"))
	if err != nil {
		return model.Session{}, err
	}
	if !found {
		return model.Session{}, fmt.Errorf("no such session")
	}
	panes, err := w.Tmux.ListPanes(c.Ctx)
	if err != nil {
		return model.Session{}, err
	}
	switch {
	case s.Pane == "" || fleet.Gone(panes, s):
		return model.Session{}, fmt.Errorf("session %s has no live window", s.ID)
	case fleet.OtherServer(panes, s):
		return model.Session{}, fmt.Errorf("session %s runs on another tmux server", s.ID)
	}
	return s, nil
}

func jumpLabel(s model.Session) string {
	if s.Pane == "" { // a session with no pane (Claude app, outside tmux) has no window to name
		return servewebText(sessionLabel(s), 120)
	}
	return servewebText(ui.RepoName(s.Repo)+branchAt(s.Branch)+" (window "+s.Pane+")", 120)
}

func jumpPrepare(w *serveWeb, c *webCtx, form url.Values) (string, error) {
	s, err := jumpSession(w, c, form)
	if err != nil {
		return "", err
	}
	return "Bring the attached tmux window forward to " + jumpLabel(s) + ".", nil
}

// jumpRun switches the attached client; with no client attached tmux refuses,
// and the page says so instead of an error.
func jumpRun(w *serveWeb, c *webCtx, form url.Values) (string, error) {
	s, err := jumpSession(w, c, form)
	if err != nil {
		return "", err
	}
	if err := w.Tmux.SwitchTo(c.Ctx, s.Pane); err != nil {
		w.Log.Info("serve: jump not switched", "err", sanitize.Line(err.Error(), 200))
		return "No tmux client is attached, so nothing was switched.", nil
	}
	return "Brought " + jumpLabel(s) + " forward.", nil
}
