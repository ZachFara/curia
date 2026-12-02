package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/notify"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/ui"
)

// The read-only web pages of `curia serve` (spec F26 part 1, Ruling 153). No
// route here changes anything but the login session in this process's memory.

//go:embed webtmpl/*
var servewebFiles embed.FS

var servewebLoginPage = mustRead(servewebFiles, "webtmpl/login.html")

func mustRead(fs embed.FS, name string) []byte {
	b, err := fs.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return b
}

// The web page's bounds.
const (
	servewebCookie       = "curia_session"
	servewebMaxFailures  = 5   // wrong tokens per address per minute before a wrong one is 429
	servewebMaxAddrs     = 128 // addresses the limiter remembers
	servewebMaxSessions  = 64
	servewebMaxWrites    = 20      // state-changing requests per device per minute
	servewebMaxWriteBody = 8 << 10 // bytes of a state-changing request
	servewebMaxLoginBody = 1 << 10
	servewebColumnCap    = 100 // cards per board column
	servewebRowCap       = 200 // rows of the timeline and the decision log
	servewebTextLimit    = 120
	servewebSince        = 24 * time.Hour
	servewebMaxReads     = 300 // page and panel reads per session per minute
	servewebCSP          = "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
)

type servewebOpts struct {
	Store     *store.Store
	Log       *slog.Logger
	Now       func() time.Time
	TTL       time.Duration   // a session cookie's lifetime
	PublicURL string          // serve.public_url, or the listener's own URL
	Tmux      tmux.Client     // delivers a confirmed message
	Write     bool            // serve.web_write
	Code      bool            // serve.web_code: the Code screen
	Apps      *appRegistry    // app sessions (MIT-564); nil in tests that have none
	Term      bool            // the real terminal is on (serve.web_terminal and the listener, see webTermEnabled)
	Activity  config.Activity // the timeline classifies time as `curia time` does
	CtxWarn   int             // context_warn_pct and context_crit_pct; 0 means 70 and 90
	CtxCrit   int
}

type servewebSession struct {
	device, hash string // the device and its token hash when the session began
	csrf         string // 256 random bits, made with the session (so rotated on every login)
	flash        string // the last result of a write, shown for a minute
	flashDetail  string // the raw error behind a failed write, under details
	flashUntil   time.Time
	exp          time.Time
}

type serveWeb struct {
	servewebOpts
	host, origin string
	secure       bool
	lim, wlim    *servewebLimiter // wrong tokens per address; writes per device
	rlim         *servewebLimiter // reads per session
	reg          *webRegistry
	hub          webHub
	beat         time.Duration // how often an event stream re-checks its session and asks the page to refetch

	mu       sync.Mutex
	sessions map[[32]byte]servewebSession // by SHA-256 of the cookie value
	held     map[string]webHeldAction     // by id; see serve_web_hold.go

	ptyCtx   context.Context // ends every open terminal
	ptyStop  context.CancelFunc
	ptyWG    sync.WaitGroup
	ptyN     map[string]int // open terminals by device
	ptyStart webPTYStart
	ptyShell webPTYShell
	heatSrc  webHeat
}

func servewebNew(o servewebOpts) *serveWeb {
	w := &serveWeb{
		servewebOpts: o, lim: servewebNewLimiter(servewebMaxFailures), wlim: servewebNewLimiter(servewebMaxWrites), rlim: servewebNewLimiter(servewebMaxReads),
		reg: webScreens, beat: 5 * time.Second, sessions: map[[32]byte]servewebSession{}, held: map[string]webHeldAction{},
		ptyN: map[string]int{}, ptyStart: webPTYTmux, ptyShell: webPTYLoginShell,
	}
	w.ptyCtx, w.ptyStop = context.WithCancel(context.Background())
	if u, err := url.Parse(o.PublicURL); err == nil {
		w.host, w.origin, w.secure = u.Host, u.Scheme+"://"+u.Host, u.Scheme == "https"
	}
	return w
}

