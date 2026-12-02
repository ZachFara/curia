package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/appsession"
	"github.com/ZachFara/curia/internal/message"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
)

// appRegistry is curia serve's table of app sessions (MIT-564, D-45): each one is a claude
// child that serve owns and drives over stream-json. The session row, timeline, sub-agents and
// cost fill from the owner's normal hooks, as for a terminal session; the registry only starts,
// feeds and stops the process. A session whose process is gone (serve restarted, claude exited)
// is started again with --resume on the next send.
type appRegistry struct {
	st  *store.Store
	log *slog.Logger
	now func() time.Time
	ctx context.Context // the children's lifetime: serve's

	bin string // the claude binary; "" means claude on PATH
	exe string // the curia binary the MCP config runs
	dir string // where the per-session MCP configs go (absolute)

	mu   sync.Mutex
	live map[string]*appsession.Session
	sent map[string][]appSent
}

func newAppRegistry(ctx context.Context, st *store.Store, log *slog.Logger, now func() time.Time, dir string) *appRegistry {
	exe, _ := os.Executable()
	return &appRegistry{st: st, log: log, now: now, ctx: ctx, exe: exe, dir: dir, live: map[string]*appsession.Session{}}
}

// Running reports whether serve owns a live process for session id.
func (r *appRegistry) Running(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[id] != nil
}

// writeConfig writes the session's MCP config: Curia's own server with the app-session switches,
// so only this session sees the permission_prompt tool. The path is absolute, as claude needs.
func (r *appRegistry) writeConfig(id string) (string, error) {
	if id == "" || id != filepath.Base(id) { // the id comes from the store: never a path
		return "", errors.New("bad session id")
	}
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return "", err
	}
	cfg := map[string]any{"mcpServers": map[string]any{"curia": map[string]any{
		"command": r.exe, "args": []string{"mcp"},
		"env": map[string]string{"CURIA_APP_SESSION": "1", "CURIA_SESSION_ID": id},
	}}}
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	path := filepath.Join(r.dir, filepath.Base(id)+".mcp.json")
	return path, os.WriteFile(path, b, 0o600)
}

func (r *appRegistry) run(repo, mdl string, o appsession.Options) (*appsession.Session, error) {
	s, err := appsession.Start(r.ctx, repo, mdl, o)
	if err != nil {
		return nil, err
	}
	r.live[s.ID()] = s
	base := r.costBase(s.ID())
	go func() {
		for e := range s.Events() { // the child stalls if nobody reads
			r.log.Debug("appsession: event", "session", s.ID(), "type", e.Type, "subtype", e.Subtype)
			if e.Type == "result" {
				r.recordCost(s.ID(), e.Raw, base)
				r.idle(s.ID())
			}
		}
		r.idle(s.ID())
		r.mu.Lock()
		if r.live[s.ID()] == s {
			delete(r.live, s.ID())
		}
		r.mu.Unlock()
	}()
	return s, nil
}

// idle marks the session idle when the store still has it working: a turn that ended or a process
// that is gone leaves no Stop hook to say so.
func (r *appRegistry) idle(id string) {
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	if err := r.st.SetAppIdle(ctx, id); err != nil && r.ctx.Err() == nil {
		r.log.Warn("appsession: not marked idle", "session", id, "err", sanitize.Line(err.Error(), 200))
	}
}

// recordCost stores the running total of a result line (total_cost_usd) as a cost sample, as the
// status line does for a terminal session. A line without a total, or for a session the store
// does not know, is ignored.
// base is the session's total before this process started: a resumed process counts from 0
// again, and the store reads the newest sample as the session's total.
func (r *appRegistry) recordCost(id string, raw json.RawMessage, base float64) {
	var res struct {
		Total *float64 `json:"total_cost_usd"`
	}
	if json.Unmarshal(raw, &res) != nil || res.Total == nil || *res.Total < 0 {
		return
	}
	total := base + *res.Total
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	if _, err := r.st.Ingest(ctx, store.Reading{SessionID: id, CostUSD: &total}, r.now()); err != nil {
		r.log.Warn("appsession: cost not stored", "session", id, "err", sanitize.Line(err.Error(), 200))
	}
}

// costBase is session id's cost so far, read when a process starts.
func (r *appRegistry) costBase(id string) float64 {
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	c, err := r.st.NewestCost(ctx, id)
	if err != nil {
		r.log.Warn("appsession: cost so far not read; counting from 0", "session", id, "err", sanitize.Line(err.Error(), 200))
	}
	return c
}

// Start opens a new app session in repo: it picks the id, writes the MCP config, records the
// session row (kind app) so the page has it before the first hook, and sends the first prompt.
func (r *appRegistry) Start(ctx context.Context, repo, mdl, effort, prompt string) (string, error) {
	return r.start(ctx, repo, mdl, prompt, appsession.Options{Effort: effort})
}

// Fork is Start from session from's history (claude --resume from --fork-session): a new session
// in repo that continues the conversation without writing the original.
func (r *appRegistry) Fork(ctx context.Context, repo, mdl, from, prompt string) (string, error) {
	return r.start(ctx, repo, mdl, prompt, appsession.Options{ForkFrom: from})
}

