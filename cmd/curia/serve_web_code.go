package main

import (
	"cmp"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/hook"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/transcript"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The Code screen (decision 0048): a session's conversation as a chat, read
// from its transcript, and a box that types straight into the agent. It is the
// one place transcript text reaches the web, so serve.web_code switches it off.
func init() {
	off := func(w *serveWeb) bool { return !w.Code }
	panels := map[string]webData{"chat": webCodeChat, "term": webCodeTerm}
	writes := map[string]webWrite{"ctrlc": termCtrlC, "closeterm": termClose}
	registerWebScreen(webScreen{
		Name: "code", Path: "/code", Title: "Code", Order: 18, Tmpl: webTmpl("code") + webTmpl("term"),
		Assets: []string{"code.css"}, Off: off, Page: webCodeChat, Panels: panels,
	})
	registerWebScreen(webScreen{ // before code-one: lookup takes the first match, and {id} would claim "new"
		Name: "code-new", Path: "/code/new", Title: "New session", Tmpl: webTmpl("code_new"), WriteOnly: true,
		Assets: []string{"code.css"}, Off: func(w *serveWeb) bool { return !w.Code || w.Apps == nil }, Page: webCodeNewPage,
	})
	registerWebScreen(webScreen{
		Name: "code-one", Path: "/code/{id}", Title: "Code", Tmpl: webTmpl("code") + webTmpl("term"),
		Assets: []string{"code.css"}, Off: off, Page: webCodeChat, Panels: panels, Writes: writes,
	})
}

const (
	codeWindow  = 200  // entries per page
	codeMaxText = 2000 // characters a message may have
)

type webCodeSess struct{ ID, Label, State, Kind string }

type webCodeEntry struct {
	Kind, Tool, Line, Answer string
	ID, Link                 string // a tool call's stable id; the sub-agent view an Agent call opened ("" if no transcript)
	Input, InputMore         string // the call's input and result, cut with the rest behind "show all"
	Result, ResultMore       string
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

// webCodePending is a message the owner sent that the agent has not received.
type webCodePending struct {
	ID, Text string
	Command  bool   // a held slash command, typed when the agent is idle
	Why      string // what the pane shows that holds it, "" when unknown
	Since    string // how long it has waited, e.g. "3m"
	Stuck    bool   // waiting over a minute: the page offers Retry
	Session  string // the session's id and label, for the Overview
	Label    string
}

// codeStuckAfter is how long a queued message waits before the page shows since when and offers Retry.
const codeStuckAfter = time.Minute

type webCodeSub struct{ Type, Desc, Age, Link, State, Tokens, Status string }

// webCodeSubHdr heads a sub-agent's view.
type webCodeSubHdr struct{ Type, Desc, State string }

type webCodeView struct {
	ID, Label, State, Glyph, Model, Dir, Tmux, Query string
	PTY                                              bool // the real terminal is on for this page (MIT-549)
	Sessions                                         []webCodeSess
	CanNew                                           bool // New session is offered
	Entries                                          []webCodeEntry
	Earlier                                          int64
	Live, Working                                    bool
	Elapsed                                          string
	Context                                          int // percent; -1 unknown
	CtxClass, CtxWord                                string
	Running                                          []webCodeSub
	Finished                                         []webCodeSub
	Sub                                              *webCodeSubHdr
	Agent                                            string // the sub-agent's key, for links
	Perm                                             *webCodePerm
	Cmds                                             []webCodeCmd
	Models, Efforts                                  []string
	Pending                                          []webCodePending // queued, not yet received by the agent
	Scheduled                                        []webCodeSched   // "Send at…" messages waiting for their time
	SendAt                                           string           // the date-time field default: now + 1 h, next 5 minutes, local
	ResetAt                                          string           // when the usage limit resets, "" if unknown
	Pill, PillLabel                                  string           // working, needs or idle; the status pill's state and word
	Tabs                                             []webCodeTab
	Heat                                             float64 // 0..1: how hard Claude is used now, for the grid's speed and color
	HeatTip                                          string
	Dots                                             []int  // the pill's 7x7 grid
	CurModel                                         string // the entry of Models the session's model id names
	Outside                                          bool   // Curia can only watch this session (MIT-601)
	Kind, Callout, EndLabel                          string // App or Terminal; the strip's call-out text; the End button's word ("" when ended)
	Starting                                         bool   // an app session whose transcript does not exist yet (MIT-586)
	App, Alive, Idle                                 bool   // an app session; its process is alive; it is idle (MIT-564)
	Perms                                            []webCodePermCard
	PermMode                                         string // an app session: ask, edits or all
	kept                                             string // a finished sub-agent's stored transcript, when its file is gone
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
	v := w.codeBlankView()
	for _, s := range live {
		v.Sessions = append(v.Sessions, webCodeSess{servewebText(s.ID, 40), codeLabel(s), string(s.State), codeKind(s)})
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
	win, err := v.chat(path, before)
	if err != nil {
		return nil, err
	}
	v.Earlier = win.Earlier
	for _, e := range w.codeSentMerged(c, s, before, win) {
		v.Entries = append(v.Entries, codeEntryFor(s, e))
	}
	v.Starting = codeStarting(v, c, before, win)
	return v, w.codeSubs(c, &v, s)
}

// codeStarting is true for an app session whose process runs but whose transcript has no text yet.
func codeStarting(v webCodeView, c *webCtx, before int64, win transcript.Window) bool {
	return v.App && v.Alive && before == 0 && c.Query.Get("agent") == "" && len(win.Entries) == 0
}

// codeEntryFor is codeEntry, linking an Agent call to its sub-agent's view
// when that sub-agent has a transcript.
func codeEntryFor(s model.Session, e transcript.Entry) webCodeEntry {
	ce := codeEntry(e)
	if e.Agent != "" && codeSubPath(s, e.Agent) != "" {
		ce.Link = codeSubLink(s.ID, e.Agent)
	}
	return ce
}

// codeHead fills the session's header and what goes with its box (commands,
// a permission prompt), or the sub-agent's view when ?agent= asks; it returns
// the transcript to read.
func (w *serveWeb) codeHead(c *webCtx, v *webCodeView, s model.Session) (string, error) {
	if err := w.codeFill(c, v, s); err != nil {
		return "", err
	}
	agent := c.Query.Get("agent")
	if agent == "" {
		v.Cmds = codeCommands(s)
		if c.Write && (s.State == model.StateWaiting || s.State == model.StateNeedsDecision) {
			v.Perm = w.codePerm(c.Ctx, s)
		}
		var err error
		if v.Pending, err = w.codePending(c.Ctx, s, c.Now); err == nil {
			v.Scheduled, err = w.codeScheduled(c.Ctx, s.ID)
		}
		v.SendAt = codeSendAt(c.Now)
		if t := w.codeResetAt(c.Ctx, c.Now); !t.IsZero() {
			v.ResetAt = t.Local().Format("15:04")
		}
		return s.TranscriptPath, err
	}
	v.Agent = url.QueryEscape(agent)
	v.Query += "&agent=" + v.Agent
	return w.codeSubView(c, v, s, agent)
}

func codeLive(s model.Session) bool {
	return s.State != model.StateEnded && s.State != model.StateStale
}

// codeLabel names a session in the Code list. A session started in the home
// folder can adopt the repository of a worktree it later visits, so it keeps
// "~" in its name, and one with no repository shows its folder, not ".@".
func codeLabel(s model.Session) string {
	dir := servewebDir(s)
	name := filepath.Base(s.Repo) + "@" + s.Branch
	switch {
	case s.Repo == "":
		name = cmp.Or(dir, "session "+shortSessionID(s.ID))
	case dir == "~":
		name += " · ~"
	}
	return servewebText(name, servewebTextLimit)
}

func (w *serveWeb) codeFill(c *webCtx, v *webCodeView, s model.Session) error {
	v.ID, v.Label, v.State, v.Glyph = servewebText(s.ID, 40), codeLabel(s), servewebText(string(s.State), 20), webZoomGlyph[s.State]
	v.Model, v.Live = servewebText(s.Model, 40), codeLive(s)
	v.Models, v.Efforts, v.Dots = codeModels, codeEfforts, make([]int, 49)
	codePillFor(v, s)
	v.Heat, v.HeatTip = w.heatNow(c.Ctx, c.Now)
	for _, m := range codeModels {
		if strings.Contains(strings.ToLower(s.Model), m) {
			v.CurModel = m
		}
	}
	v.Query = "?id=" + url.QueryEscape(s.ID)
	if b := c.Query.Get("before"); b != "" { // a refetch must keep the older window the reader loaded
		v.Query += "&before=" + url.QueryEscape(b)
	}
	v.PTY = w.Term && w.Write && w.Code && codeLive(s)
	v.Tabs = w.codeTabs(c.Ctx, s)
	held := w.heldPanes(c.Key, c.Now)
	for i := range v.Tabs {
		v.Tabs[i].Held = held[v.Tabs[i].Pane]
	}
	v.Dir = servewebText(s.Cwd, servewebTextLimit)
	if h, err := os.UserHomeDir(); err == nil && h != "" && strings.HasPrefix(s.Cwd, h) {
		v.Dir = servewebText("~"+strings.TrimPrefix(s.Cwd, h), servewebTextLimit)
	}
	v.Tmux = servewebText(servewebTmux(s, servewebWindows(c.Ctx, w.Tmux)), 60)
	if s.ContextMax > 0 {
		v.Context = min(s.ContextUsed*100/s.ContextMax, 100)
		v.CtxClass, v.CtxWord = w.servewebCtxLevel(float64(v.Context))
	}
	v.Elapsed = ui.Age(s.UpdatedAt, c.Now)
	return w.codeAppFill(c, v, s)
}

func (w *serveWeb) codeSubs(c *webCtx, v *webCodeView, s model.Session) error {
	id := s.ID
	if err := hook.ReapSubagents(c.Ctx, w.Store, c.Now); err != nil {
		return err
	}
	subs, err := w.Store.ListSubagents(c.Ctx)
	for _, sub := range subs[id] {
		state := "running"
		if !sub.Running {
			state = servewebText(sub.Outcome, 20)
		}
		e := webCodeSub{servewebText(sub.AgentType, 40), servewebText(sub.Description, 80), servewebSubAge(sub, c.Now), "", state, "", ""}
		if sub.HasChat || codeSubPath(s, sub.FileID()) != "" { // no transcript, no link
			e.Link = codeSubLink(id, sub.Key)
		}
		codeSubStatus(s, sub, &e)
		if sub.Running {
			v.Running = append(v.Running, e)
		} else {
			v.Finished = append(v.Finished, e)
		}
	}
	return err
}

// codeSubStatus fills a sub-agent row's status and tokens. A running one reads
// the tail of its live transcript (the last text line or tool call, the latest
// usage); without that, and for a finished one, the last tool call once its
// transcript was summarized, else the description.
func codeSubStatus(s model.Session, sub model.Subagent, e *webCodeSub) {
	e.Status = e.Desc
	n := sub.TokensIn + sub.TokensOut
	if sub.Running {
		if live, _ := transcript.Live(codeSubPath(s, sub.FileID())); live.Line != "" { // a read error keeps the description
			e.Status, n = live.Line, live.Tokens
		}
	} else if sub.LastTool != "" {
		e.Status = "Last tool: " + servewebText(sub.LastTool, 40)
	}
	if n > 0 {
		e.Tokens = usage.TokensCell(int(min(n, 1<<31-1)), true)
	}
}

func codeSubLink(session, key string) string {
	return "/code/" + url.PathEscape(session) + "?agent=" + url.QueryEscape(key)
}

func codeSubPath(s model.Session, key string) string {
	return transcript.SubagentPath(s.TranscriptPath, key)
}

// codeEntry is one transcript entry for the page; prose is rendered markdown.
func codeEntry(e transcript.Entry) webCodeEntry {
	out := webCodeEntry{Kind: e.Kind, Tool: servewebText(e.Tool, 40), Answer: servewebText(e.Answer, 120)}
	switch e.Kind {
	case "tool", "note":
		out.Line = servewebText(e.Text, 120)
		out.ID, out.Input, out.InputMore, out.Result, out.ResultMore = servewebText(e.ID, 80), e.Input, e.InputMore, e.Result, e.ResultMore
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
	if codeOutside(s) {
		return s, back, "not sent: Curia can only watch this session; continue it in Curia first"
	}
	if !codeLive(s) && s.Kind != model.SessionKindApp { // an app session resumes on the next send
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
	if result, ok := w.codeAppAction(ctx, route, device, s, f, now); ok {
		return result, back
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
	case "/code/key":
		return w.termKey(ctx, device, s, f.Get("key"), f.Get("pane"), now), back
	case "/code/term-new", "/code/term-send":
		return w.termAction(ctx, route, device, s, f, now), back
	case "/code/schedule", "/code/schedule-cancel":
		return w.codeSchedRoute(ctx, route, device, s, f, now), back
	case "/code/unqueue", "/code/retry":
		return w.codeQueued(ctx, route, device, s, f.Get("id"), now), back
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
	if strings.HasPrefix(text, "/") {
		return w.codeRaw(ctx, device, s, text, now), back
	}
	return w.codeSend(ctx, device, s, text, now), back
}

// codeSend types the owner's text when the pane can take it and otherwise
// queues it as a message the agent reads at its next stop (check_messages), so
// a busy agent never drops it. A slash command never goes this way: codeRaw
// types or holds it.
func (w *serveWeb) codeSend(ctx context.Context, device string, s model.Session, text string, now time.Time) string {
	busy, why := deliver.RawOrBusy(ctx, w.Store, w.Tmux, w.Log, s.ID, text, now)
	if !busy {
		return w.codeResult(ctx, device, s, servewebText(text, 80), why, now)
	}
	clean, err := message.Normalize(text)
	if err != nil {
		return servewebText("not sent: "+sayTextError().Error(), 300)
	}
	m := sayPlanRow(sayPlan{}, clean, model.KindInstruction, model.MsgQueued, model.RoutedManual, now)
	m.TargetSession, m.TargetTask, m.TargetRepo = s.ID, s.TaskID, s.Repo
	if _, err := w.Store.CreateMessage(ctx, m); err != nil {
		w.Log.Warn("serve: web action failed", "step", "queue", "err", sanitize.Line(err.Error(), 200))
		return servewebText("not sent: "+why+"; and it could not be queued", 300)
	}
	w.record(ctx, device, s.TaskID, "queued a message from Code", now)
	return servewebText("queued: the agent is busy ("+why+"); it reads this at its next stop", 300)
}

// codeQueued retries (types now) or withdraws one still-queued message of session s.
func (w *serveWeb) codeQueued(ctx context.Context, route, device string, s model.Session, id string, now time.Time) string {
	if route == "/code/retry" {
		return w.codeRetry(ctx, device, s, id, now)
	}
	return w.codeUnqueue(ctx, device, s, id, now)
}

// codeUnqueue withdraws one still-queued message of session s.
func (w *serveWeb) codeUnqueue(ctx context.Context, device string, s model.Session, id string, now time.Time) string {
	m, found, err := w.Store.GetMessage(ctx, id)
	if err != nil || !found || m.TargetSession != s.ID || m.Sender != model.SenderUser {
		return "not canceled: no such queued message"
	}
	if _, err := w.Store.CancelMessage(ctx, id); err != nil {
		return "not canceled: the agent already has it"
	}
	w.record(ctx, device, s.TaskID, "canceled queued message "+id+" from Code", now)
	return "canceled; nothing was sent"
}

// codeRaw types a slash command as it is, holds it when the pane cannot take
// it yet, or (text "") presses Escape.
func (w *serveWeb) codeRaw(ctx context.Context, device string, s model.Session, text string, now time.Time) string {
	if text == "" {
		return w.codeResult(ctx, device, s, "interrupt", deliver.Interrupt(ctx, w.Store, w.Tmux, w.Log, s.ID, now), now)
	}
	busy, why := deliver.SlashOrBusy(ctx, w.Store, w.Tmux, w.Log, s.ID, text, now)
	if !busy {
		return w.codeResult(ctx, device, s, servewebText(text, 80), why, now)
	}
	// Held, not refused: the monitor types it the first tick the agent is idle with an empty box.
	m := sayPlanRow(sayPlan{}, text, model.KindCommand, model.MsgQueued, model.RoutedManual, now)
	m.TargetSession, m.TargetTask, m.TargetRepo = s.ID, s.TaskID, s.Repo
	if _, err := w.Store.CreateMessage(ctx, m); err != nil {
		w.Log.Warn("serve: web action failed", "step", "hold", "err", sanitize.Line(err.Error(), 200))
		return servewebText("not sent: "+why+"; and it could not be held", 300)
	}
	w.record(ctx, device, s.TaskID, "held "+text+" from Code", now)
	return servewebText("waiting to run "+text+": the agent is busy ("+why+")", 300)
}

// codeResult is the line a typed (or refused) action leaves: why is the refusal, or "".
func (w *serveWeb) codeResult(ctx context.Context, device string, s model.Session, what, why string, now time.Time) string {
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
		if sub.Key == key || sub.AgentID == key { // a link names either
			path := codeSubPath(s, sub.FileID())
			if v.kept, err = w.codeKept(c.Ctx, s.ID, sub, path); err != nil {
				return "", err
			}
			state := "running"
			if !sub.Running {
				state = servewebText(sub.Outcome, 20)
			}
			v.Sub = &webCodeSubHdr{servewebText(sub.AgentType, 40), servewebText(sub.Description, 120), state}
			v.Live, v.Perm, v.Cmds = false, nil, nil
			return path, nil
		}
	}
	return "", errWebNotFound
}

// codeKept is the copy of a finished sub-agent's transcript kept at stop, when
// its file is gone (Claude Code cleaned it up); "" otherwise.
func (w *serveWeb) codeKept(ctx context.Context, session string, sub model.Subagent, path string) (string, error) {
	if path != "" || !sub.HasChat {
		return "", nil
	}
	return w.Store.SubagentChat(ctx, session, sub.Key)
}

// chat is the conversation window: the file's, or the kept copy when there is no file.
func (v *webCodeView) chat(path string, before int64) (transcript.Window, error) {
	if path == "" && v.kept != "" {
		return transcript.ChatBlob(v.kept, before, codeWindow), nil
	}
	return transcript.Chat(path, before, codeWindow)
}

// codePending is the user's messages to session id still queued: sent, not yet
// handed to the agent. Delivered or canceled ones are gone (the transcript shows them).
func (w *serveWeb) codePending(ctx context.Context, s model.Session, now time.Time) ([]webCodePending, error) {
	id := s.ID
	ms, err := w.Store.ListMessages(ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgQueued}})
	var out []webCodePending
	for _, m := range ms {
		if m.TargetSession == id && m.Sender == model.SenderUser && (m.Kind == model.KindInstruction || m.Kind == model.KindCommand) {
			out = append(out, webCodePending{
				ID: m.ID, Text: servewebText(m.Text, codeMaxText), Command: m.Kind == model.KindCommand,
				Since: ui.Age(m.CreatedAt, now), Stuck: now.Sub(m.CreatedAt) >= codeStuckAfter,
				Session: s.ID, Label: sessionLabel(s),
			})
		}
	}
	if len(out) > 0 {
		why := w.codeWhy(ctx, s)
		for i := range out {
			out[i].Why = why
		}
	}
	return out, err
}

// codeWhy is what the pane of s shows that holds a queued message ("" when unknown).
// The store keeps no refusal note; the pane says it again (a read, never a key).
func (w *serveWeb) codeWhy(ctx context.Context, s model.Session) string {
	why := ""
	if s.Pane != "" {
		if capt, err := w.Tmux.CapturePane(ctx, s.Pane); err == nil {
			why = deliver.WaitReason(capt)
		}
	}
	if why == "" && s.State == model.StateWorking {
		why = "the agent is busy"
	}
	return why
}

// codeRetry types queued message id now if the pane takes it, and says why not otherwise.
func (w *serveWeb) codeRetry(ctx context.Context, device string, s model.Session, id string, now time.Time) string {
	m, found, err := w.Store.GetMessage(ctx, id)
	if err != nil || !found || m.TargetSession != s.ID || m.Sender != model.SenderUser || m.Status != model.MsgQueued {
		return "not sent: no such queued message"
	}
	out, err := deliver.Message(ctx, w.Store, w.Tmux, w.Log, id, now)
	if err != nil || out.Message.Status != model.MsgDelivered {
		why := out.Note
		if why == "" {
			why = "still waiting"
		}
		return servewebText("not sent: "+why, 300)
	}
	w.record(ctx, device, s.TaskID, "retried queued message "+id+" from Code", now)
	return "sent " + id
}

// codePillFor sets the composer's status pill: Thinking while the main agent
// works; while only its sub-agents work the grid keeps going, labeled so
// (v.Working stays false, so no Stop).
func codePillFor(v *webCodeView, s model.Session) {
	v.Working = s.State == model.StateWorking
	v.Pill, v.PillLabel = "idle", "Idle"
	switch s.State {
	case model.StateWorking:
		v.Pill, v.PillLabel = "working", "Thinking"
	case model.StateWaiting, model.StateNeedsDecision:
		v.Pill, v.PillLabel = "needs", "Needs you"
	default:
		if s.SubagentsActive > 0 {
			v.Pill, v.PillLabel = "working", overviewCount(s.SubagentsActive, "sub-agent")+" working"
		}
	}
}
