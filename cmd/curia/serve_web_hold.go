package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/sanitize"
)

// The held-action store (decision 0045): POST /w/<screen>/<action> checks the
// form and holds it for servewebHold, showing the exact text; POST /w/confirm
// with the id runs it. A held action belongs to the session that prepared it.

const servewebMaxHeld = 20 // held actions per session

type webHeldAction struct {
	Session      [32]byte
	Screen, Back string
	Action, Text string
	Form         url.Values
	Exp          time.Time
}

var webHeldTmpl = template.Must(template.Must(webLayout.Clone()).Parse(webTmpl("held")))

func (w *serveWeb) setFlash(key [32]byte, msg, detail string, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s, ok := w.sessions[key]; ok {
		s.flash, s.flashDetail, s.flashUntil = msg, detail, now.Add(time.Minute)
		w.sessions[key] = s
	}
}

// hold stores h and returns its id, or false when the session holds too many.
func (w *serveWeb) hold(h webHeldAction, now time.Time) (string, bool) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", false
	}
	id := base64.RawURLEncoding.EncodeToString(b)
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for k, o := range w.held {
		switch {
		case !now.Before(o.Exp):
			delete(w.held, k)
		case o.Session == h.Session:
			n++
		}
	}
	if n >= servewebMaxHeld {
		return "", false
	}
	h.Exp = now.Add(servewebHold)
	w.held[id] = h
	return id, true
}

// release removes and returns a live held action of this session.
func (w *serveWeb) release(key [32]byte, id string, now time.Time) (webHeldAction, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	h, ok := w.held[id]
	if !ok || h.Session != key || !now.Before(h.Exp) {
		return webHeldAction{}, false
	}
	delete(w.held, id)
	return h, true
}

// heldRoute handles POST /w/confirm and POST /w/<screen>/<action>.
func (w *serveWeb) heldRoute(rw http.ResponseWriter, r *http.Request, route string) {
	if !w.Write {
		w.text(rw, r, route, http.StatusNotFound, "not found")
		return
	}
	key, sess, now, ok := w.guard(rw, r, route)
	if !ok {
		return
	}
	c := w.ctx(r, sess, "")
	if route == "/w/confirm" {
		w.confirmHeld(rw, r, route, key, c)
		return
	}
	name, act, _ := strings.Cut(strings.TrimPrefix(route, "/w/"), "/")
	var wr webWrite
	s := w.reg.byName(name)
	if s != nil {
		wr = s.Writes[act]
	}
	if wr.Prepare == nil || wr.Run == nil {
		w.text(rw, r, route, http.StatusNotFound, "not found")
		return
	}
	back := s.Path
	if strings.Contains(back, "{") {
		back = "/"
	}
	text, err := wr.Prepare(w, c, r.PostForm)
	if err != nil { // the reason goes back on the page, not into a text reply
		w.setFlash(key, servewebText("not held: "+err.Error(), 300), "", now) // Prepare's reasons are Curia's own words
		rw.Header().Set("Location", back)
		w.reply(rw, r, route, http.StatusSeeOther, "", nil)
		return
	}
	id, ok := w.hold(webHeldAction{Session: key, Screen: name, Action: act, Back: back, Text: servewebText(text, 400), Form: r.PostForm}, now)
	if !ok {
		w.text(rw, r, route, http.StatusTooManyRequests, "too many held actions")
		return
	}
	v := w.view(s, c, struct{ ID, Text, Back string }{id, servewebText(text, 400), back})
	v.Title, v.Head = "Confirm", w.head(c)
	var buf bytes.Buffer
	if err = webHeldTmpl.ExecuteTemplate(&buf, "layout", v); err != nil {
		w.Log.Error("serve: web page failed", "path", route, "err", sanitize.Line(err.Error(), 200))
		w.text(rw, r, route, http.StatusInternalServerError, "internal")
		return
	}
	w.reply(rw, r, route, http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

func (w *serveWeb) confirmHeld(rw http.ResponseWriter, r *http.Request, route string, key [32]byte, c *webCtx) {
	h, ok := w.release(key, r.PostForm.Get("id"), c.Now)
	back, result, detail := "/", "that action is not waiting for a confirmation", ""
	if ok {
		back = h.Back
		wr := w.reg.byName(h.Screen).Writes[h.Action]
		out, err := wr.Run(w, c, h.Form)
		result = servewebText(out, 300)
		if err != nil {
			result, detail = webPlainError("That action failed", err)
		}
		w.record(c.Ctx, c.Device, "", h.Screen+"/"+h.Action+" confirmed", c.Now)
	}
	w.setFlash(key, result, detail, c.Now)
	rw.Header().Set("Location", back)
	w.reply(rw, r, route, http.StatusSeeOther, "", nil)
}
