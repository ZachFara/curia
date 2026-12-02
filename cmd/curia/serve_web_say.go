package main

import (
	"context"
	"fmt"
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

// The Talk page: one message box. The text is routed as `curia say` routes it
// (sayPlanFor), held, and shown with its proposed target and why; Send or
// Cancel decides, and a select on that step changes the target. A held message
// lives in the messages table, so its routes are the flat /say/* ones in
// serve_web_write.go (their tests pin them). The page is there with
// serve.web_write off too, its forms disabled.
func init() {
	registerWebScreen(webScreen{
		Name: "say", Path: "/say", Title: "Talk", Order: 15, Tmpl: webTmpl("say"), Assets: []string{"say.css"},
		Page: func(w *serveWeb, c *webCtx) (any, error) {
			p, err := w.sayPage(c.Ctx, c.Now)
			p.Compact = c.Query.Get("compact") == "1"
			return p, err
		},
	})
}

type servewebSayHeld struct{ ID, Ref, Target, Text, Why string }

type servewebSay struct {
	Targets []servewebTarget // every session, task and repository the target select offers
	Held    []servewebSayHeld
	Compact bool // ?compact=1: the Mac app's quick-speak panel; say.css hides the header
}

// sayHeldRef is the candidate ref of held message m's target.
func sayHeldRef(m model.Message) string {
	if m.Kind == model.KindSession {
		return "repo:" + m.TargetRepo
	}
	return "session:" + m.TargetSession
}

// sayHeldWhy says how held message m got its target.
func sayHeldWhy(m model.Message) string {
	switch {
	case m.RoutedBy == model.RoutedOverridden:
		return "you chose this target"
	case m.RoutedBy == model.RoutedAddress:
		return "you addressed it"
	case m.HasConfidence:
		return fmt.Sprintf("the router suggested it (confidence %.0f%%)", m.Confidence*100)
	}
	return "no route was suggested; check the target"
}

// webSayChoice is a candidate the page may send to, with the kind that fits it:
// an instruction to a session or a task, the first prompt of a new session in a
// repository. No rule, task filing or broadcast comes from the page.
func webSayChoice(c route.Candidate) (model.MessageKind, bool) {
	switch c.Type {
	case route.TargetSession, route.TargetTask:
		return model.KindInstruction, true
	case route.TargetRepo:
		return model.KindSession, true
	}
	return "", false
}

// routeSay routes text like `curia say` and holds it for the person's confirm.
func (w *serveWeb) routeSay(ctx context.Context, device, text string, now time.Time) string {
	cfg, err := loadConfig()
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "route", "err", sanitize.Line(err.Error(), 200))
		return "Could not route the message; try again"
	}
	plan, err := sayPlanFor(ctx, w.Store, cfg, text, now)
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "route", "err", sanitize.Line(err.Error(), 200))
		return "Could not route the message; try again"
	}
	for _, c := range append(plan.p.Candidates, plan.all...) {
		kind, ok := webSayChoice(c)
		if !ok {
			continue
		}
		ch := ui.Choice{Proposal: plan.p, Target: c, Kind: kind}
		m, err := sayRow(plan, ch, model.MsgHeld, sayRoutedBy(ch), now)
		if err != nil {
			continue
		}
		m.HoldUntil = now.Add(servewebHold)
		stored, err := w.Store.CreateMessage(ctx, m)
		if err != nil {
			w.Log.Warn("serve: web action failed", "step", "hold", "err", sanitize.Line(err.Error(), 200))
			return "Could not hold the message; try again"
		}
		w.record(ctx, device, stored.TargetTask, "message "+stored.ID+" held", now)
		return servewebText(stored.ID+" is held: check the target below, then send or cancel it. "+plan.p.Note, 300)
	}
	return "Not routed: there is no session, task or repository to send to."
}

