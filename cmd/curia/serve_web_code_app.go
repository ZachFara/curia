package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZachFara/curia/internal/mcp"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/transcript"
)

// The Code screen for app sessions (MIT-564, D-45): a claude child that curia serve drives, not a
// tmux pane. What needs a pane (the terminal's keys, a typed choice, Jump) is refused for them;
// everything else (conversation, timeline, sub-agents, cost, messages, review) reads the hooks'
// rows and works as for a terminal session.

// webCodePermCard is a tool call of an app session waiting for Allow or Deny.
type webCodePermCard struct {
	ID            int64
	Tool, Summary string
}

// codeKind is the call-out at the top of the session and the badge words.
func codeKind(s model.Session) string {
	switch {
	case s.Kind == model.SessionKindApp:
		return "App"
	case !codeOutside(s):
		return "Terminal"
	case codeClaudeApp(s.Cwd):
		return "Claude app"
	}
	return "Outside tmux"
}

// codeOutside is a session Curia only watches: not an app session and no tmux pane (MIT-601).
func codeOutside(s model.Session) bool { return s.Kind != model.SessionKindApp && s.Pane == "" }

// codeClaudeApp is true for a cwd under the Claude desktop app's folder.
func codeClaudeApp(cwd string) bool {
	h, err := os.UserHomeDir()
	return err == nil && h != "" && strings.HasPrefix(cwd, h+"/Library/Application Support/Claude/")
}

// codeAppFill sets what an app session's page shows: the call-out, whether its process runs, the
// permission cards. A terminal session gets its tmux call-out from codeFill.
func (w *serveWeb) codeAppFill(c *webCtx, v *webCodeView, s model.Session) error {
	v.Kind, v.App = codeKind(s), s.Kind == model.SessionKindApp
	if s.State != model.StateEnded {
		v.EndLabel = endLabel(s)
	}
	if !v.App {
		v.Callout = "Terminal session · tmux " + v.Tmux
		if v.Outside = codeOutside(s); v.Outside {
			v.Callout, v.Live, v.PTY = v.Kind+" · watch only", false, false
		}
		return nil
	}
	v.Live, v.PTY, v.Tmux = true, w.Term && w.Write && w.Code, ""
	v.Alive = w.Apps != nil && w.Apps.Running(s.ID)
	v.Callout = "App session · driven by Curia"
	if !v.Alive { // one short phrase: the strip has no room for a second line
		v.Callout, v.Working = "App session · not running", false // no process: nothing to Stop; the next message resumes it
	}
	v.Idle = s.State == model.StateIdle
	v.PermMode, _ = w.Store.SessionPermMode(c.Ctx, s.ID)
	ps, err := w.Store.PendingAppPermissions(c.Ctx, s.ID)
	for _, p := range ps {
		v.Perms = append(v.Perms, webCodePermCard{p.ID, servewebText(p.ToolName, 60), servewebText(appPermSummary(p.Input), 300)})
	}
	return err
}

// codeSentMerged is the window's entries, with an app session's own sent messages merged in on
// the newest page of its main conversation.
func (w *serveWeb) codeSentMerged(c *webCtx, s model.Session, before int64, win transcript.Window) []transcript.Entry {
	if w.Apps == nil || s.Kind != model.SessionKindApp || before != 0 || c.Query.Get("agent") != "" {
		return win.Entries
	}
	return codeMergeSent(win.Entries, w.Apps.Sent(s.ID), win.Earlier > 0)
}

