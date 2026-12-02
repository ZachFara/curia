package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/sanitize"
)

// The web app's screen registry (decision 0045, docs/web-app.md). A screen is
// one file, serve_web_<name>.go, that calls registerWebScreen from its own
// init; the router, the navigation and the panel and write routes are built
// from the registry and nowhere else.

// webCtx is what a screen's code gets about the request.
type webCtx struct {
	Ctx    context.Context
	Now    time.Time
	Device string
	CSRF   string
	Param  string // the {x} segment of a path such as /sessions/{id}
	Write  bool   // serve.web_write
	Query  url.Values
	Key    [32]byte // the session's key: it owns the held actions it can show
}

// errWebNotFound is what a screen's data returns for an id that does not exist: a 404.
var errWebNotFound = errors.New("not found")

// webData returns the data a template shows.
type webData func(*serveWeb, *webCtx) (any, error)

// webWrite is one held action: Prepare checks the form and returns the exact
// text the person confirms; Run, after the confirmation, calls the same
// package function the terminal command calls and returns the result line.
type webWrite struct {
	Prepare func(*serveWeb, *webCtx, url.Values) (string, error)
	Run     func(*serveWeb, *webCtx, url.Values) (string, error)
}

type webScreen struct {
	Name, Path, Title string
	Order             int    // nav position; 0 means no nav entry
	Tmpl              string // template text defining "body" and one "panel-<name>" per panel
	Assets            []string
	WriteOnly         bool                 // exists only with serve.web_write
	Off               func(*serveWeb) bool // true: hidden from the nav and every route 404s
	Page              webData
	Panels            map[string]webData // each is also an SSE panel name
	Writes            map[string]webWrite
	tmpl              func() *template.Template // parsed on first use: a hook process starts with every screen registered
}

// webView is the dot of every template: the layout's fields and the screen's Data.
type webView struct {
	Title, Active string
	Nav           []webNav
	Jobs          []webJob // the nav by job (serve_web_jobs.go)
	Job           string   // the title over a job's tabs, when this screen is one
	Tabs          []webNav // the job's screens, when it has more than one
	Speak         bool     // Quick speak is on
	Write         bool
	CSRF, Flash   string
	FlashDetail   string // the raw error behind Flash, under details
	Palette       string // palette name when not curia, else ""
	Theme         string // "light" or "dark" when the setting forces one, else ""
	Refresh       bool   // no script: refetch every 5 s
	CSS, JS       []string
	Data          any
	Head          webHead // the header's counts and spend
}

type webNav struct{ Path, Title string }

var (
	webLayout = sync.OnceValue(func() *template.Template {
		return template.Must(template.New("layout.html").Funcs(template.FuncMap{"figure": sessionFigure}).ParseFS(servewebFiles, "webtmpl/layout.html"))
	})
	webScreens = &webRegistry{}
	webPathRe  = regexp.MustCompile(`^/[a-z0-9/_-]*(/\{[a-z]+\})?$`)
	webStatic  = regexp.MustCompile(`^[a-z0-9_-]+\.(css|js)$`)
)

type webRegistry struct{ screens []*webScreen }

// webTmpl reads a screen's template from webtmpl/<name>.html.
func webTmpl(name string) string { return string(mustRead(servewebFiles, "webtmpl/"+name+".html")) }

func registerWebScreen(s webScreen) { webScreens.add(s) }

// add panics on a bad screen or a name, path or non-zero order another has:
// it runs from init, so a collision stops the binary at start-up.
func (g *webRegistry) add(s webScreen) {
	g.check(s)
	for _, o := range g.screens {
		if o.Name == s.Name || o.Path == s.Path || s.Order != 0 && o.Order == s.Order {
			panic(fmt.Sprintf("web screen %q (%s, order %d) collides with %q (%s, order %d)", s.Name, s.Path, s.Order, o.Name, o.Path, o.Order))
		}
	}
	s.tmpl = sync.OnceValue(s.parse)
	g.screens = append(g.screens, &s)
}

