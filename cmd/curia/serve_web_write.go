package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/route"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
)

// The web page's state-changing routes (spec F26 part 2, owner decision D-9):
// three task moves (to ready, to backlog, to dropped) and one message to a
// session or a task, held until a second request confirms it. Nothing else
// changes from here: no answer, review, spawn, setting, mode or schedule, and
// no broadcast (see servewebSend).
//
// Why a device token may do this although the commands are user-only: the
// user guard (userOnly) tells the user at a terminal from an agent. Here the
// actor is the user on a device they enrolled with `curia serve token`, shown
// once at that terminal; the cookie, the exact Origin and the per-session CSRF
// token prove that device and that page. An agent cannot get a device token
// (only its hash is stored), so the guard's intent, that an agent never acts as
// the user, holds.

// servewebWriteRoutes are the legacy POST routes that exist only with
// serve.web_write (new writes go through /w/, serve_web_hold.go).
var servewebWriteRoutes = map[string]bool{"/timeline/view": true, "/settings/display": true, "/task/move": true, "/say/send": true, "/say/confirm": true, "/say/route": true, "/say/cancel": true, "/code/send": true, "/code/cmd": true, "/code/stop": true, "/code/choose": true, "/code/unqueue": true, "/code/retry": true, "/code/schedule": true, "/code/schedule-cancel": true, "/code/key": true, "/code/term-new": true, "/code/term-send": true, "/code/perm": true, "/code/open-term": true, "/code/start": true, "/code/continue": true}

const servewebHold = 10 * time.Minute // how long a message waits for its confirmation

type servewebTarget struct{ Ref, Label string }

// servewebMovesFrom are the drop targets a card in column st may go to.
func servewebMovesFrom(st model.TaskStatus) []string {
	switch st {
	case model.TaskBacklog:
		return []string{"ready", "dropped"}
	case model.TaskReady:
		return []string{"backlog", "dropped"}
	}
	return nil
}

// action runs one state-changing request: POST only, a present and exact
// Origin, a live session, the device's rate limit, a bounded body and the
// session's CSRF token, in that order; the answer is always a 303 back to the
// page, with the result kept on the session, never in the URL.
func (w *serveWeb) action(rw http.ResponseWriter, r *http.Request, route string) {
	key, sess, now, ok := w.guard(rw, r, route)
	if !ok {
		return
	}
	var result string
	var bad bool
	back := "/say"
	switch route {
	case "/timeline/view":
		result, back = w.viewWrite(r.PostForm)
	case "/settings/display":
		result, back = w.settingsDisplay(r.Context(), r.PostForm), "/settings?cat=appearance"
	case "/task/move":
		result, bad = w.move(r.Context(), sess.device, r.PostForm.Get("id"), r.PostForm.Get("to"), now)
	case "/say/send":
		result = w.send(r.Context(), sess.device, r.PostForm.Get("target"), r.PostForm.Get("text"), now)
	case "/say/confirm":
		result = w.confirmTo(r.Context(), sess.device, r.PostForm.Get("id"), r.PostForm.Get("target"), now)
	case "/say/route":
		result = w.routeSay(r.Context(), sess.device, r.PostForm.Get("text"), now)
	case "/say/cancel":
		result = w.cancelHeld(r.Context(), sess.device, r.PostForm.Get("id"), now)
	case "/code/send", "/code/start", "/code/cmd", "/code/stop", "/code/choose", "/code/unqueue", "/code/retry", "/code/schedule", "/code/schedule-cancel", "/code/key", "/code/term-new", "/code/term-send", "/code/perm", "/code/open-term", "/code/continue":
		if !w.Code {
			w.text(rw, r, route, http.StatusNotFound, "not found")
			return
		}
		result, back = w.codeRoute(r.Context(), route, sess.device, r.PostForm, now)
	}
	if bad {
		w.text(rw, r, route, http.StatusBadRequest, "bad request")
		return
	}
	if w.codeJSON(rw, r, route, result) {
		return
	}
	// Routine Code successes show their result in the pane or chat, not in a banner that pushes the panes down.
	if webFlashes(route, back, result) {
		w.setFlash(key, result, "", now)
	}
	if route == "/task/move" {
		back = "/board"
	}
	rw.Header().Set("Location", back)
	w.reply(rw, r, route, http.StatusSeeOther, "", nil)
}

// webFlashes is false for an empty result (a display setting applied at once) and for a routine Code
// success, whose result shows in the pane or chat. The Inbox has no pane, so it keeps the banner.
func webFlashes(route, back, result string) bool {
	quiet := strings.HasPrefix(route, "/code/") && back != "/inbox" && !strings.HasPrefix(result, "not ")
	return result != "" && !quiet
}

