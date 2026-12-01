package main

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func webTestScreen(name, path string, order int) webScreen {
	return webScreen{
		Name: name, Path: path, Title: name, Order: order,
		Tmpl: `{{define "body"}}<div data-panel="` + name + `/main">{{template "panel-main" .}}</div>{{end}}{{define "panel-main"}}hello {{.Data}}{{end}}`,
		Page: func(*serveWeb, *webCtx) (any, error) { return name, nil },
		Panels: map[string]webData{"main": func(_ *serveWeb, c *webCtx) (any, error) {
			return "panel " + c.Param, nil
		}},
	}
}

func TestWebRegistryCollisionsPanic(t *testing.T) {
	g := &webRegistry{}
	g.add(webTestScreen("a", "/a", 10))
	bad := map[string]webScreen{
		"name":     webTestScreen("a", "/other", 11),
		"path":     webTestScreen("b", "/a", 11),
		"order":    webTestScreen("b", "/b", 10),
		"reserved": webTestScreen("b", "/static/x", 12),
		"badpath":  webTestScreen("b", "b", 12),
		"nopanel":  func() webScreen { s := webTestScreen("b", "/b", 12); s.Tmpl = `{{define "body"}}{{end}}`; return s }(),
		"badtmpl":  func() webScreen { s := webTestScreen("b", "/b", 12); s.Tmpl = `{{`; return s }(),
		"asset":    func() webScreen { s := webTestScreen("b", "/b", 12); s.Assets = []string{"../x.js"}; return s }(),
	}
	for name, s := range bad {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			r := &webRegistry{}
			r.add(webTestScreen("a", "/a", 10))
			r.add(s)
			r.screens[1].tmpl() // templates parse on first use
		}()
	}
	g.add(webTestScreen("z1", "/z1", 0)) // order 0 never collides
	g.add(webTestScreen("z2", "/z2", 0))
}

func TestWebRegistryNavAndLookup(t *testing.T) {
	g := &webRegistry{}
	g.add(webTestScreen("b", "/b", 20))
	g.add(webTestScreen("a", "/a", 10))
	g.add(webTestScreen("z", "/z/{id}", 0))
	wo := webTestScreen("w", "/w1", 30)
	wo.WriteOnly = true
	g.add(wo)
	if nav := g.nav(false); len(nav) != 2 || nav[0].Path != "/a" || nav[1].Path != "/b" {
		t.Errorf("nav = %v, want /a then /b", nav)
	}
	if nav := g.nav(true); len(nav) != 3 {
		t.Errorf("nav with writes = %v, want 3 entries", nav)
	}
	if s, p := g.lookup("/z/s1"); s == nil || p != "s1" {
		t.Errorf("lookup /z/s1 = %v, %q", s, p)
	}
	if s, _ := g.lookup("/z/s1/x"); s != nil {
		t.Error("lookup matched a path with a second segment")
	}
}

func TestServewebRoutesComeFromTheRegistry(t *testing.T) {
	g := &webRegistry{}
	g.add(webTestScreen("a", "/a", 10))
	g.add(webTestScreen("z", "/z/{id}", 0))
	servewebFixReg = g
	t.Cleanup(func() { servewebFixReg = nil })
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	if b := f.do(http.MethodGet, "/a", cookie, nil).body; !strings.Contains(b, `data-panel="a/main"`) || !strings.Contains(b, `href="/a"`) {
		t.Errorf("/a page = %q", b)
	}
	if r := f.do(http.MethodGet, "/", cookie, nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("GET / = %d, want 404: it is not registered here", r.StatusCode)
	}
	if b := f.do(http.MethodGet, "/p/z/main", cookie, nil).body; b != "hello panel " {
		t.Errorf("panel fragment = %q", b)
	}
	if r := f.do(http.MethodGet, "/p/a/nope", cookie, nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown panel = %d, want 404", r.StatusCode)
	}
	if r := f.do(http.MethodGet, "/p/a/main", "", nil); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("panel with no session = %d, want 401", r.StatusCode)
	}
}

func TestServewebStaticFromTheBinary(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	for p, ctype := range map[string]string{"/static/app.js": "text/javascript", "/static/web.css": "text/css"} {
		r := f.do(http.MethodGet, p, cookie, nil)
		if r.StatusCode != http.StatusOK || !strings.HasPrefix(r.Header.Get("Content-Type"), ctype) {
			t.Errorf("GET %s = %d %q", p, r.StatusCode, r.Header.Get("Content-Type"))
		}
	}
	for _, p := range []string{"/static/page.html", "/static/login.html", "/static/..%2fserve_web.go", "/static/nope.js", "/static/"} {
		if r := f.do(http.MethodGet, p, cookie, nil); r.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, r.StatusCode)
		}
	}
}