// codeMergeSent puts the messages Curia sent to an app session into its conversation at their
// time, unless the transcript already has them (a user line with the same first line, not older
// than the send). earlier: the window is cut, so sends before its first entry belong above it.
func codeMergeSent(es []transcript.Entry, sent []appSent, earlier bool) []transcript.Entry {
	for _, m := range sent {
		first := sanitize.Line(transcript.FirstLine(strings.TrimSpace(m.Text)), 200)
		if earlier && len(es) > 0 && m.At.Before(es[0].At) {
			continue
		}
		if slices.ContainsFunc(es, func(e transcript.Entry) bool {
			return e.Kind == "user" && transcript.FirstLine(e.Text) == first && !e.At.Before(m.At.Add(-2*time.Second))
		}) {
			continue
		}
		at := slices.IndexFunc(es, func(e transcript.Entry) bool { return e.At.After(m.At) })
		if at < 0 {
			at = len(es)
		}
		es = slices.Insert(es, at, transcript.Entry{Kind: "user", Text: strings.TrimSpace(m.Text), At: m.At})
	}
	return es
}

// appPermSummary is the one line a permission card shows of a tool's input: the command or path
// when the input has one, else the compact JSON.
func appPermSummary(input string) string {
	var in map[string]any
	if json.Unmarshal([]byte(input), &in) == nil {
		for _, k := range []string{"command", "file_path", "path", "url", "pattern"} {
			if v, ok := in[k].(string); ok && v != "" {
				return v
			}
		}
	}
	return input
}

// codeAppAction runs the Code routes of an app session; ok false means the route is the same as
// for a terminal session (schedule, unqueue, term-new).
func (w *serveWeb) codeAppAction(ctx context.Context, route, device string, s model.Session, f url.Values, now time.Time) (result string, ok bool) {
	if s.Kind != model.SessionKindApp {
		return "", false
	}
	switch route {
	case "/code/stop":
		if err := w.appCall(func() error { return w.Apps.Interrupt(s.ID) }); err != nil {
			return servewebText("not interrupted: "+sanitize.Line(err.Error(), 200), 300), true
		}
		return w.codeResult(ctx, device, s, "interrupt", "", now), true
	case "/code/cmd":
		if f.Get("kind") == "permissions" {
			return w.codeAppPermMode(ctx, device, s, f.Get("value"), now), true
		}
		text := "/" + f.Get("kind") + " " + f.Get("value")
		if !validCodePick(f.Get("kind"), f.Get("value")) {
			return "not sent: unknown choice", true
		}
		return w.codePick(ctx, device, s, f, text, now), true
	case "/code/send":
		text := strings.TrimSpace(f.Get("text"))
		if text == "" || utf8.RuneCountInString(text) > codeMaxText {
			return "not sent: empty or over " + strconv.Itoa(codeMaxText) + " characters", true
		}
		return w.codeAppSend(ctx, device, s, text, now), true
	case "/code/perm":
		return w.codeAppPerm(ctx, device, s, f, now), true
	case "/code/open-term":
		return w.codeOpenTerm(ctx, device, s, now), true
	case "/code/choose", "/code/key", "/code/term-send":
		return "not sent: this is an app session; it has no terminal pane to type into", true
	}
	return "", false
}

// codePick sends a model or effort choice; an effort is also stored, so a resume keeps it.
func (w *serveWeb) codePick(ctx context.Context, device string, s model.Session, f url.Values, text string, now time.Time) string {
	res := w.codeAppSend(ctx, device, s, text, now)
	if f.Get("kind") == "effort" && !strings.HasPrefix(res, "not sent") {
		if err := w.Store.SetSessionEffort(ctx, s.ID, f.Get("value")); err != nil {
			w.Log.Warn("serve: effort not stored", "session", s.ID, "err", sanitize.Line(err.Error(), 200))
		}
	}
	return res
}

func validCodePick(kind, value string) bool {
	for _, v := range map[string][]string{"model": codeModels, "effort": codeEfforts}[kind] {
		if v == value {
			return true
		}
	}
	return false
}

// appCall runs fn when serve has an app registry.
func (w *serveWeb) appCall(fn func() error) error {
	if w.Apps == nil {
		return errNoApps
	}
	return fn()
}

var errNoApps = errors.New("this server cannot run app sessions")