// handles reports whether path is one of the web routes.
func (w *serveWeb) handles(path string) bool {
	switch {
	case path == "/login", strings.HasPrefix(path, "/login/"), path == "/events", path == webPTYRoute, path == "/usage", strings.HasPrefix(path, "/static/"), strings.HasPrefix(path, "/p/"):
		return true
	case strings.HasPrefix(path, "/w/"):
		return w.Write
	}
	if wr, ok := servewebWriteRoutes[path]; ok {
		return wr && w.Write
	}
	s, _ := w.reg.lookup(path)
	return s != nil && (w.Write || !s.WriteOnly)
}

func (w *serveWeb) reply(rw http.ResponseWriter, r *http.Request, route string, code int, ctype string, body []byte) {
	h := rw.Header()
	if ctype != "" {
		h.Set("Content-Type", ctype)
	}
	h.Set("Content-Length", fmt.Sprint(len(body)))
	rw.WriteHeader(code)
	_, _ = rw.Write(body)
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	w.Log.Info("serve: web", "remote", host, "method", serveMethod(r.Method), "path", route, "status", code)
}

func (w *serveWeb) text(rw http.ResponseWriter, r *http.Request, route string, code int, msg string) {
	w.reply(rw, r, route, code, "text/plain; charset=utf-8", []byte(msg+"\n"))
}

// ServeHTTP: headers, then Host and Origin (403), method (405), login, the
// session (401), and only then a page, panel, stream or static file.
func (w *serveWeb) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	h := rw.Header()
	h.Set("Content-Security-Policy", servewebCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin") // no-referrer makes browsers send "Origin: null" on same-origin form POSTs, which originOK refuses
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	route := r.URL.EscapedPath()
	if !w.originOK(r) {
		w.text(rw, r, route, http.StatusForbidden, "forbidden")
		return
	}
	if servewebWriteRoutes[route] && w.Write {
		w.action(rw, r, route)
		return
	}
	if route == "/usage" { // replaced by /charts (docs/web-app.md)
		http.Redirect(rw, r, "/charts", http.StatusFound)
		return
	}
	if w.method(rw, r, route) {
		return
	}
	if route == "/login" {
		w.reply(rw, r, route, http.StatusOK, "text/html; charset=utf-8", servewebLoginPage)
		return
	}
	if tok, ok := strings.CutPrefix(route, "/login/"); ok && r.Method == http.MethodGet {
		w.loginLink(rw, r, tok)
		return
	}
	key, sess, ok := w.authed(r)
	if !ok {
		w.text(rw, r, route, http.StatusUnauthorized, "unauthorized: log in at /login")
		return
	}
	if route == webPTYRoute && r.Method == http.MethodGet {
		w.ptyRoute(rw, r, sess)
		return
	}
	w.read(rw, r, route, key, sess)
}

// method answers the requests that are not a page read (login, held
// actions) or refuses a method the route does not take; it reports whether it
// answered.
func (w *serveWeb) method(rw http.ResponseWriter, r *http.Request, route string) bool {
	isW := strings.HasPrefix(route, "/w/")
	switch {
	case r.Method == http.MethodGet && !isW, r.Method == http.MethodHead && !isW:
		return false
	case r.Method == http.MethodPost && route == "/login":
		w.login(rw, r)
	case r.Method == http.MethodPost && isW:
		w.heldRoute(rw, r, route)
	default:
		allow := "GET, HEAD"
		switch {
		case route == "/login":
			allow += ", POST"
		case isW:
			allow = "POST"
		}
		rw.Header().Set("Allow", allow)
		w.text(rw, r, route, http.StatusMethodNotAllowed, "method not allowed")
	}
	return true
}

