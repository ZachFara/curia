package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/tmux"
)

// The Terminal view of the Code screen (MIT-494, decision D-34): a live mirror
// of the session's tmux pane (capture-pane -e) plus keys. No PTY, no socket.
// The colors become classes, never style attributes; the CSP blocks those.

// termKeys maps the key buttons to the names tmux.Client.Press takes.
var termKeys = map[string]string{"enter": "Enter", "esc": "Escape", "tab": "Tab", "up": "Up", "down": "Down"}

type termRun struct{ Class, Text string }

type webTermView struct {
	Runs []termRun
	Note string // why there is no screen
}

// termRuns turns a styled capture into runs of text with one class string each.
// It reads SGR (colors 0-15, bold, dim, italic, underline, reverse) and drops
// every other escape sequence.
// shortcut: colors 16-255 and RGB draw in the default color, upgrade if a TUI needs them.
func termRuns(styled string) []termRun {
	var runs []termRun
	var text strings.Builder
	st := termStyle{flags: map[string]bool{}}
	class := ""
	flush := func() {
		if text.Len() > 0 {
			runs = append(runs, termRun{class, text.String()})
			text.Reset()
		}
	}
	rs := []rune(styled)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == 0x1b && i+1 < len(rs) && rs[i+1] == '[':
			params, final, end := termCSI(rs, i+2)
			if final == 'm' {
				st.apply(params)
				if c := st.class(); c != class {
					flush()
					class = c
				}
			}
			i = end
		case r == 0x1b:
			i++ // another escape: it and the character after it
		case r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f && (r < 0x80 || r > 0x9f)):
			text.WriteRune(r)
		}
	}
	flush()
	return trimBlankTail(runs)
}

// trimBlankTail drops the blank rows capture-pane pads to the pane's height: the screen follows the bottom,
// so they would scroll the text out of view (MIT-545).
func trimBlankTail(runs []termRun) []termRun {
	for len(runs) > 0 {
		last := &runs[len(runs)-1]
		if last.Text = strings.TrimRight(last.Text, " \t\n"); last.Text != "" {
			break
		}
		runs = runs[:len(runs)-1]
	}
	return runs
}

// termCSI reads a control sequence whose parameters start at rs[i]: the
// parameters, the final character and the index of that character.
func termCSI(rs []rune, i int) (string, rune, int) {
	j := i
	for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
		j++
	}
	if j >= len(rs) {
		return "", 0, len(rs)
	}
	return string(rs[i:j]), rs[j], j
}

type termStyle struct {
	flags  map[string]bool
	fg, bg string
}

var termFlag = map[int]string{1: "bd", 2: "dm", 3: "it", 4: "ul", 7: "rv"}

func (s *termStyle) class() string {
	var c []string
	for _, f := range []string{"bd", "dm", "it", "ul", "rv"} {
		if s.flags[f] {
			c = append(c, f)
		}
	}
	for _, x := range []string{s.fg, s.bg} {
		if x != "" {
			c = append(c, x)
		}
	}
	return strings.Join(c, " ")
}

// apply reads one SGR parameter list.
func (s *termStyle) apply(params string) {
	ps := strings.Split(params, ";")
	for i := 0; i < len(ps); i++ {
		n, _ := strconv.Atoi(ps[i]) // "" is 0, a reset
		switch {
		case n == 0:
			clear(s.flags)
			s.fg, s.bg = "", ""
		case termFlag[n] != "":
			s.flags[termFlag[n]] = true
		case n == 22:
			s.flags["bd"], s.flags["dm"] = false, false
		case n == 23 || n == 24 || n == 27: // turn off 3, 4, 7
			s.flags[termFlag[n-20]] = false
		case n == 38 || n == 48:
			// 38;5;N takes two more parameters, 38;2;R;G;B four; their color is not drawn
			if i+1 < len(ps) && ps[i+1] == "5" {
				i += 2
			} else {
				i += 4
			}
		default:
			s.color(n)
		}
	}
}

// color sets the foreground (30-37, 90-97, 39) or background (40-47, 100-107, 49) n names.
func (s *termStyle) color(n int) {
	switch {
	case n >= 30 && n <= 37:
		s.fg = "f" + strconv.Itoa(n-30)
	case n >= 90 && n <= 97:
		s.fg = "f" + strconv.Itoa(n-82)
	case n >= 40 && n <= 47:
		s.bg = "b" + strconv.Itoa(n-40)
	case n >= 100 && n <= 107:
		s.bg = "b" + strconv.Itoa(n-92)
	case n == 39:
		s.fg = ""
	case n == 49:
		s.bg = ""
	}
}