func TestServewebPostShape(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	token := f.device("phone")
	login := func(edit func(*http.Request)) int {
		return f.do(http.MethodPost, "/login", "", url.Values{"token": {token}}, edit).StatusCode
	}
	if got := login(func(*http.Request) {}); got != http.StatusForbidden {
		t.Errorf("login with no Origin = %d, want 403", got)
	}
	if got := login(func(r *http.Request) {
		r.Header.Set("Origin", f.origin())
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	}); got != http.StatusForbidden {
		t.Errorf("login cross-site = %d, want 403", got)
	}
	if got := login(func(r *http.Request) { r.Header.Set("Origin", f.origin()); r.Header.Set("Content-Type", "text/plain") }); got != http.StatusUnsupportedMediaType {
		t.Errorf("login as text/plain = %d, want 415", got)
	}
	if got := login(func(r *http.Request) {
		r.Header.Set("Origin", f.origin())
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}); got != http.StatusSeeOther {
		t.Errorf("login same-origin = %d, want 303", got)
	}
}

func TestServewebReadLimit(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	for range servewebMaxReads {
		if r := f.do(http.MethodGet, "/settings", cookie, nil); r.StatusCode != http.StatusOK {
			t.Fatalf("read = %d", r.StatusCode)
		}
	}
	if r := f.do(http.MethodGet, "/settings", cookie, nil); r.StatusCode != http.StatusTooManyRequests {
		t.Errorf("read %d = %d, want 429", servewebMaxReads+1, r.StatusCode)
	}
	f.now.Store(f.clock().Add(time.Minute).UnixNano())
	if r := f.do(http.MethodGet, "/settings", cookie, nil); r.StatusCode != http.StatusOK {
		t.Errorf("read in a new minute = %d, want 200", r.StatusCode)
	}
}

// servewebHeldFix serves one screen "h" whose action "go" appends to ran.
func servewebHeldFix(t *testing.T, ran *[]string) (f *servewebFix, ca, cb string) {
	t.Helper()
	s := webTestScreen("h", "/h", 10)
	s.Writes = map[string]webWrite{"go": {
		Prepare: func(_ *serveWeb, _ *webCtx, f url.Values) (string, error) {
			if f.Get("what") == "" {
				return "", context.Canceled
			}
			return "Do <" + f.Get("what") + ">", nil
		},
		Run: func(_ *serveWeb, c *webCtx, f url.Values) (string, error) {
			*ran = append(*ran, f.Get("what")+"@"+c.Device)
			return "done " + f.Get("what"), nil
		},
	}}
	g := &webRegistry{}
	g.add(s)
	servewebFixReg = g
	t.Cleanup(func() { servewebFixReg = nil })
	f = servewebNewFixW(t, true, "http", true)
	return f, f.login(f.device("phone")), f.login(f.device("tablet"))
}

func TestServewebHeldPrepareRefusals(t *testing.T) {
	var ran []string
	f, ca, _ := servewebHeldFix(t, &ran)
	ta := f.csrfOf(ca)
	if r := f.post("/w/h/go", ca, ta, url.Values{}); r.StatusCode != http.StatusSeeOther || !strings.Contains(f.do(http.MethodGet, "/h", ca, nil).body, "not held") {
		t.Errorf("bad prepare = %d, want a 303 and a flash saying nothing was held", r.StatusCode)
	}
	if r := f.post("/w/h/nope", ca, ta, url.Values{"what": {"x"}}); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown action = %d, want 404", r.StatusCode)
	}
	if r := f.do(http.MethodPost, "/w/h/go", ca, url.Values{"what": {"x"}}, func(r *http.Request) { r.Header.Set("Origin", f.origin()) }); r.StatusCode != http.StatusForbidden {
		t.Errorf("prepare with no CSRF token = %d, want 403", r.StatusCode)
	}
}