// parse builds the screen's template and panics on a bad one (a test parses
// every screen, so that still stops a bad screen before it ships).
func (s *webScreen) parse() *template.Template {
	t, err := webLayout().Clone()
	if err == nil {
		t, err = t.Parse(s.Tmpl)
	}
	if err != nil {
		panic(fmt.Sprintf("web screen %q: %v", s.Name, err))
	}
	for name := range s.Panels {
		if t.Lookup("panel-"+name) == nil {
			panic(fmt.Sprintf("web screen %q: no template panel-%s", s.Name, name))
		}
	}
	return t
}

// check panics on a screen that is malformed on its own.
func (g *webRegistry) check(s webScreen) {
	if s.Name == "" || s.Title == "" || s.Page == nil || !webPathRe.MatchString(s.Path) {
		panic(fmt.Sprintf("web screen %q: needs a name, title, page and a path like /x or /x/{id}", s.Name))
	}
	for _, p := range []string{"/login", "/events", "/static", "/p", "/w"} {
		if s.Path == p || strings.HasPrefix(s.Path, p+"/") {
			panic(fmt.Sprintf("web screen %q: path %s is reserved", s.Name, s.Path))
		}
	}
	for _, a := range s.Assets {
		if !webStatic.MatchString(a) {
			panic(fmt.Sprintf("web screen %q: asset %q is not a .css or .js file name", s.Name, a))
		}
	}
}

// lookup finds the screen for a path: exact, else one {x} segment.
func (g *webRegistry) lookup(p string) (*webScreen, string) {
	for _, s := range g.screens {
		if s.Path == p {
			return s, ""
		}
		if dir, _, ok := strings.Cut(s.Path, "{"); ok && strings.HasPrefix(p, dir) {
			if rest := p[len(dir):]; rest != "" && !strings.Contains(rest, "/") {
				return s, rest
			}
		}
	}
	return nil, ""
}

func (g *webRegistry) byName(name string) *webScreen {
	for _, s := range g.screens {
		if s.Name == name {
			return s
		}
	}
	return nil
}

func (s *webScreen) off(w *serveWeb) bool { return s.Off != nil && s.Off(w) }

func (s *webScreen) hidden(w *serveWeb) bool { return s.WriteOnly && !w.Write || s.off(w) }

func (g *webRegistry) nav(write bool) []webNav {
	var ss []*webScreen
	for _, s := range g.screens {
		if s.Order > 0 && (write || !s.WriteOnly) {
			ss = append(ss, s)
		}
	}
	slices.SortFunc(ss, func(a, b *webScreen) int { return a.Order - b.Order })
	out := make([]webNav, len(ss))
	for i, s := range ss {
		out[i] = webNav{s.Path, s.Title}
	}
	return out
}

// navOn is the nav without the screens an off switch hides.
func (w *serveWeb) navOn() []webNav {
	return slices.DeleteFunc(w.reg.nav(w.Write), func(n webNav) bool {
		s, _ := w.reg.lookup(n.Path)
		return s != nil && s.off(w)
	})
}

func (w *serveWeb) ctx(r *http.Request, sess servewebSession, param string) *webCtx {
	return &webCtx{Ctx: r.Context(), Now: w.Now(), Device: sess.device, CSRF: sess.csrf, Param: param, Write: w.Write, Query: r.URL.Query()}
}

func (w *serveWeb) view(s *webScreen, c *webCtx, data any) webView {
	v := webView{Title: s.Title, Active: s.Path, Nav: w.navOn(), Write: w.Write, CSRF: c.CSRF, Refresh: len(s.Panels) > 0, Data: data}
	if cfg, err := loadConfig(); err == nil {
		if cfg.Web.Theme != "system" {
			v.Theme = cfg.Web.Theme
		}
		if cfg.Web.Palette != "curia" {
			v.Palette = cfg.Web.Palette
		}
	}
	v.Jobs, v.Job, v.Tabs = webJobs(v.Nav, s.Path)
	v.Speak = slices.ContainsFunc(v.Nav, func(n webNav) bool { return n.Path == webQuickSpeak })
	for _, a := range s.Assets {
		if strings.HasSuffix(a, ".css") {
			v.CSS = append(v.CSS, a)
		} else {
			v.JS = append(v.JS, a)
		}
	}
	return v
}