// codeAppSend writes text (a message or a slash command) to the session's child, starting it
// again with --resume first when it is gone. Nothing queues: a busy child merges it at its next
// tool boundary.
func (w *serveWeb) codeAppSend(ctx context.Context, device string, s model.Session, text string, now time.Time) string {
	if err := w.appCall(func() error { return w.Apps.Send(ctx, s.ID, text) }); err != nil {
		w.Log.Warn("serve: app send failed", "session", s.ID, "err", sanitize.Line(err.Error(), 200))
		return servewebText("not sent: "+sanitize.Line(err.Error(), 200), 300)
	}
	return w.codeResult(ctx, device, s, servewebText(text, 80), "", now)
}

// codeContinue starts an app session in an outside session's folder from its history, forked so
// the original is never written by two processes, and returns the new session's page (MIT-601).
func (w *serveWeb) codeContinue(ctx context.Context, device string, f url.Values, now time.Time) (result, back string) {
	s, found, err := w.Store.GetSession(ctx, f.Get("session"))
	back = "/code"
	text := strings.TrimSpace(f.Get("text"))
	switch {
	case err != nil || !found:
		return "not continued: no such session", back
	case !w.Code || w.Apps == nil:
		return "not continued: " + errNoApps.Error(), back
	}
	back = "/code/" + url.PathEscape(s.ID)
	switch {
	case !codeOutside(s):
		return "not continued: Curia already drives this session", back
	case s.State == model.StateWorking:
		return "not continued: the session is working; wait until it is idle", back
	case utf8.RuneCountInString(text) > codeMaxText:
		return "not continued: over " + strconv.Itoa(codeMaxText) + " characters", back
	case codeFolderOK(s.Cwd) != nil:
		return "not continued: " + errCodeFolder.Error(), back
	}
	mdl := s.Model
	if mdl == "-" {
		mdl = ""
	}
	id, err := w.Apps.Fork(ctx, s.Cwd, mdl, s.ID, text)
	if err != nil {
		w.Log.Warn("serve: continue failed", "session", s.ID, "err", sanitize.Line(err.Error(), 200))
		return servewebText("not continued: "+sanitize.Line(err.Error(), 200), 300), back
	}
	w.record(ctx, device, s.TaskID, "continued "+s.ID+" in Curia as "+id, now)
	return "continued in Curia", "/code/" + url.PathEscape(id)
}

// codeAppPerm answers prompt f.id of session s with Allow or Deny (an optional message for the model).
func (w *serveWeb) codeAppPerm(ctx context.Context, device string, s model.Session, f url.Values, now time.Time) string {
	id, err := strconv.ParseInt(f.Get("id"), 10, 64)
	p, found, gerr := w.Store.GetAppPermission(ctx, id)
	if err != nil || gerr != nil || !found || p.SessionID != s.ID {
		return "not answered: no such prompt"
	}
	if p.Status != "pending" {
		return "Already " + map[string]string{"allow": "allowed", "deny": "denied", "timeout": "timed out"}[p.Status]
	}
	all := f.Get("answer") == "allowall"
	allow := all || f.Get("answer") == "allow"
	done, err := mcp.AnswerPermission(ctx, w.Store, id, allow, servewebText(f.Get("message"), 500), "", now)
	if err != nil || !done {
		return "not answered: it was already answered or timed out"
	}
	word := map[bool]string{true: "allowed", false: "denied"}[allow]
	w.record(ctx, device, s.TaskID, word+" "+p.ToolName+" from Code", now)
	if all {
		if msg := w.codeAppPermMode(ctx, device, s, "all", now); strings.HasPrefix(msg, "not") {
			return msg
		}
		return "allowed " + servewebText(p.ToolName, 60) + "; allowing all from now on"
	}
	return word + " " + servewebText(p.ToolName, 60)
}

var codePermModes = map[string]string{"ask": "Ask", "edits": "Accept edits", "all": "Allow all"}