// postShape refuses a state-changing request a browser could send from
// another site: Sec-Fetch-Site (when sent) must be same-origin, an Origin must
// be present, and the body, if any, must be a form or JSON.
func (w *serveWeb) postShape(rw http.ResponseWriter, r *http.Request, route string) bool {
	if sfs := r.Header.Get("Sec-Fetch-Site"); len(r.Header.Values("Origin")) != 1 || sfs != "" && sfs != "same-origin" {
		w.text(rw, r, route, http.StatusForbidden, "forbidden")
		return false
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "application/x-www-form-urlencoded" && mt != "application/json" {
			w.text(rw, r, route, http.StatusUnsupportedMediaType, "unsupported media type")
			return false
		}
	}
	return true
}

// originOK: the Host is the public URL's host and an Origin, when sent, is its origin.
func (w *serveWeb) originOK(r *http.Request) bool {
	if w.host == "" || !strings.EqualFold(r.Host, w.host) {
		return false
	}
	o := r.Header.Values("Origin")
	return len(o) == 0 || len(o) == 1 && strings.EqualFold(o[0], w.origin)
}

// login exchanges a device token for a session cookie.
func (w *serveWeb) login(rw http.ResponseWriter, r *http.Request) {
	if !w.postShape(rw, r, "/login") {
		return
	}
	now := w.Now()
	r.Body = http.MaxBytesReader(rw, r.Body, servewebMaxLoginBody)
	_ = r.ParseForm()
	hash := notify.HashToken(r.PostForm.Get("token")) // a malformed token costs the same lookup
	devs, err := w.Store.Devices(r.Context())
	if err != nil {
		w.Log.Error("serve: web login failed", "err", sanitize.Line(err.Error(), 200))
		w.text(rw, r, "/login", http.StatusInternalServerError, "internal")
		return
	}
	dev := ""
	for _, d := range devs { // all of them, in constant time
		if subtle.ConstantTimeCompare([]byte(d.TokenSHA256), []byte(hash)) == 1 {
			dev = d.Name
		}
	}
	addr, _, _ := net.SplitHostPort(r.RemoteAddr)
	if dev == "" {
		if w.lim.limited(addr, now) {
			w.text(rw, r, "/login", http.StatusTooManyRequests, "too many attempts")
			return
		}
		w.lim.failed(addr, now)
		w.text(rw, r, "/login", http.StatusUnauthorized, "unauthorized")
		return
	}
	w.startSession(rw, r, dev, hash, now)
}

// loginLink is GET /login/<one-time>: a link `curia web` made, valid once. Anything else gets the login
// page with one short error, whichever way the link is bad.
func (w *serveWeb) loginLink(rw http.ResponseWriter, r *http.Request, tok string) {
	now := w.Now()
	addr, _, _ := net.SplitHostPort(r.RemoteAddr)
	if w.lim.limited(addr, now) {
		w.text(rw, r, "/login/", http.StatusTooManyRequests, "too many attempts")
		return
	}
	d, err := w.Store.UseWebLogin(r.Context(), notify.HashToken(tok), now)
	switch {
	case errors.Is(err, store.ErrBadToken):
		w.lim.failed(addr, now)
		page := bytes.Replace(servewebLoginPage, []byte("<h1>Curia</h1>"), []byte("<h1>Curia</h1>\n<p>That login link does not work. Run curia web again.</p>"), 1)
		w.reply(rw, r, "/login/", http.StatusUnauthorized, "text/html; charset=utf-8", page)
	case err != nil:
		w.Log.Error("serve: web login link failed", "err", sanitize.Line(err.Error(), 200))
		w.text(rw, r, "/login/", http.StatusInternalServerError, "internal")
	default:
		w.startSession(rw, r, d.Name, d.TokenSHA256, now)
	}
}