// webCodeTerm is the Terminal view's panel: the pane's screen as runs.
func webCodeTerm(w *serveWeb, c *webCtx) (any, error) {
	id := c.Param
	if id == "" {
		id = c.Query.Get("id")
	}
	s, found, err := w.Store.GetSession(c.Ctx, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errWebNotFound
	}
	if !codeLive(s) || s.Pane == "" {
		return webTermView{Note: "This session is not live."}, nil
	}
	pane := s.Pane
	if p := c.Query.Get("pane"); p != "" {
		if !w.termPaneOK(c.Ctx, s, p) {
			return webTermView{Note: "This terminal is closed."}, nil
		}
		pane = p
	}
	capt, err := w.Tmux.CapturePane(c.Ctx, pane)
	if err != nil {
		return nil, err // the page keeps the last screen
	}
	return webTermView{Runs: termRuns(capt.Styled)}, nil
}

// termKey presses one of the key buttons. Like /code/stop it is not held: a key
// is what the Code box's Enter and Stop already are. Ctrl-C is held (termCtrlC).
func (w *serveWeb) termKey(ctx context.Context, device string, s model.Session, key, pane string, now time.Time) string {
	name, ok := termKeys[key]
	if !ok {
		return "not sent: unknown key"
	}
	return w.termPress(ctx, device, s, name, pane, now)
}

// termPress presses a key in the agent's pane (pane ""), or in one of its extra terminals.
func (w *serveWeb) termPress(ctx context.Context, device string, s model.Session, name, pane string, now time.Time) string {
	var why string
	switch {
	case pane == "":
		why = deliver.Key(ctx, w.Store, w.Tmux, w.Log, s.ID, name, now)
	case !w.termPaneOK(ctx, s, pane):
		why = "that terminal is closed"
	default:
		if err := w.Tmux.Press(ctx, pane, name); err != nil {
			why = "key failed: " + sanitize.Line(err.Error(), 200)
		}
	}
	if why != "" {
		return servewebText("not sent: "+why, 300)
	}
	w.record(ctx, device, s.TaskID, "pressed "+name+" from Code", now)
	return "pressed " + name
}

// termCtrlC is the held write: Ctrl-C stops a running tool or the agent, so it asks first.
var termCtrlC = webWrite{
	Prepare: func(w *serveWeb, c *webCtx, f url.Values) (string, error) {
		s, _, why := w.codeLiveSession(c.Ctx, f.Get("session"))
		if why != "" {
			return "", errors.New(strings.TrimPrefix(why, "not sent: "))
		}
		return "Press Ctrl-C in the terminal of " + codeLabel(s) + ". This interrupts the agent and may stop what it is running.", nil
	},
	Run: func(w *serveWeb, c *webCtx, f url.Values) (string, error) {
		s, _, why := w.codeLiveSession(c.Ctx, f.Get("session"))
		if why != "" {
			return why, nil
		}
		return w.termPress(c.Ctx, c.Device, s, "C-c", f.Get("pane"), c.Now), nil
	},
}

// The extra terminals (MIT-498): tmux windows named curia-term-<n> in the agent's
// tmux session, found in tmux on every render, so tabs survive a reload and a restart.
const termPrefix = "curia-term-"

type webCodeTab struct {
	Key, Label, Pane string
	Close            bool
	Held             string // the held id of this terminal's close, asked for inline
}

// codeTabSources build the tab strip in order; a later feature adds a function here.
var codeTabSources = []func(*serveWeb, context.Context, model.Session) []webCodeTab{
	func(*serveWeb, context.Context, model.Session) []webCodeTab {
		return []webCodeTab{{Key: "chat", Label: "Conversation"}}
	},
	(*serveWeb).termTabs,
}

func (w *serveWeb) codeTabs(ctx context.Context, s model.Session) (tabs []webCodeTab) {
	for _, src := range codeTabSources {
		tabs = append(tabs, src(w, ctx, s)...)
	}
	return tabs
}

