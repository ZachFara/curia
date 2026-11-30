package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/lifecycle"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// The session zoom screen (roadmap W3, decision 0045): one session's state,
// sub-agents, tickets, messages, its repository's tasks as a kanban, and
// three held writes. No panel: a panel's fragment route carries no id.
func init() {
	registerWebScreen(webScreen{
		Name: "session", Path: "/session/{id}", Title: "Session", Tmpl: webTmpl("session"),
		Page: webSession,
		Writes: map[string]webWrite{
			"answer": {Prepare: webSessionAnswerPrepare, Run: webSessionAnswerRun},
			"say":    {Prepare: webSessionSayPrepare, Run: webSessionSayRun},
			"assign": {Prepare: webSessionAssignPrepare, Run: webSessionAssignRun},
		},
	})
}

// webSpawnTask is curia spawn for one task, without waiting for the agent's
// first hook (a web request must not hang 20 s); tests replace it.
var webSpawnTask = func(ctx context.Context, st *store.Store, tm tmux.Client, id string) (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	r, err := lifecycle.SpawnTask(ctx, st, tm, cfg, id, lifecycle.SpawnOptions{ReadyOnly: true})
	if err != nil {
		return "", err
	}
	return lifecycle.SpawnLine(r), nil
}

const webZoomColumnCap = 20

type webZoomTicket struct {
	ID, Question, Status, Answer string
	Options                      []model.Option
	Answerable                   bool // open and not irreversible
	Irreversible                 bool
}

type webZoomCard struct{ ID, Title, Blocked string }

type webZoomColumn struct {
	Heading string
	Cards   []webZoomCard
	More    int
}

type webZoomSub struct{ Type, Desc, State, Age, Detail string }

type webZoom struct {
	ID, Glyph, State, Where, Task, Model, Context, Cost, Tool, Age string
	Subs                                                           []webZoomSub
	Tickets                                                        []webZoomTicket
	Messages, Tail, Activity                                       []string
	TailNote, Resources                                            string
	Columns                                                        []webZoomColumn
	Ready                                                          []webZoomCard // the repository's ready tasks, for "assign"
}

var webZoomGlyph = map[model.State]string{
	model.StateNeedsDecision: "◆", model.StateWaiting: "●", model.StateWorking: "◐",
	model.StateIdle: "○", model.StateStale: "×", model.StateEnded: "-",
}

// webZoomColumns maps a derived task status to its kanban column.
var webZoomColumns = []struct {
	Heading string
	In      []model.TaskStatus
}{
	{"BACKLOG", []model.TaskStatus{model.TaskBacklog}},
	{"READY", []model.TaskStatus{model.TaskReady}},
	{"RUNNING", []model.TaskStatus{model.TaskRunning, model.TaskNeedsDecision}},
	{"REVIEW", []model.TaskStatus{model.TaskReview}},
	{"DONE", []model.TaskStatus{model.TaskDone}},
}

func webSession(w *serveWeb, c *webCtx) (any, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	_, found, err := w.Store.GetSession(c.Ctx, c.Param)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errWebNotFound
	}
	d, err := newDetailSource(w.Store, cfg).Detail(c.Ctx, c.Param) // what `curia show` builds, its diff apart
	if err != nil {
		return nil, err
	}
	s := d.Session
	z := webZoom{
		ID: servewebText(s.ID, 40), Glyph: webZoomGlyph[s.State], State: servewebText(string(s.State), 20),
		Where: servewebText(filepath.Base(s.Repo)+"@"+s.Branch, servewebTextLimit), Task: servewebText(s.TaskID, 20),
		Model: servewebText(s.Model, 40), Cost: usage.CostCell(s.CostUSD, s.CostKnown), Tool: servewebText(s.LastUpdate, 80), Age: ui.Age(s.UpdatedAt, c.Now),
		TailNote: servewebText(d.TailNote, 100), Resources: servewebText(d.Resources, 100),
	}
	if s.ContextMax > 0 {
		z.Context = fmt.Sprintf("%d%%", s.ContextUsed*100/s.ContextMax)
	}
	for _, l := range d.Tail {
		z.Tail = append(z.Tail, servewebText(l, servewebTextLimit))
	}
	for _, l := range d.Activity {
		z.Activity = append(z.Activity, servewebText(l, 100))
	}
	for _, m := range d.Messages {
		z.Messages = append(z.Messages, servewebText(ui.MessageState(m)+": "+m.Text, servewebTextLimit))
	}
	if err = w.zoomSubs(c.Ctx, &z, s.ID, c.Now); err != nil {
		return nil, err
	}
	z.Tickets = webZoomTickets(d.Tickets)
	return z, w.zoomKanban(c, &z, s)
}

func (w *serveWeb) zoomSubs(ctx context.Context, z *webZoom, id string, now time.Time) error {
	subs, err := w.Store.ListSubagents(ctx)
	for _, sub := range subs[id] {
		st := "finished"
		if sub.Running {
			st = "running"
		}
		z.Subs = append(z.Subs, webZoomSub{servewebText(sub.AgentType, 40), servewebText(sub.Description, 80), st, servewebSubAge(sub, now), servewebSubDetail(sub)})
	}
	return err
}