func TestServewebHeldActions(t *testing.T) {
	var ran []string
	f, ca, cb := servewebHeldFix(t, &ran)
	ta, tb := f.csrfOf(ca), f.csrfOf(cb)
	r := f.post("/w/h/go", ca, ta, url.Values{"what": {"x"}})
	if r.StatusCode != http.StatusOK || !strings.Contains(r.body, "Do &lt;x&gt;") || len(ran) != 0 {
		t.Fatalf("prepare = %d, ran %v, body %q: want the exact text shown and nothing run", r.StatusCode, ran, r.body)
	}
	id := regexp.MustCompile(`name="id" value="([^"]+)"`).FindStringSubmatch(r.body)[1]
	if r = f.post("/w/confirm", cb, tb, url.Values{"id": {id}}); r.StatusCode != http.StatusSeeOther || len(ran) != 0 {
		t.Errorf("another session's confirm = %d, ran %v, want nothing run", r.StatusCode, ran)
	}
	if r = f.post("/w/confirm", ca, ta, url.Values{"id": {id}}); r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/h" || len(ran) != 1 || ran[0] != "x@phone" {
		t.Errorf("confirm = %d to %q, ran %v", r.StatusCode, r.Header.Get("Location"), ran)
	}
	if b := f.do(http.MethodGet, "/h", ca, nil).body; !strings.Contains(b, "done x") {
		t.Errorf("the page does not show the result: %q", b)
	}
	f.post("/w/confirm", ca, ta, url.Values{"id": {id}})
	if len(ran) != 1 {
		t.Errorf("a held action ran twice: %v", ran)
	}
}

func TestServewebHeldExpires(t *testing.T) {
	ran := 0
	s := webTestScreen("h", "/h", 10)
	s.Writes = map[string]webWrite{"go": {
		Prepare: func(*serveWeb, *webCtx, url.Values) (string, error) { return "x", nil },
		Run:     func(*serveWeb, *webCtx, url.Values) (string, error) { ran++; return "", nil },
	}}
	g := &webRegistry{}
	g.add(s)
	servewebFixReg = g
	t.Cleanup(func() { servewebFixReg = nil })
	f := servewebNewFixW(t, true, "http", true)
	ca := f.login(f.device("phone"))
	ta := f.csrfOf(ca)
	r := f.post("/w/h/go", ca, ta, url.Values{})
	id := regexp.MustCompile(`name="id" value="([^"]+)"`).FindStringSubmatch(r.body)[1]
	f.now.Store(f.clock().Add(servewebHold + time.Second).UnixNano())
	f.post("/w/confirm", ca, ta, url.Values{"id": {id}})
	if ran != 0 {
		t.Errorf("an expired action ran")
	}
}

func TestServewebHeldLimit(t *testing.T) {
	s := webTestScreen("h", "/h", 10)
	s.Writes = map[string]webWrite{"go": {
		Prepare: func(*serveWeb, *webCtx, url.Values) (string, error) { return "x", nil },
		Run:     func(*serveWeb, *webCtx, url.Values) (string, error) { return "", nil },
	}}
	g := &webRegistry{}
	g.add(s)
	servewebFixReg = g
	t.Cleanup(func() { servewebFixReg = nil })
	f := servewebNewFixW(t, true, "http", true)
	ca := f.login(f.device("phone"))
	ta := f.csrfOf(ca)
	for i := range servewebMaxHeld {
		if r := f.post("/w/h/go", ca, ta, url.Values{}); r.StatusCode != http.StatusOK {
			t.Fatalf("prepare %d = %d", i, r.StatusCode)
		}
		if i%5 == 4 { // stay under the 20-a-minute write limit
			f.now.Store(f.clock().Add(time.Minute).UnixNano())
		}
	}
	if r := f.post("/w/h/go", ca, ta, url.Values{}); r.StatusCode != http.StatusTooManyRequests {
		t.Errorf("held action %d = %d, want 429", servewebMaxHeld+1, r.StatusCode)
	}
}

func TestServewebWritesOffMeansNoWRoutes(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	for _, p := range []string{"/w/confirm", "/w/h/go"} {
		if r := f.do(http.MethodPost, p, cookie, nil); r.StatusCode != http.StatusNotFound {
			t.Errorf("POST %s with writes off = %d, want 404", p, r.StatusCode)
		}
	}
}

// Templates parse on first use (a hook process must not pay for them at
// start-up), so this is what still stops a bad screen from shipping.
func TestEveryWebScreenTemplateParses(*testing.T) {
	for _, s := range webScreens.screens {
		s.tmpl()
	}
	webHeldTmpl()
}