// read answers a GET after the session check: a static file, the event
// stream, one panel's fragment or a screen's page.
func (w *serveWeb) read(rw http.ResponseWriter, r *http.Request, route string, key [32]byte, sess servewebSession) {
	switch {
	case strings.HasPrefix(route, "/static/"):
		w.static(rw, r, route)
		return
	case route == "/events":
		w.events(rw, r, key)
		return
	}
	now := w.Now()
	if w.rlim.limited(fmt.Sprintf("%x", key[:8]), now) {
		w.text(rw, r, route, http.StatusTooManyRequests, "too many requests")
		return
	}
	w.rlim.failed(fmt.Sprintf("%x", key[:8]), now) // counts every read
	var s *webScreen
	var param string
	var data webData
	panel := ""
	if rest, ok := strings.CutPrefix(route, "/p/"); ok { // /p/<screen>/<panel>
		name, pn, _ := strings.Cut(rest, "/")
		if s = w.reg.byName(name); s != nil {
			panel, data = pn, s.Panels[pn]
		}
	} else {
		s, param = w.reg.lookup(route)
		if s != nil {
			data = s.Page
		}
	}
	if s == nil || data == nil || s.hidden(w) {
		w.text(rw, r, route, http.StatusNotFound, "not found")
		return
	}
	c := w.ctx(r, sess, param)
	c.Key = key
	d, err := data(w, c)
	v := w.view(s, c, d)
	var buf bytes.Buffer
	if err == nil && panel != "" {
		err = s.tmpl().ExecuteTemplate(&buf, "panel-"+panel, v)
	} else if err == nil {
		v.Flash, v.FlashDetail = w.takeFlash(key, sess)
		v.Head = w.head(c)
		err = s.tmpl().ExecuteTemplate(&buf, "layout", v)
	}
	if err != nil {
		w.pageFailed(rw, r, route, err)
		return
	}
	w.reply(rw, r, route, http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

// pageFailed answers a page whose data or template failed: 404 for an id that does not exist, else 500.
func (w *serveWeb) pageFailed(rw http.ResponseWriter, r *http.Request, route string, err error) {
	if errors.Is(err, errWebNotFound) {
		w.text(rw, r, route, http.StatusNotFound, "not found")
		return
	}
	w.Log.Error("serve: web page failed", "path", route, "err", sanitize.Line(err.Error(), 200))
	// The raw error is in the log only (MIT-458); the page says what failed and what to do.
	w.text(rw, r, route, http.StatusInternalServerError, "Curia could not load this page. Reload to try again; the error is in the log.")
}

// takeFlash is the last write's result, shown once.
func (w *serveWeb) takeFlash(key [32]byte, sess servewebSession) (string, string) {
	if !w.Write || !w.Now().Before(sess.flashUntil) {
		return "", ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if s, ok := w.sessions[key]; ok {
		s.flash, s.flashDetail, s.flashUntil = "", "", time.Time{}
		w.sessions[key] = s
	}
	return sess.flash, sess.flashDetail
}

// static serves one embedded .css or .js file of webtmpl/, found by listing
// the directory so that the request never names a path.
func (w *serveWeb) static(rw http.ResponseWriter, r *http.Request, route string) {
	name := strings.TrimPrefix(route, "/static/")
	dir := "webtmpl"
	if v, ok := strings.CutPrefix(name, "vendor/"); ok { // the vendored xterm.js files (MIT-549)
		name, dir = v, "webtmpl/vendor"
	}
	es, _ := servewebFiles.ReadDir(dir)
	for _, e := range es {
		if e.Name() != name || !webStatic.MatchString(name) {
			continue
		}
		ctype := "text/css; charset=utf-8"
		if path.Ext(name) == ".js" {
			ctype = "text/javascript; charset=utf-8"
		}
		w.reply(rw, r, route, http.StatusOK, ctype, mustRead(servewebFiles, dir+"/"+e.Name()))
		return
	}
	w.text(rw, r, route, http.StatusNotFound, "not found")
}