// startSession gives the browser a session cookie for device dev and sends it to /.
func (w *serveWeb) startSession(rw http.ResponseWriter, r *http.Request, dev, hash string, now time.Time) {
	value, err := w.newSession(dev, hash, now)
	if err != nil {
		w.text(rw, r, "/login", http.StatusInternalServerError, "internal")
		return
	}
	ck := &http.Cookie{
		Name: servewebCookie, Value: value, Path: "/", MaxAge: int(w.TTL.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: true,
	}
	ck.Secure = w.secure || r.TLS != nil // plain HTTP only when the public URL is plain HTTP
	http.SetCookie(rw, ck)
	rw.Header().Set("Location", "/sessions") // Overview is the home page (MIT-397)
	w.reply(rw, r, "/login", http.StatusSeeOther, "", nil)
}

func (w *serveWeb) newSession(dev, hash string, now time.Time) (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	value := base64.RawURLEncoding.EncodeToString(b)
	w.mu.Lock()
	defer w.mu.Unlock()
	for k, s := range w.sessions {
		if !now.Before(s.exp) {
			delete(w.sessions, k)
		}
	}
	for len(w.sessions) >= servewebMaxSessions { // the one that ends soonest
		var oldest [32]byte
		first := true
		for k, s := range w.sessions {
			if first || s.exp.Before(w.sessions[oldest].exp) {
				oldest, first = k, false
			}
		}
		delete(w.sessions, oldest)
	}
	c := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, c); err != nil {
		return "", err
	}
	w.sessions[sha256.Sum256([]byte(value))] = servewebSession{device: dev, hash: hash, csrf: base64.RawURLEncoding.EncodeToString(c), exp: now.Add(w.TTL)}
	return value, nil
}

// authed: a live session whose device still holds the same token.
func (w *serveWeb) authed(r *http.Request) ([32]byte, servewebSession, bool) {
	c, err := r.Cookie(servewebCookie)
	if err != nil {
		return [32]byte{}, servewebSession{}, false
	}
	key := sha256.Sum256([]byte(c.Value))
	w.mu.Lock()
	s, ok := w.sessions[key]
	w.mu.Unlock()
	if !ok || !w.Now().Before(s.exp) {
		return key, s, false
	}
	devs, err := w.Store.Devices(r.Context())
	if err != nil {
		return key, s, false
	}
	for _, d := range devs {
		if d.Name == s.device && subtle.ConstantTimeCompare([]byte(d.TokenSHA256), []byte(s.hash)) == 1 {
			return key, s, true
		}
	}
	return key, s, false
}

// servewebLimiter counts wrong tokens per remote address in one-minute windows.
type servewebLimiter struct {
	max int // events per window before limited
	mu  sync.Mutex
	m   map[string]*servewebWindow
}

type servewebWindow struct {
	minute time.Time
	n      int
}

func servewebNewLimiter(limit int) *servewebLimiter {
	return &servewebLimiter{max: limit, m: map[string]*servewebWindow{}}
}

func (l *servewebLimiter) size() int { l.mu.Lock(); defer l.mu.Unlock(); return len(l.m) }

func (l *servewebLimiter) limited(addr string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.m[addr]
	return e != nil && e.minute.Equal(now.Truncate(time.Minute)) && e.n >= l.max
}

func (l *servewebLimiter) failed(addr string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := now.Truncate(time.Minute)
	e := l.m[addr]
	if e == nil {
		for k, o := range l.m { // make room: stale windows first, then any one
			if len(l.m) < servewebMaxAddrs {
				break
			}
			if !o.minute.Equal(m) {
				delete(l.m, k)
			}
		}
		for k := range l.m {
			if len(l.m) < servewebMaxAddrs {
				break
			}
			delete(l.m, k)
		}
		e = &servewebWindow{}
		l.m[addr] = e
	}
	if !e.minute.Equal(m) {
		e.minute, e.n = m, 0
	}
	e.n++
}

// servewebText is agent or imported text as a page shows it: cleaned and bounded.
func servewebText(s string, limit int) string { return ui.Cell(sanitize.Line(s, limit)) }
