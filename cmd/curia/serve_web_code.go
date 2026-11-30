package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/transcript"
	"github.com/ZachFara/curia/internal/ui"
)

// The Code screen (decision 0048): a session's conversation as a chat, read
// from its transcript, and a box that types straight into the agent. It is the
// one place transcript text reaches the web, so serve.web_code switches it off.
func init() {
	off := func(w *serveWeb) bool { return !w.Code }
	panels := map[string]webData{"chat": webCodeChat}
	registerWebScreen(webScreen{
		Name: "code", Path: "/code", Title: "Code", Order: 18, Tmpl: webTmpl("code"),
		Assets: []string{"code.css"}, Off: off, Page: webCodeChat, Panels: panels,
	})
	registerWebScreen(webScreen{
		Name: "code-one", Path: "/code/{id}", Title: "Code", Tmpl: webTmpl("code"),
		Assets: []string{"code.css"}, Off: off, Page: webCodeChat, Panels: panels,
	})
}

const (
	codeWindow  = 200  // entries per page
	codeMaxText = 2000 // characters a message may have
)

type webCodeSess struct{ ID, Label, State string }

type webCodeEntry struct {
	Kind, Tool, Line, Answer string
	Toks                     []transcript.Tok // rendered markdown; the template draws a fixed set of tags
}

// codeModels and codeEfforts are the only values the pickers can type.
var (
	codeModels  = []string{"opus", "sonnet", "haiku"}
	codeEfforts = []string{"low", "medium", "high", "xhigh", "max"}
)

type webCodeOpt struct {
	N    int
	Text string
}

// webCodePerm is the permission prompt a waiting session shows: the question
// as drawn on its pane (it names the tool and its argument) and the options.
type webCodePerm struct {
	Question string
	Body     []string
	Options  []webCodeOpt
}

type webCodeSub struct{ Type, Desc, Age, Link, State string }

// webCodeSubHdr heads a sub-agent's view.
type webCodeSubHdr struct{ Type, Desc, State string }

type webCodeView struct {
	ID, Label, State, Glyph, Model, Dir, Tmux, Query string
	Sessions                                         []webCodeSess
	Entries                                          []webCodeEntry
	Earlier                                          int64
	Live, Working                                    bool
	Elapsed                                          string
	Context                                          int // percent; -1 unknown
	Running                                          []webCodeSub
	Finished                                         []webCodeSub
	Sub                                              *webCodeSubHdr
	Agent                                            string // the sub-agent's key, for links
	Perm                                             *webCodePerm
	Cmds                                             []webCodeCmd
	Models, Efforts                                  []string
	Pill, PillLabel                                  string // working, needs or idle; the status pill's state and word
	Dots                                             []int  // the pill's 7x7 grid
	CurModel                                         string // the entry of Models the session's model id names
}