func (r *appRegistry) start(ctx context.Context, repo, mdl, prompt string, o appsession.Options) (string, error) {
	id, err := appsession.NewID()
	if err != nil {
		return "", err
	}
	cfg, err := r.writeConfig(id)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	o.Bin, o.MCPConfig, o.ID = r.bin, cfg, id
	if r.sent == nil {
		r.sent = map[string][]appSent{}
	}
	s, err := r.run(repo, mdl, o)
	if err != nil {
		return "", err
	}
	now := r.now()
	row := model.Session{ID: id, Agent: "claude", Cwd: repo, Repo: repo, Model: mdl, State: model.StateIdle, StartedAt: now, UpdatedAt: now, SeenAt: now}
	if err = r.st.UpsertSession(ctx, row); err == nil {
		err = r.st.SetSessionKind(ctx, id, model.SessionKindApp)
	}
	if err == nil && o.Effort != "" {
		err = r.st.SetSessionEffort(ctx, id, o.Effort)
	}
	if err == nil && prompt != "" {
		// The page shows it as the first message until the transcript has it (MIT-586). r.mu is held.
		r.sent[id] = append(r.sent[id], appSent{r.now(), prompt})
		err = s.Send(prompt)
	}
	return id, err
}

// ensure is the live process of session id, started with --resume when there is none.
func (r *appRegistry) ensure(ctx context.Context, id string) (*appsession.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.live[id]; s != nil {
		return s, nil
	}
	row, found, err := r.st.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if !found || row.Kind != model.SessionKindApp {
		return nil, errors.New("not an app session")
	}
	cfg, err := r.writeConfig(id)
	if err != nil {
		return nil, err
	}
	effort, err := r.st.SessionEffort(ctx, id)
	if err != nil {
		return nil, err
	}
	mdl := row.Model
	if mdl == "-" { // the hook's "unknown"
		mdl = ""
	}
	return r.run(row.Cwd, mdl, appsession.Options{Bin: r.bin, ResumeID: id, MCPConfig: cfg, Effort: effort})
}

// Send writes text to the session's child, starting it again first when it is gone.
func (r *appRegistry) Send(ctx context.Context, id, text string) error {
	s, err := r.ensure(ctx, id)
	if err != nil {
		return err
	}
	r.noteSent(id, text)
	return s.Send(text)
}

// appSent is a message Curia wrote to a child: Curia's own record of it, for the conversation
// (a message taken mid-turn never gets a line in the transcript).
type appSent struct {
	At   time.Time
	Text string
}

const appSentKeep = 50 // per session

// noteSent records text for session id; slash commands are left out (the transcript has them).
// shortcut: kept in memory, so a serve restart forgets them; store them if that ever matters.
func (r *appRegistry) noteSent(id, text string) {
	if strings.HasPrefix(text, "/") {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sent == nil {
		r.sent = map[string][]appSent{}
	}
	r.sent[id] = append(r.sent[id], appSent{r.now(), text})
	r.sent[id] = r.sent[id][max(len(r.sent[id])-appSentKeep, 0):]
}

// Sent is the messages written to session id since serve started, oldest first.
func (r *appRegistry) Sent(id string) []appSent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.sent[id])
}

// Interrupt stops the current turn; the session survives.
func (r *appRegistry) Interrupt(id string) error {
	r.mu.Lock()
	s := r.live[id]
	r.mu.Unlock()
	if s == nil {
		return errors.New("the session is not running")
	}
	return s.Interrupt()
}

// Stop ends the child and waits for it. A session that is not running is already stopped.
func (r *appRegistry) Stop(id string) {
	r.mu.Lock()
	s := r.live[id]
	delete(r.live, id)
	r.mu.Unlock()
	if s != nil {
		_ = s.Stop()
	}
}

// Flush hands the queued instructions and held slash commands of app sessions to their children:
// the delivery of everything that is not the Code box itself (scheduled messages, review
// changes, Say, other agents). Claim first, write second; a failed write requeues.
func (r *appRegistry) Flush(ctx context.Context) error {
	queued, err := r.st.ListMessages(ctx, store.MessageFilter{Statuses: []model.MessageStatus{model.MsgQueued}})
	if err != nil {
		return err
	}
	kinds := map[string]bool{}
	for _, m := range queued {
		if m.TargetSession == "" || (m.Kind != model.KindInstruction && m.Kind != model.KindCommand) {
			continue
		}
		app, seen := kinds[m.TargetSession]
		if !seen {
			s, found, err := r.st.GetSession(ctx, m.TargetSession)
			if err != nil {
				return err
			}
			app = found && s.Kind == model.SessionKindApp
			kinds[m.TargetSession] = app
		}
		if app {
			r.deliver(ctx, m)
		}
	}
	return nil
}

func (r *appRegistry) deliver(ctx context.Context, m model.Message) {
	if ok, err := r.st.DeliverApp(ctx, m.ID, r.now()); err != nil || !ok {
		return
	}
	text := m.Text
	if m.Kind == model.KindInstruction && m.Sender != model.SenderUser {
		text = message.TypedLine(m)
	}
	if err := r.Send(ctx, m.TargetSession, text); err != nil {
		r.log.Warn("appsession: delivery failed, message left queued", "message", m.ID, "err", sanitize.Line(err.Error(), 200))
		_ = r.st.RequeueApp(ctx, m.ID)
	}
}

// Loop runs Flush every 2 s until ctx ends.
func (r *appRegistry) Loop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.Flush(ctx); err != nil && ctx.Err() == nil {
				r.log.Warn("appsession: flush failed", "err", sanitize.Line(err.Error(), 200))
			}
		}
	}
}

// appStateDir is where the MCP configs of app sessions live: beside Curia's log.
func appStateDir(logPath string) string {
	return filepath.Join(filepath.Dir(logPath), "app-sessions")
}

// appTerminalLine is the command `Open in terminal` runs in the session's tmux window.
func appTerminalLine(bin, id string) []string {
	if bin == "" {
		bin = "claude"
	}
	return []string{bin, "--resume", id}
}