// codeJSON answers a Code write that asked for JSON with its result, no redirect and no page render behind it (MIT-561).
func (w *serveWeb) codeJSON(rw http.ResponseWriter, r *http.Request, route, result string) bool {
	if !strings.HasPrefix(route, "/code/") || !strings.Contains(r.Header.Get("Accept"), "application/json") {
		return false
	}
	b, _ := json.Marshal(map[string]string{"result": result})
	w.reply(rw, r, route, http.StatusOK, "application/json", b)
	return true
}

// guard is every check before an action: method, Origin, session, rate
// limit, body bound and CSRF token. It answers a refusal itself.
func (w *serveWeb) guard(rw http.ResponseWriter, r *http.Request, route string) (key [32]byte, sess servewebSession, now time.Time, ok bool) {
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", "POST")
		w.text(rw, r, route, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !w.postShape(rw, r, route) { // originOK has checked the Origin's value; a POST must carry one
		return
	}
	key, sess, authed := w.authed(r)
	if !authed {
		w.text(rw, r, route, http.StatusUnauthorized, "unauthorized: log in at /login")
		return
	}
	now = w.Now()
	if w.wlim.limited(sess.device, now) {
		w.text(rw, r, route, http.StatusTooManyRequests, "too many requests")
		return
	}
	w.wlim.failed(sess.device, now) // counts every request that got this far
	r.Body = http.MaxBytesReader(rw, r.Body, servewebMaxWriteBody)
	if err := w.parseBody(r); err != nil {
		code := http.StatusBadRequest
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			code = http.StatusRequestEntityTooLarge
		}
		w.text(rw, r, route, code, "bad request")
		return
	}
	tok := r.PostForm.Get("csrf")
	if tok == "" {
		tok = r.Header.Get("X-CSRF")
	}
	if subtle.ConstantTimeCompare([]byte(tok), []byte(sess.csrf)) != 1 {
		w.text(rw, r, route, http.StatusForbidden, "forbidden")
		return
	}
	return key, sess, now, true
}

// record writes what device did into the existing events table as a
// WebAction row (no new column); the timeline reads it as "web_action".
func (w *serveWeb) record(ctx context.Context, device, taskID, action string, now time.Time) {
	b, _ := json.Marshal(map[string]string{"device": device, "task": taskID, "action": action})
	if err := w.Store.AppendEvent(ctx, model.Event{Kind: "WebAction", At: now}, b); err != nil {
		w.Log.Warn("serve: web action not recorded", "err", sanitize.Line(err.Error(), 200))
	}
}

// move sets a task's stored status to ready, backlog or dropped, only from
// backlog or ready and only while no agent works on it, as the board's `r` key
// does. bad is a malformed request (400); a refusal is the result's text.
func (w *serveWeb) move(ctx context.Context, device, id, to string, now time.Time) (result string, bad bool) {
	dest := model.TaskStatus(to)
	if !task.ValidID(id) || (dest != model.TaskReady && dest != model.TaskBacklog && dest != model.TaskDropped) {
		return "", true
	}
	say := func(format string, a ...any) string { return servewebText(fmt.Sprintf(format, a...), 300) }
	cards, err := taskCards(ctx, w.Store, now)
	if err != nil {
		return say("%s not moved: %v", id, err), false
	}
	for _, c := range cards {
		if c.Task.ID == id && c.Status != model.TaskBacklog && c.Status != model.TaskReady {
			return say("%s is %s; the page moves a task only between backlog, ready and dropped, from backlog or ready", id, c.Status), false
		}
	}
	_, err = w.Store.UpdateTask(ctx, id, func(cur model.Task) (model.Task, error) {
		if cur.Status != model.TaskBacklog && cur.Status != model.TaskReady {
			return model.Task{}, fmt.Errorf("%s is %s; the page moves a task only from backlog or ready", cur.ID, cur.Status)
		}
		if cur.Status == dest {
			return model.Task{}, fmt.Errorf("%s is already %s", cur.ID, cur.Status)
		}
		cur.Status, cur.UpdatedAt = dest, now
		return cur, nil
	})
	if errors.Is(err, store.ErrNoTask) {
		return say("%s: no such task", id), false
	}
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "move", "err", sanitize.Line(err.Error(), 200))
		return say("%s could not be moved; try again", id), false
	}
	w.record(ctx, device, id, id+" "+to, now)
	return say("%s is now %s", id, to), false
}

// send stores a message held (not sent) for a live session, or for a task's
// live session, with the text cleaned and bounded as `curia say` does. There is
// no broadcast, rule or task kind from the page: the target must be one
// session or one task, and the kind is always an instruction.
func (w *serveWeb) send(ctx context.Context, device, target, text string, now time.Time) string {
	id, refused := w.holdMessage(ctx, device, target, text, now)
	if refused != "" {
		return refused
	}
	return servewebText(id+" is held: confirm it below to send it", 200)
}

