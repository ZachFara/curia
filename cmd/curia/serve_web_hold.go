package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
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

var webHeldTmpl = sync.OnceValue(func() *template.Template {
	return template.Must(template.Must(webLayout().Clone()).Parse(webTmpl("held")))
})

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

// heldPanes maps each pane with a held terminal close of this session to the held id that confirms it.
func (w *serveWeb) heldPanes(key [32]byte, now time.Time) map[string]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	panes := map[string]string{}
	for id, h := range w.held {
		if h.Session == key && h.Screen == "code-one" && h.Action == "closeterm" && now.Before(h.Exp) {
			panes[h.Form.Get("pane")] = id
		}
	}
	return panes
}

// dropHeld drops one held action of this session and goes back to where it was asked.
func (w *serveWeb) dropHeld(rw http.ResponseWriter, r *http.Request, route string, key [32]byte, c *webCtx) {
	back := "/"
	if h, found := w.release(key, r.PostForm.Get("id"), c.Now); found {
		back = h.Back
	}
	rw.Header().Set("Location", back)
	w.reply(rw, r, route, http.StatusSeeOther, "", nil)
}

// heldFor is the latest live held action of this session on a screen: its id and text.
func (w *serveWeb) heldFor(key [32]byte, screen string, now time.Time) (id, text string, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var exp time.Time
	for k, h := range w.held {
		if h.Session == key && h.Screen == screen && now.Before(h.Exp) && h.Exp.After(exp) {
			id, text, exp, ok = k, h.Text, h.Exp, true
		}
	}
	return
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
	c.Key = key
	if route == "/w/confirm" {
		w.confirmHeld(rw, r, route, key, c)
		return
	}
	if route == "/w/cancel" { // drops a held action: the inline confirm's Cancel
		w.dropHeld(rw, r, route, key, c)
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
	back := webHeldBack(s.Path, r.PostForm)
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
	if r.PostForm.Get("inline") == "1" { // the form asked for the confirmation in place, not on its own page
		rw.Header().Set("Location", back)
		w.reply(rw, r, route, http.StatusSeeOther, "", nil)
		return
	}
	w.heldPage(rw, r, route, s, c, id, servewebText(text, 400), back, name == "endsession" && w.endWorking(c, r.PostForm))
}

// heldPage answers a held write with its confirmation page.
func (w *serveWeb) heldPage(rw http.ResponseWriter, r *http.Request, route string, s *webScreen, c *webCtx, id, text, back string, anyway bool) {
	v := w.view(s, c, struct {
		ID, Text, Back string
		Anyway         bool // the confirm page offers End anyway (a working session)
	}{id, text, back, anyway})
	v.Title, v.Head = "Confirm", w.head(c)
	var buf bytes.Buffer
	if err := webHeldTmpl().ExecuteTemplate(&buf, "layout", v); err != nil {
		w.Log.Error("serve: web page failed", "path", route, "err", sanitize.Line(err.Error(), 200))
		w.text(rw, r, route, http.StatusInternalServerError, "internal")
		return
	}
	w.reply(rw, r, route, http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

// webSettingsBack is the one back target a settings form may name: its own category.
var webSettingsBack = regexp.MustCompile(`^/settings\?cat=[a-z0-9-]+$`)

// webCodeBack is the one back target an End form may name: a Code session page.
var webCodeBack = regexp.MustCompile(`^/code/[A-Za-z0-9._~%-]+$`)

// webHeldBack is where a held write returns: the screen; "/prs" when the PRs
// screen's own buttons ask; a Code session's page for a form naming its
// session; else "/" for a screen with a path parameter. No other target is used.
func webHeldBack(path string, f url.Values) string {
	switch {
	case f.Get("back") == "/prs" || f.Get("back") == "/inbox" || ((path == "/timeline" || path == "/endsession/{id}") && f.Get("back") == "/sessions"):
		return f.Get("back")
	case path == "/settings" && webSettingsBack.MatchString(f.Get("back")):
		return f.Get("back")
	case !strings.Contains(path, "{"):
		return path
	case path == "/endsession/{id}" && webCodeBack.MatchString(f.Get("back")):
		return f.Get("back")
	case path == "/code/{id}" && f.Get("session") != "":
		return "/code/" + url.PathEscape(f.Get("session"))
	}
	return "/"
}

func (w *serveWeb) confirmHeld(rw http.ResponseWriter, r *http.Request, route string, key [32]byte, c *webCtx) {
	h, ok := w.release(key, r.PostForm.Get("id"), c.Now)
	back, result, detail := "/", "that action is not waiting for a confirmation", ""
	if ok {
		back = h.Back
		if h.Screen == "endsession" && r.PostForm.Get("force") == "1" { // the End anyway button
			h.Form.Set("force", "1")
		}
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