// codeAppPermMode sets how the session answers permission prompts; Allow all also allows what waits.
func (w *serveWeb) codeAppPermMode(ctx context.Context, device string, s model.Session, mode string, now time.Time) string {
	if _, ok := codePermModes[mode]; !ok {
		return "not set: unknown choice"
	}
	err := w.Store.SetSessionPermMode(ctx, s.ID, mode)
	if err == nil && mode == "all" {
		err = w.Store.AllowPendingAppPermissions(ctx, s.ID, now)
	}
	if err != nil {
		return "not set: " + sanitize.Line(err.Error(), 200)
	}
	w.record(ctx, device, s.TaskID, "set permissions to "+codePermModes[mode]+" from Code", now)
	return "permissions: " + codePermModes[mode]
}

// codeOpenTerm hands an idle app session to tmux: stop the child, open a window running
// claude --resume in the session's folder, and flip the session to a terminal session (the
// hook then binds the pane). The folder must already be trusted by claude (spike MIT-563).
func (w *serveWeb) codeOpenTerm(ctx context.Context, device string, s model.Session, now time.Time) string {
	if s.State == model.StateWorking {
		return "not opened: the session is working; stop it or wait until it is idle"
	}
	if w.Apps == nil || w.Tmux == nil {
		return "not opened: " + errNoApps.Error()
	}
	name := appWindowName(s.ID)
	spec := tmux.WindowSpec{Session: w.appTmuxSession(ctx), Name: name, Dir: s.Cwd, Command: appTerminalLine("", s.ID)}
	w.Apps.Stop(s.ID)
	pane, err := w.Tmux.NewWindow(ctx, spec)
	if err != nil {
		return servewebText("not opened: "+sanitize.Line(err.Error(), 200)+"; the session resumes on your next message", 300)
	}
	if err := w.Store.SetSessionKind(ctx, s.ID, model.SessionKindTerminal); err != nil {
		w.Log.Warn("serve: open in terminal: kind not flipped", "session", s.ID, "err", sanitize.Line(err.Error(), 200))
	}
	w.record(ctx, device, s.TaskID, "opened an app session in terminal "+pane.ID+" from Code", now)
	return "opened in tmux " + pane.ID
}

// appWindowName is the tmux window name for an app session handed to a terminal:
// "curia-" and the id's first 8 letters, digits, '-' or '_' (tmux refuses others,
// such as the "…" servewebText adds when it shortens).
func appWindowName(id string) string {
	b := []byte("curia-")
	for i := 0; i < len(id) && len(b) < len("curia-")+8; i++ {
		if c := id[i]; c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			b = append(b, c)
		}
	}
	return string(b)
}

// appTmuxSession is the tmux session a new window goes to: "curia" when it runs, else the first one.
func (w *serveWeb) appTmuxSession(ctx context.Context) string {
	ps, err := w.Tmux.ListPanes(ctx)
	if err != nil || len(ps) == 0 {
		return "curia"
	}
	return appTmuxPick(ps)
}

// appTmuxPick prefers the "curia" tmux session; the first listed one can be
// any of the owner's (live test: a hand-over landed in "caffeinate").
func appTmuxPick(ps []tmux.Pane) string {
	for _, p := range ps {
		if p.Session == "curia" {
			return p.Session
		}
	}
	return ps[0].Session
}

// startApp is Plan's start: a new app session in folder whose first prompt is m's text; m is
// recorded as applied to the session. mdl and effort are "" for claude's defaults.
func (w *serveWeb) startApp(ctx context.Context, m model.Message, mdl, effort string, now time.Time) string {
	id, err := w.Apps.Start(ctx, m.TargetRepo, mdl, effort, m.Text)
	if err != nil {
		w.Log.Warn("serve: web action failed", "step", "app start", "err", sanitize.Line(err.Error(), 200))
		return m.ID + ": no app session was started"
	}
	if _, err = w.Store.ApplyMessage(ctx, m.ID, id, now); err != nil {
		w.Log.Warn("serve: web action failed", "step", "apply", "err", sanitize.Line(err.Error(), 200))
		return m.ID + ": the app session started but the message was not recorded"
	}
	return servewebText(m.ID+" started an app session ("+id+")", 200)
}