// holdMessage stores the held message and returns its id, or the refusal text.
func (w *serveWeb) holdMessage(ctx context.Context, device, target, text string, now time.Time) (id, refused string) {
	clean, err := message.Normalize(text)
	if err != nil {
		return "", servewebText(sayTextError().Error(), 200)
	}
	cands, _, err := sayCandidates(ctx, w.Store, now)
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "candidates", "err", sanitize.Line(err.Error(), 200))
		return "", "Could not read the sessions and tasks; try again."
	}
	for _, c := range cands {
		if c.Ref != target || (c.Type != route.TargetSession && c.Type != route.TargetTask) {
			continue
		}
		t, err := route.Settle(model.KindInstruction, c, cands)
		if err != nil {
			w.Log.Warn("serve: web action failed", "step", "settle", "err", sanitize.Line(saySettleError(err).Error(), 200))
			return "", "That target cannot take this message."
		}
		m := sayPlanRow(sayPlan{}, clean, model.KindInstruction, model.MsgHeld, model.RoutedManual, now)
		m.TargetSession, m.TargetTask, m.TargetRepo, m.HoldUntil = t.Session, t.Task, c.Repo, now.Add(servewebHold)
		if m.TargetTask == "" {
			m.TargetTask = c.Session.TaskID
		}
		stored, err := w.Store.CreateMessage(ctx, m)
		if err != nil {
			w.Log.Warn("serve: web action failed", "step", "hold", "err", sanitize.Line(err.Error(), 200))
			return "", "Could not hold the message; try again."
		}
		w.record(ctx, device, stored.TargetTask, "message "+stored.ID+" held", now)
		return stored.ID, ""
	}
	return "", "not queued: that target is not a live session or a task with one"
}

// heldWebMessage is the user's held, unexpired web message id: an instruction
// to a session, or the first prompt of a new session.
func (w *serveWeb) heldWebMessage(ctx context.Context, id string, now time.Time) (model.Message, bool) {
	m, found, err := w.Store.GetMessage(ctx, id)
	ok := err == nil && found && m.Status == model.MsgHeld && m.Sender == model.SenderUser && now.Before(m.HoldUntil) &&
		(m.Kind == model.KindInstruction || m.Kind == model.KindSession)
	return m, ok
}

// confirm releases one held web message and delivers it through the one
// guarded path (deliver.Message), or opens its new session. A message that is
// not held, or whose hold ended, is refused; the store's own sweep may not
// have run. A target other than the held one first replaces the message.
func (w *serveWeb) confirm(ctx context.Context, device, id string, now time.Time) string {
	return w.confirmTo(ctx, device, id, "", now)
}

// confirmTo is confirm with target, the candidate ref the person chose ("" keeps the held one).
func (w *serveWeb) confirmTo(ctx context.Context, device, id, target string, now time.Time) string {
	m, ok := w.heldWebMessage(ctx, id, now)
	if !ok {
		return servewebText(id+" is not waiting for a confirmation", 100)
	}
	if target != "" && target != sayHeldRef(m) {
		var refused string
		if m, refused = w.retarget(ctx, m, target, now); refused != "" {
			return refused
		}
		id = m.ID
	}
	if _, err := w.Store.ReleaseMessage(ctx, id); err != nil {
		return servewebText(id+" is not waiting for a confirmation", 100)
	}
	w.record(ctx, device, m.TargetTask, "message "+id+" confirmed", now)
	if m.Kind == model.KindSession {
		return w.spawnHeldSession(ctx, m, now)
	}
	out, err := deliver.Message(ctx, w.Store, w.Tmux, w.Log, id, now)
	return w.deliveryResult(id, out, err)
}

// cancelHeld drops one held web message; nothing is sent.
func (w *serveWeb) cancelHeld(ctx context.Context, device, id string, now time.Time) string {
	m, ok := w.heldWebMessage(ctx, id, now)
	if !ok {
		return servewebText(id+" is not waiting for a confirmation", 100)
	}
	if _, err := w.Store.UndoMessage(ctx, id); err != nil {
		return servewebText(id+" is not waiting for a confirmation", 100)
	}
	w.record(ctx, device, m.TargetTask, "message "+id+" canceled", now)
	return servewebText(id+" canceled; nothing was sent", 100)
}

// parseBody fills r.PostForm from a form or a flat JSON object of strings.
func (w *serveWeb) parseBody(r *http.Request) error {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		return r.ParseForm()
	}
	var m map[string]string
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		return err
	}
	r.PostForm = url.Values{}
	for k, v := range m {
		r.PostForm.Set(k, v)
	}
	return nil
}