// termPanes is the tmux session of s's pane and the panes of its curia-term windows.
func (w *serveWeb) termPanes(ctx context.Context, s model.Session) (session string, extra []tmux.Pane) {
	panes, err := w.Tmux.ListPanes(ctx)
	app := s.Kind == model.SessionKindApp // no pane of its own: its terminals go in the first tmux session (shared by app sessions)
	if err != nil || s.Pane == "" && !app {
		return "", nil
	}
	for _, p := range panes {
		if p.ID == s.Pane {
			session = p.Session
		}
	}
	if session == "" && app && len(panes) > 0 {
		session = panes[0].Session
	}
	for _, p := range panes {
		if session != "" && p.Session == session && strings.HasPrefix(p.WindowName, termPrefix) {
			extra = append(extra, p)
		}
	}
	return session, extra
}

func (w *serveWeb) termTabs(ctx context.Context, s model.Session) (tabs []webCodeTab) {
	_, extra := w.termPanes(ctx, s)
	for _, p := range extra {
		tabs = append(tabs, webCodeTab{Key: p.ID, Label: servewebText(strings.TrimPrefix(p.WindowName, "curia-"), 40), Pane: p.ID, Close: true})
	}
	return tabs
}

// termPaneOK reports whether pane is one of s's extra terminals: the only panes besides the agent's that the Code screen touches.
func (w *serveWeb) termPaneOK(ctx context.Context, s model.Session, pane string) bool {
	_, extra := w.termPanes(ctx, s)
	return slices.ContainsFunc(extra, func(p tmux.Pane) bool { return p.ID == pane })
}

// termAction runs /code/term-new and /code/term-send. Not held: they are the owner's
// own shell and do not touch the agent. Like every legacy route they exist only with serve.web_write.
func (w *serveWeb) termAction(ctx context.Context, route, device string, s model.Session, f url.Values, now time.Time) string {
	if route == "/code/term-new" {
		return w.termNew(ctx, device, s, now)
	}
	pane, text := f.Get("pane"), strings.TrimSpace(f.Get("text"))
	if !w.termPaneOK(ctx, s, pane) {
		return "not sent: that terminal is closed"
	}
	if err := w.Tmux.SendKeys(ctx, pane, text); err != nil {
		return servewebText("not sent: "+sanitize.Line(err.Error(), 200), 300)
	}
	w.record(ctx, device, s.TaskID, "typed a line in a terminal from Code", now)
	return "sent a line"
}

// termNew opens a shell in a new curia-term-<n> window of the agent's tmux session, in its directory.
func (w *serveWeb) termNew(ctx context.Context, device string, s model.Session, now time.Time) string {
	session, extra := w.termPanes(ctx, s)
	if session == "" {
		return "not opened: the session is not in tmux"
	}
	n := 1
	for slices.ContainsFunc(extra, func(p tmux.Pane) bool { return p.WindowName == termPrefix+strconv.Itoa(n) }) {
		n++
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	spec := tmux.WindowSpec{Session: session, Name: termPrefix + strconv.Itoa(n), Dir: s.Cwd, Command: []string{shell}}
	if _, err := w.Tmux.NewWindow(ctx, spec); err != nil {
		return servewebText("not opened: "+sanitize.Line(err.Error(), 200), 300)
	}
	w.record(ctx, device, s.TaskID, "opened "+spec.Name+" from Code", now)
	return "opened " + spec.Name
}

// termClose is the held write behind a terminal tab's close button. It kills only
// the pane of a curia-term window, so never the agent's.
var termClose = webWrite{
	Prepare: func(w *serveWeb, c *webCtx, f url.Values) (string, error) {
		if _, _, err := w.termTarget(c, f); err != nil {
			return "", err
		}
		return "Close this terminal. Whatever is running in it stops.", nil
	},
	Run: func(w *serveWeb, c *webCtx, f url.Values) (string, error) {
		s, pane, err := w.termTarget(c, f)
		if err != nil {
			return "", err
		}
		if err := w.Tmux.KillPane(c.Ctx, pane); err != nil {
			return "", err
		}
		w.record(c.Ctx, c.Device, s.TaskID, "closed a terminal from Code", c.Now)
		return "closed the terminal", nil
	},
}

func (w *serveWeb) termTarget(c *webCtx, f url.Values) (model.Session, string, error) {
	s, _, why := w.codeLiveSession(c.Ctx, f.Get("session"))
	if why != "" {
		return s, "", errors.New(strings.TrimPrefix(why, "not sent: "))
	}
	if pane := f.Get("pane"); w.termPaneOK(c.Ctx, s, pane) {
		return s, pane, nil
	}
	return s, "", errors.New("only a curia-term terminal can be closed here")
}
