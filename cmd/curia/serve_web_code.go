package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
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

const codeWindow = 200 // entries per page

type webCodeSess struct{ ID, Label, State string }

type webCodeBlock struct {
	Pre  bool
	Text string
}

type webCodeEntry struct {
	Kind, Tool, Answer string
	Blocks             []webCodeBlock
}

type webCodeSub struct{ Type, Desc, Age string }

type webCodeView struct {
	ID, Label, State, Glyph, Model, Dir, Tmux, Query string
	Sessions                                         []webCodeSess
	Entries                                          []webCodeEntry
	Earlier                                          int64
	Live, Working                                    bool
	Elapsed                                          string
	Context                                          int // percent; -1 unknown
	Running                                          []webCodeSub
	Finished                                         int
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
	slices.SortStableFunc(live, func(a, b model.Session) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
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
	w.codeFill(c, &v, s)
	before, _ := strconv.ParseInt(c.Query.Get("before"), 10, 64)
	win, err := transcript.Chat(s.TranscriptPath, before, codeWindow)
	if err != nil {
		return nil, err
	}
	v.Earlier = win.Earlier
	for _, e := range win.Entries {
		v.Entries = append(v.Entries, codeEntry(e))
	}
	return v, w.codeSubs(c, &v, s.ID)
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
	v.Query = "?id=" + url.QueryEscape(s.ID)
	v.Dir = servewebText(s.Cwd, servewebTextLimit)
	if h, err := os.UserHomeDir(); err == nil && h != "" && strings.HasPrefix(s.Cwd, h) {
		v.Dir = servewebText("~"+strings.TrimPrefix(s.Cwd, h), servewebTextLimit)
	}
	v.Tmux = servewebText(s.TmuxSession+":"+s.TmuxWindow, 60)
	if s.ContextMax > 0 {
		v.Context = min(s.ContextUsed*100/s.ContextMax, 100)
	}
	v.Elapsed = ui.Age(s.UpdatedAt, c.Now)
}

func (w *serveWeb) codeSubs(c *webCtx, v *webCodeView, id string) error {
	subs, err := w.Store.ListSubagents(c.Ctx)
	for _, sub := range subs[id] {
		if sub.Running {
			v.Running = append(v.Running, webCodeSub{servewebText(sub.AgentType, 40), servewebText(sub.Description, 80), ui.Age(sub.StartedAt, c.Now)})
		} else {
			v.Finished++
		}
	}
	return err
}

// codeEntry splits a text into prose and ``` fenced blocks (shown as <pre>).
func codeEntry(e transcript.Entry) webCodeEntry {
	out := webCodeEntry{Kind: e.Kind, Tool: servewebText(e.Tool, 40), Answer: servewebText(e.Answer, 120)}
	for i, part := range strings.Split(e.Text, "```") {
		if part = strings.Trim(part, "\n"); part != "" {
			out.Blocks = append(out.Blocks, webCodeBlock{Pre: i%2 == 1, Text: part})
		}
	}
	return out
}

// codeSend types text into a live session now: no hold, the guards of every
// web write (Origin, CSRF, device) already ran. It returns the flash and the
// page to go back to.
func (w *serveWeb) codeSend(ctx context.Context, device, id, text string, now time.Time) (result, back string) {
	back = "/code"
	s, found, err := w.Store.GetSession(ctx, id)
	if err != nil || !found {
		return "not sent: no such session", back
	}
	back = "/code/" + url.PathEscape(s.ID)
	if !codeLive(s) {
		return "not sent: that session is not live", back
	}
	clean, err := message.Normalize(text)
	if err != nil {
		return servewebText(sayTextError().Error(), 200), back
	}
	m := sayPlanRow(sayPlan{}, clean, model.KindInstruction, model.MsgQueued, model.RoutedManual, now)
	m.TargetSession, m.TargetTask, m.TargetRepo = s.ID, s.TaskID, s.Repo
	m, err = w.Store.CreateMessage(ctx, m)
	if err != nil {
		return servewebText("not sent: "+err.Error(), 200), back
	}
	w.record(ctx, device, s.TaskID, "message "+m.ID+" sent from Code", now)
	out, err := deliver.Message(ctx, w.Store, w.Tmux, w.Log, m.ID, now)
	return w.deliveryResult(m.ID, out, err), back
}

// deliveryResult is the one line a delivery leaves for the page.
func (w *serveWeb) deliveryResult(id string, out model.MessageOutcome, err error) string {
	if err != nil {
		return servewebText(id+" queued for the agent's next stop; typing failed: "+err.Error(), 300)
	}
	if out.Note != "" {
		return servewebText(id+" "+string(out.Message.Status)+": "+out.Note, 300)
	}
	return servewebText(id+" "+string(out.Message.Status), 100)
}