func webCodeChat(w *serveWeb, c *webCtx) (any, error) {
	id := c.Param
	if id == "" {
		id = c.Query.Get("id")
	}
	ss, err := w.Store.ListSessions(c.Ctx, store.ListFilter{})
	if err != nil {
		return nil, err
	}
	live := slices.DeleteFunc(slices.Clone(ss), func(s model.Session) bool { return !codeLive(s) })
	needs := func(s model.Session) bool {
		return s.State == model.StateWaiting || s.State == model.StateNeedsDecision
	}
	slices.SortStableFunc(live, func(a, b model.Session) int { // who needs you first, then the most recent
		if needs(a) != needs(b) {
			if needs(a) {
				return -1
			}
			return 1
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	v := webCodeView{Context: -1}
	for _, s := range live {
		v.Sessions = append(v.Sessions, webCodeSess{servewebText(s.ID, 40), codeLabel(s), string(s.State)})
	}
	if id == "" && len(live) > 0 {
		id = live[0].ID
	}
	if id == "" {
		return v, nil
	}
	s, found, err := w.Store.GetSession(c.Ctx, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errWebNotFound
	}
	path, err := w.codeHead(c, &v, s)
	if err != nil {
		return nil, err
	}
	before, _ := strconv.ParseInt(c.Query.Get("before"), 10, 64)
	win, err := transcript.Chat(path, before, codeWindow)
	if err != nil {
		return nil, err
	}
	v.Earlier = win.Earlier
	for _, e := range win.Entries {
		v.Entries = append(v.Entries, codeEntry(e))
	}
	return v, w.codeSubs(c, &v, s.ID)
}

// codeHead fills the session's header and what goes with its box (commands,
// a permission prompt), or the sub-agent's view when ?agent= asks; it returns
// the transcript to read.
func (w *serveWeb) codeHead(c *webCtx, v *webCodeView, s model.Session) (string, error) {
	w.codeFill(c, v, s)
	agent := c.Query.Get("agent")
	if agent == "" {
		v.Cmds = codeCommands(s)
		if c.Write && (s.State == model.StateWaiting || s.State == model.StateNeedsDecision) {
			v.Perm = w.codePerm(c.Ctx, s)
		}
		return s.TranscriptPath, nil
	}
	v.Agent = url.QueryEscape(agent)
	v.Query += "&agent=" + v.Agent
	return w.codeSubView(c, v, s, agent)
}

func codeLive(s model.Session) bool {
	return s.State != model.StateEnded && s.State != model.StateStale
}

func codeLabel(s model.Session) string {
	return servewebText(filepath.Base(s.Repo)+"@"+s.Branch, servewebTextLimit)
}

func (w *serveWeb) codeFill(c *webCtx, v *webCodeView, s model.Session) {
	v.ID, v.Label, v.State, v.Glyph = servewebText(s.ID, 40), codeLabel(s), servewebText(string(s.State), 20), webZoomGlyph[s.State]
	v.Model, v.Live, v.Working = servewebText(s.Model, 40), codeLive(s), s.State == model.StateWorking
	v.Models, v.Efforts, v.Dots = codeModels, codeEfforts, make([]int, 49)
	v.Pill, v.PillLabel = "idle", "Idle"
	switch s.State {
	case model.StateWorking:
		v.Pill, v.PillLabel = "working", "Thinking"
	case model.StateWaiting, model.StateNeedsDecision:
		v.Pill, v.PillLabel = "needs", "Needs you"
	}
	for _, m := range codeModels {
		if strings.Contains(strings.ToLower(s.Model), m) {
			v.CurModel = m
		}
	}
	v.Query = "?id=" + url.QueryEscape(s.ID)
	v.Dir = servewebText(s.Cwd, servewebTextLimit)
	if h, err := os.UserHomeDir(); err == nil && h != "" && strings.HasPrefix(s.Cwd, h) {
		v.Dir = servewebText("~"+strings.TrimPrefix(s.Cwd, h), servewebTextLimit)
	}
	v.Tmux = servewebText(servewebTmux(s, servewebWindows(c.Ctx, w.Tmux)), 60)
	if s.ContextMax > 0 {
		v.Context = min(s.ContextUsed*100/s.ContextMax, 100)
	}
	v.Elapsed = ui.Age(s.UpdatedAt, c.Now)
}

func (w *serveWeb) codeSubs(c *webCtx, v *webCodeView, id string) error {
	subs, err := w.Store.ListSubagents(c.Ctx)
	for _, sub := range subs[id] {
		state := "running"
		if !sub.Running {
			state = servewebText(sub.Outcome, 20)
		}
		e := webCodeSub{servewebText(sub.AgentType, 40), servewebText(sub.Description, 80), ui.Age(sub.StartedAt, c.Now), codeSubLink(id, sub.Key), state}
		if sub.Running {
			v.Running = append(v.Running, e)
		} else {
			v.Finished = append(v.Finished, e)
		}
	}
	return err
}

var codeAgentKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func codeSubLink(session, key string) string {
	return "/code/" + url.PathEscape(session) + "?agent=" + url.QueryEscape(key)
}

// codeSubPath is where Claude Code keeps sub-agent key's transcript: a
// "subagents" directory beside the session's transcript file (the layout of
// the hook fixtures) or inside the directory named for the session. The first
// that exists wins; "" when the key is not a plain id or neither exists.
func codeSubPath(s model.Session, key string) string {
	if !codeAgentKey.MatchString(key) || s.TranscriptPath == "" {
		return ""
	}
	dir := filepath.Dir(s.TranscriptPath)
	for _, d := range []string{filepath.Join(dir, strings.TrimSuffix(filepath.Base(s.TranscriptPath), ".jsonl"), "subagents"), filepath.Join(dir, "subagents")} {
		root, err := os.OpenRoot(d) // the file name cannot leave d
		if err != nil {
			continue
		}
		st, err := root.Stat("agent-" + key + ".jsonl")
		_ = root.Close()
		if err == nil && st.Mode().IsRegular() {
			return filepath.Join(d, "agent-"+key+".jsonl")
		}
	}
	return ""
}

// codeEntry is one transcript entry for the page; prose is rendered markdown.
func codeEntry(e transcript.Entry) webCodeEntry {
	out := webCodeEntry{Kind: e.Kind, Tool: servewebText(e.Tool, 40), Answer: servewebText(e.Answer, 120)}
	switch e.Kind {
	case "tool", "note":
		out.Line = servewebText(e.Text, 120)
	default:
		out.Toks = transcript.Markdown(e.Text)
	}
	return out
}

// codeLiveSession is session id when it may be typed to, else the refusal;
// back is the page to return to.
func (w *serveWeb) codeLiveSession(ctx context.Context, id string) (s model.Session, back, refusal string) {
	back = "/code"
	s, found, err := w.Store.GetSession(ctx, id)
	if err != nil || !found {
		return s, back, "not sent: no such session"
	}
	back = "/code/" + url.PathEscape(s.ID)
	if !codeLive(s) {
		return s, back, "not sent: that session is not live"
	}
	return s, back, ""
}

// codeAction runs the Code routes that act on the pane: /code/send (the text,
// typed as it is: a message or a slash command, never labeled), /code/cmd (the model and effort pickers,
// which type /model x or /effort x) and /code/stop (Escape). No hold: the
// guards of every web write already ran.
func (w *serveWeb) codeAction(ctx context.Context, route, device string, f url.Values, now time.Time) (result, back string) {
	s, back, refusal := w.codeLiveSession(ctx, f.Get("session"))
	if refusal != "" {
		return refusal, back
	}
	text := strings.TrimSpace(f.Get("text"))
	switch route {
	case "/code/stop":
		return w.codeRaw(ctx, device, s, "", now), back
	case "/code/cmd":
		opts := map[string][]string{"model": codeModels, "effort": codeEfforts}
		if !slices.Contains(opts[f.Get("kind")], f.Get("value")) {
			return "not sent: unknown choice", back
		}
		return w.codeRaw(ctx, device, s, "/"+f.Get("kind")+" "+f.Get("value"), now), back
	case "/code/choose":
		n, _ := strconv.Atoi(f.Get("n"))
		if why := deliver.Choose(ctx, w.Store, w.Tmux, w.Log, s.ID, n, now); why != "" {
			return servewebText("not sent: "+why, 300), back
		}
		w.record(ctx, device, s.TaskID, "answered a prompt from Code", now)
		return "sent choice " + strconv.Itoa(n), back
	}
	if text == "" || utf8.RuneCountInString(text) > codeMaxText {
		return "not sent: empty or over " + strconv.Itoa(codeMaxText) + " characters", back
	}
	return w.codeRaw(ctx, device, s, text, now), back
}

// codeRaw types a slash command as it is, or (text "") presses Escape.
func (w *serveWeb) codeRaw(ctx context.Context, device string, s model.Session, text string, now time.Time) string {
	what, why := "interrupt", ""
	if text == "" {
		why = deliver.Interrupt(ctx, w.Store, w.Tmux, w.Log, s.ID, now)
	} else {
		what = servewebText(text, 80)
		why = deliver.Raw(ctx, w.Store, w.Tmux, w.Log, s.ID, text, now)
	}
	if why != "" {
		return servewebText("not sent: "+why, 300)
	}
	w.record(ctx, device, s.TaskID, "sent "+what+" from Code", now)
	return "sent " + what
}

// deliveryResult is the one line a delivery leaves for the page.
func (w *serveWeb) deliveryResult(id string, out model.MessageOutcome, err error) string {
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "typing", "err", sanitize.Line(err.Error(), 200))
		return servewebText(id+" queued for the agent's next stop; typing failed.", 300)
	}
	if out.Note != "" {
		return servewebText(id+" "+string(out.Message.Status)+": "+out.Note, 300)
	}
	return servewebText(id+" "+string(out.Message.Status), 100)
}

// codePerm reads the numbered prompt off the session's pane, or nil.
func (w *serveWeb) codePerm(ctx context.Context, s model.Session) *webCodePerm {
	if s.Pane == "" {
		return nil
	}
	capt, err := w.Tmux.CapturePane(ctx, s.Pane)
	if err != nil {
		return nil
	}
	d, ok := deliver.ParseDialog(capt.Screen)
	if !ok {
		return nil
	}
	p := &webCodePerm{Question: d.Question, Body: d.Body}
	for i, o := range d.Options {
		p.Options = append(p.Options, webCodeOpt{i + 1, o})
	}
	return p
}

// codeSubView makes v the read-only view of sub-agent key of s and returns
// its transcript path; an unknown sub-agent is a 404.
func (w *serveWeb) codeSubView(c *webCtx, v *webCodeView, s model.Session, key string) (string, error) {
	subs, err := w.Store.ListSubagents(c.Ctx)
	if err != nil {
		return "", err
	}
	for _, sub := range subs[s.ID] {
		if sub.Key == key {
			state := "running"
			if !sub.Running {
				state = servewebText(sub.Outcome, 20)
			}
			v.Sub = &webCodeSubHdr{servewebText(sub.AgentType, 40), servewebText(sub.Description, 120), state}
			v.Live, v.Perm, v.Cmds = false, nil, nil
			return codeSubPath(s, key), nil
		}
	}
	return "", errWebNotFound
}