// retarget replaces held message m by one to target (a candidate ref), keeping
// the routing columns, marked as overridden; the old one is undone.
func (w *serveWeb) retarget(ctx context.Context, m model.Message, target string, now time.Time) (model.Message, string) {
	cands, _, err := sayCandidates(ctx, w.Store, now)
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "retarget", "err", sanitize.Line(err.Error(), 200))
		return m, "Could not change the target; try again"
	}
	for _, c := range cands {
		kind, ok := webSayChoice(c)
		if c.Ref != target || !ok {
			continue
		}
		n, err := sayRow(sayPlan{all: cands}, ui.Choice{Proposal: ui.Proposal{Text: m.Text}, Target: c, Kind: kind, Changed: true}, model.MsgHeld, model.RoutedOverridden, now)
		if err != nil {
			w.Log.Warn("serve: web action failed", "step", "retarget", "err", sanitize.Line(err.Error(), 200))
			return m, "Could not change the target; try again"
		}
		n.SuggestedTarget, n.SuggestedKind, n.RunnerUp, n.Confidence, n.HasConfidence, n.AutoEligible =
			m.SuggestedTarget, m.SuggestedKind, m.RunnerUp, m.Confidence, m.HasConfidence, m.AutoEligible
		n.HoldUntil = m.HoldUntil
		if n, err = w.Store.CreateMessage(ctx, n); err != nil {
			w.Log.Warn("serve: web action failed", "step", "retarget", "err", sanitize.Line(err.Error(), 200))
			return m, "Could not change the target; try again"
		}
		if _, err = w.Store.UndoMessage(ctx, m.ID); err != nil {
			return m, servewebText(m.ID+" is not waiting for a confirmation", 100)
		}
		return n, ""
	}
	return m, "Not changed: that target is not a live session, a task or a repository."
}

// spawnHeldSession is the new-session path of `curia say`, without waiting for
// the agent's first hook (a web request must not hang). m is released.
func (w *serveWeb) spawnHeldSession(ctx context.Context, m model.Message, now time.Time) string {
	if w.Apps != nil { // a new session is an app session by default (MIT-596)
		return w.startApp(ctx, m, "", "", now)
	}
	pane, _, err := lifecycle.SpawnSession(ctx, w.Store, w.Tmux, m, 0)
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "spawn", "err", sanitize.Line(err.Error(), 200))
		return m.ID + ": no window was opened"
	}
	if _, err = w.Store.ApplyMessage(ctx, m.ID, pane.ID, now); err != nil {
		w.Log.Warn("serve: web action failed", "step", "apply", "err", sanitize.Line(err.Error(), 200))
		return m.ID + ": the agent started but the message was not recorded"
	}
	return servewebText(m.ID+" started an agent in a new window ("+pane.ID+")", 200)
}

// sayHeldMessages is the user's messages still held for a decision, as the Say page and the
// dashboard's held view list them.
func sayHeldMessages(ctx context.Context, st *store.Store, now time.Time) ([]model.Message, error) {
	all, err := st.ListMessages(ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgHeld}})
	var out []model.Message
	for _, m := range all {
		if m.Sender == model.SenderUser && now.Before(m.HoldUntil) {
			out = append(out, m)
		}
	}
	return out, err
}

// sayPage is the compose form and the held messages waiting for a decision.
func (w *serveWeb) sayPage(ctx context.Context, now time.Time) (servewebSay, error) {
	var p servewebSay
	cands, _, err := sayCandidates(ctx, w.Store, now)
	if err != nil {
		return p, err
	}
	labels := map[string]string{}
	for _, c := range cands {
		if _, ok := webSayChoice(c); !ok {
			continue
		}
		l := c.Label
		switch c.Type {
		case route.TargetSession: // repo@branch and the state, as the sessions page shows them
			l = fmt.Sprintf("%s@%s · %s", filepath.Base(c.Repo), c.Session.Branch, c.Session.State)
		case route.TargetRepo:
			l = "new session in " + c.Label
		}
		l = servewebText(l, servewebTextLimit)
		p.Targets = append(p.Targets, servewebTarget{c.Ref, l})
		labels[c.Ref] = l
	}
	held, err := sayHeldMessages(ctx, w.Store, now)
	for _, m := range held {
		ref := sayHeldRef(m)
		p.Held = append(p.Held, servewebSayHeld{servewebText(m.ID, 20), ref, labels[ref], ui.Cell(sanitize.Line(m.Text, message.MaxText)), sayHeldWhy(m)})
	}
	return p, err
}