// webZoomTickets lists open tickets first, then the rest, newest first.
func webZoomTickets(ds []model.Decision) []webZoomTicket {
	ds = slices.Clone(ds)
	slices.SortStableFunc(ds, func(a, b model.Decision) int {
		if oa, ob := a.Status == model.StatusOpen, b.Status == model.StatusOpen; oa != ob {
			if oa {
				return -1
			}
			return 1
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	var out []webZoomTicket
	for _, d := range ds {
		t := webZoomTicket{ID: servewebText(d.ID, 20), Question: servewebText(d.Question, servewebTextLimit), Status: servewebText(string(d.Status), 20)}
		if d.Status != model.StatusOpen {
			t.Answer = servewebText(d.Answer, 80)
		} else {
			t.Irreversible = d.Reversibility == model.ReversIrreversible
			t.Answerable = !t.Irreversible
			for _, o := range d.Options {
				t.Options = append(t.Options, model.Option{Key: servewebText(o.Key, 20), Label: servewebText(o.Label, 80)})
			}
		}
		out = append(out, t)
	}
	return out
}

// zoomKanban fills the columns with the tasks of the session's repository.
func (w *serveWeb) zoomKanban(c *webCtx, z *webZoom, s model.Session) error {
	cards, err := taskCards(c.Ctx, w.Store, c.Now)
	for _, col := range webZoomColumns {
		out := webZoomColumn{Heading: col.Heading}
		for _, k := range cards {
			if k.Task.Repo != s.Repo || !slices.Contains(col.In, k.Status) {
				continue
			}
			card := webZoomCard{ID: k.Task.ID, Title: servewebText(k.Task.Title, servewebTextLimit), Blocked: servewebText(strings.Join(k.WaitingOn, " "), 80)}
			if len(k.WaitingOn) == 0 {
				card.Blocked = ""
			}
			if k.Status == model.TaskReady {
				z.Ready = append(z.Ready, card)
			}
			if len(out.Cards) < webZoomColumnCap {
				out.Cards = append(out.Cards, card)
			} else {
				out.More++
			}
		}
		z.Columns = append(z.Columns, out)
	}
	return err
}

// webZoomSession is the live session a write form names.
func (w *serveWeb) webZoomSession(c *webCtx, f url.Values) (model.Session, error) {
	s, found, err := w.Store.GetSession(c.Ctx, f.Get("session"))
	if err != nil {
		return s, err
	}
	if !found || s.State == model.StateEnded || s.State == model.StateStale {
		return s, errors.New("that session is not live")
	}
	return s, nil
}

func webSessionAnswerPrepare(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	d, err := w.zoomTicket(c, f)
	if err != nil {
		return "", err
	}
	label := ""
	for _, o := range d.Options {
		if o.Key == f.Get("key") {
			label = o.Label
		}
	}
	if label == "" {
		return "", fmt.Errorf("%s has no option %q", d.ID, servewebText(f.Get("key"), 20))
	}
	return fmt.Sprintf("Answer %s (%s) with %s: %s. It is delivered to the agent.", d.ID, d.Question, f.Get("key"), label), nil
}

// zoomTicket is the open, reversible ticket of the form's session. An
// irreversible answer stays at a terminal, as for the push endpoint.
func (w *serveWeb) zoomTicket(c *webCtx, f url.Values) (model.Decision, error) {
	d, found, err := w.Store.GetDecision(c.Ctx, f.Get("decision"))
	switch {
	case err != nil:
		return d, err
	case !found || d.SessionID != f.Get("session"):
		return d, errors.New("no such ticket on this session")
	case d.Status != model.StatusOpen:
		return d, fmt.Errorf("%s is not open", d.ID)
	case d.Reversibility == model.ReversIrreversible:
		return d, fmt.Errorf("%s is irreversible: answer it at a terminal (curia decide)", d.ID)
	}
	return d, nil
}

func webSessionAnswerRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	if _, err := w.zoomTicket(c, f); err != nil {
		return "", err
	}
	// Via ntfy: the store allows no "web" value, and a device answers as the phone path does.
	out, err := deliver.Answer(c.Ctx, w.Store, w.Tmux, w.Log, f.Get("decision"), model.Answer{Key: f.Get("key"), Via: model.AnsweredNtfy}, c.Now)
	if err != nil {
		return "", err
	}
	w.record(c.Ctx, c.Device, out.Decision.TaskID, "answer "+out.Decision.ID, c.Now)
	return decideLine(out), nil
}

func webSessionSayPrepare(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	s, err := w.webZoomSession(c, f)
	if err != nil {
		return "", err
	}
	text, err := message.Normalize(f.Get("text"))
	if err != nil {
		return "", sayTextError()
	}
	return "Send to session " + s.ID + ": " + text, nil
}

func webSessionSayRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	id, refused := w.holdMessage(c.Ctx, c.Device, "session:"+f.Get("session"), f.Get("text"), c.Now)
	if refused != "" {
		return "", errors.New(refused)
	}
	return w.confirm(c.Ctx, c.Device, id, c.Now), nil // the page's confirmation was the hold
}

func webSessionAssignPrepare(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	s, err := w.webZoomSession(c, f)
	if err != nil {
		return "", err
	}
	cards, err := taskCards(c.Ctx, w.Store, c.Now)
	if err != nil {
		return "", err
	}
	for _, k := range cards {
		if k.Task.ID != f.Get("task") {
			continue
		}
		if k.Status != model.TaskReady || k.Task.Repo != s.Repo {
			return "", fmt.Errorf("%s is not a ready task of this repository", k.Task.ID)
		}
		return fmt.Sprintf("Start task %s (%s) in a new session of %s. A task is never given to a running agent.", k.Task.ID, servewebText(k.Task.Title, 100), filepath.Base(s.Repo)), nil
	}
	return "", errors.New("no such task")
}

func webSessionAssignRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	if _, err := webSessionAssignPrepare(w, c, f); err != nil {
		return "", err
	}
	line, err := webSpawnTask(c.Ctx, w.Store, w.Tmux, f.Get("task"))
	if err != nil {
		return "", err
	}
	w.record(c.Ctx, c.Device, f.Get("task"), "spawn "+f.Get("task"), c.Now)
	return line, nil
}
