package main

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/ZachFara/curia/internal/fleet"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

// End a session (held write): an app session's child is stopped, a terminal
// session's pane gets its shell back (Claude stops, the pane stays), and a
// session Curia cannot stop is only taken off the list. Like Jump it has an
// {id} path, so the confirm page's Back is "/" unless the form names a Code page.
func init() {
	registerWebScreen(webScreen{
		Name: "endsession", Path: "/endsession/{id}", Title: "End session", Tmpl: `{{define "body"}}{{end}}`,
		Off:    func(*serveWeb) bool { return true },
		Page:   func(*serveWeb, *webCtx) (any, error) { return nil, errWebNotFound },
		Writes: map[string]webWrite{"end": {Prepare: endPrepare, Run: endRun}},
	})
}

const endReason = "stopped_by_owner"

// endLabel is the button word for s: "End session" when Curia can stop it, else "Remove from list".
func endLabel(s model.Session) string {
	if s.Kind == model.SessionKindApp || (s.Pane != "" && s.State != model.StateStale) {
		return "End session"
	}
	return "Remove from list"
}

type endPlan struct {
	s        model.Session
	how      string // "app", "pane" or "mark"
	text     string
	working  bool // refused unless the form says force
	finished bool // already ended: nothing to do
}

// endPlans checks the form (1 to skillMaxSessions distinct sessions) and says what ending each does.
func (w *serveWeb) endPlans(c *webCtx, f url.Values) ([]endPlan, error) {
	var ids []string
	for _, id := range f["session"] {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > skillMaxSessions {
		return nil, fmt.Errorf("choose 1 to %d sessions", skillMaxSessions)
	}
	var panes []tmux.Pane
	if w.Tmux != nil {
		panes, _ = w.Tmux.ListPanes(c.Ctx) // no panes: terminal sessions are only removed from the list
	}
	var plans []endPlan
	for _, id := range ids {
		s, found, err := w.Store.GetSession(c.Ctx, id)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errors.New("no such session")
		}
		plans = append(plans, endPlanFor(s, panes))
	}
	return plans, nil
}

func endPlanFor(s model.Session, panes []tmux.Pane) endPlan {
	p := endPlan{s: s, working: s.State == model.StateWorking}
	name := jumpLabel(s)
	switch {
	case s.State == model.StateEnded:
		p.finished, p.text = true, name+" has already ended."
	case s.Kind == model.SessionKindApp:
		p.how, p.text = "app", "Stop the app session "+name+" and take it off the list."
	case s.Pane != "" && s.State != model.StateStale && !fleet.Gone(panes, s) && !fleet.OtherServer(panes, s):
		p.how, p.text = "pane", "Stop Claude in tmux pane "+s.Pane+" of "+name+". The pane stays, with a shell in its folder. The session leaves the list."
	default:
		p.how, p.text = "mark", "Remove "+name+" from the list. Curia cannot stop it, so if it still runs it shows again on its next event."
	}
	if p.working && !p.finished {
		p.text += " It is working right now, so it is left alone unless you press End anyway."
	}
	return p
}

func endPrepare(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	plans, err := w.endPlans(c, f)
	if err != nil {
		return "", err
	}
	var texts []string
	for _, p := range plans {
		texts = append(texts, p.text)
	}
	return strings.Join(texts, " "), nil
}

// endWorking is true when the form names a session that is working and not yet forced: the confirm page then offers End anyway.
func (w *serveWeb) endWorking(c *webCtx, f url.Values) bool {
	plans, err := w.endPlans(c, f)
	return err == nil && f.Get("force") != "1" && slices.ContainsFunc(plans, func(p endPlan) bool { return p.working && !p.finished })
}

func endRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	plans, err := w.endPlans(c, f)
	if err != nil {
		return "", err
	}
	var done, skipped []string
	for _, p := range plans {
		if p.finished {
			continue
		}
		if p.working && f.Get("force") != "1" {
			skipped = append(skipped, jumpLabel(p.s))
			continue
		}
		switch p.how {
		case "app":
			if w.Apps != nil {
				w.Apps.Stop(p.s.ID)
			}
		case "pane":
			if err := w.Tmux.RespawnPane(c.Ctx, p.s.Pane, p.s.Cwd); err != nil {
				return "", err
			}
		}
		if _, err := w.Store.MarkSessionEnded(c.Ctx, p.s.ID, endReason, c.Now); err != nil {
			return "", err
		}
		w.record(c.Ctx, c.Device, p.s.TaskID, "ended a session from the web ("+p.how+")", c.Now)
		done = append(done, jumpLabel(p.s))
	}
	out := fmt.Sprintf("Ended %d.", len(done))
	if len(skipped) > 0 {
		out += " Not ended, still working: " + strings.Join(skipped, ", ") + "."
	}
	return out, nil
}
