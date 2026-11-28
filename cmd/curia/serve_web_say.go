package main

import (
	"context"
	"time"

	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/route"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/ui"
)

// The message page is the first held-action user: its send and confirm still
// use the flat /say/* routes in serve_web_write.go (their tests pin them), not
// the generic /w/ store, because a held message lives in the messages table.
func init() {
	registerWebScreen(webScreen{
		Name: "say", Path: "/say", Title: "Message", Order: 90, Tmpl: webTmpl("say"), WriteOnly: true,
		Page: func(w *serveWeb, c *webCtx) (any, error) { return w.sayPage(c.Ctx, c.Now) },
	})
}

type servewebSay struct {
	Targets []servewebTarget
	Held    []servewebHeld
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
		if c.Type == route.TargetSession || c.Type == route.TargetTask {
			p.Targets = append(p.Targets, servewebTarget{c.Ref, servewebText(c.Label, servewebTextLimit)})
			labels[c.Ref] = servewebText(c.Label, servewebTextLimit)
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
