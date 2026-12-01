package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/mcp"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/testkit"
)

// mcpUnexpectedRun is mcpRun under test: no test may run osascript.
func mcpUnexpectedRun(_ context.Context, name string, args ...string) error {
	panic("mcpRun called in a test: " + name + " " + strings.Join(args, " "))
}

func init() {
	mcpRun = mcpUnexpectedRun
}

// mcpEnv gives a test its own HOME (so its own config and log) and
// database, clears every caller variable and returns the database path.
func mcpEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	db := filepath.Join(home, "curia.db")
	t.Setenv("CURIA_DB", db)
	for _, name := range []string{"CURIA_SESSION_ID", "CLAUDE_CODE_SESSION_ID", "TMUX_PANE", "CLAUDE_PROJECT_DIR"} {
		t.Setenv(name, "")
	}
	return db
}

// mcpOpenStore opens the test's database next to the server's.
func mcpOpenStore(t *testing.T, db string) *store.Store {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// mcpPutSession stores a session row.
func mcpPutSession(t *testing.T, st *store.Store, id, pane string, state model.State, updated time.Time, edit ...func(*model.Session)) {
	t.Helper()
	s := model.Session{ID: id, Agent: "claude", Pane: pane, State: state, Repo: "/repo/" + id, StartedAt: updated, UpdatedAt: updated}
	for _, e := range edit {
		e(&s)
	}
	if err := st.UpsertSession(context.Background(), s); err != nil {
		t.Fatal(err)
	}
}

// mcpProc is one in-process run of `curia mcp` on real pipes.
type mcpProc struct {
	t      *testing.T
	inW    *os.File
	outR   *os.File
	reader *bufio.Reader
	stderr bytes.Buffer
	done   chan struct{}
	exit   int
	nextID int
	lines  []string
}

func mcpStart(t *testing.T) *mcpProc {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p := &mcpProc{t: t, inW: inW, outR: outR, reader: bufio.NewReaderSize(outR, 1<<20), done: make(chan struct{}), exit: -1}
	prevExit := mcpExit
	mcpExit = func(code int) { p.exit = code }
	rootCmd.SetIn(inR)
	rootCmd.SetOut(outW)
	rootCmd.SetErr(&p.stderr)
	rootCmd.SetArgs([]string{"mcp"})
	go func() {
		defer close(p.done)
		_ = rootCmd.Execute()
		_ = outW.Close()
		_ = inR.Close()
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		select {
		case <-p.done:
		case <-time.After(10 * time.Second):
			t.Error("curia mcp did not end after stdin closed")
		}
		_ = outR.Close()
		mcpExit = prevExit
		rootCmd.SetIn(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	})
	return p
}

// rpc sends one request and returns its response.
func (p *mcpProc) rpc(method string, params any) map[string]any {
	p.t.Helper()
	p.nextID++
	msg, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": p.nextID, "method": method, "params": params})
	if err != nil {
		p.t.Fatal(err)
	}
	if _, err := p.inW.Write(append(msg, '\n')); err != nil {
		p.t.Fatalf("write: %v", err)
	}
	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		l, err := p.reader.ReadString('\n')
		ch <- res{l, err}
	}()
	var r res
	select {
	case r = <-ch:
	case <-time.After(10 * time.Second):
		p.t.Fatalf("no response to %s", method)
	}
	if r.err != nil {
		p.t.Fatalf("read response to %s: %v (stderr %q)", method, r.err, p.stderr.String())
	}
	p.lines = append(p.lines, r.line)
	var m map[string]any
	if err := json.Unmarshal([]byte(r.line), &m); err != nil {
		p.t.Fatalf("response %q is not JSON: %v", r.line, err)
	}
	if m["id"] != float64(p.nextID) {
		p.t.Fatalf("response id = %v, want %d", m["id"], p.nextID)
	}
	return m
}

// tool calls a tool and returns its decoded result object and isError.
func (p *mcpProc) tool(name string, args any) (map[string]any, bool) {
	p.t.Helper()
	m := p.rpc("tools/call", map[string]any{"name": name, "arguments": args})
	res, ok := m["result"].(map[string]any)
	if !ok {
		p.t.Fatalf("tools/call %s: no result: %v", name, m)
	}
	content := mcpAs[[]any](p.t, res["content"])
	if len(content) != 1 {
		p.t.Fatalf("tools/call %s: content = %v, want one item", name, content)
	}
	text := mcpAs[string](p.t, mcpAs[map[string]any](p.t, content[0])["text"])
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		p.t.Fatalf("tool text %q is not a JSON object: %v", text, err)
	}
	return out, res["isError"] == true
}

// request raises a blocking ticket with question and returns its id.
func (p *mcpProc) request(question string) string {
	p.t.Helper()
	out, isErr := p.tool("request_decision", mcpTicket(question))
	if isErr {
		p.t.Fatalf("request_decision: %v", out)
	}
	return mcpAs[string](p.t, out["id"])
}

// close ends stdin, waits for the command and returns any unread output.
func (p *mcpProc) close() []string {
	p.t.Helper()
	_ = p.inW.Close()
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		p.t.Fatal("curia mcp did not end after stdin closed")
	}
	var rest []string
	for {
		l, err := p.reader.ReadString('\n')
		if l != "" {
			rest = append(rest, l)
		}
		if err != nil {
			break
		}
	}
	return rest
}

// mcpAs asserts that v is a T, failing the test otherwise.
func mcpAs[T any](t *testing.T, v any) T {
	t.Helper()
	x, ok := v.(T)
	if !ok {
		t.Fatalf("%v (%T) is not a %T", v, v, x)
	}
	return x
}

func mcpTicket(question string) map[string]any {
	return map[string]any{
		"question":       question,
		"options":        []map[string]any{{"key": "A", "label": "Postgres"}, {"key": "B", "label": "Redis"}},
		"recommendation": "A",
		"rationale":      "We already run it.",
		"reversibility":  "costly",
		"mode":           "blocking",
	}
}

// mcpCallerOf raises a ticket through a fresh server and returns the
// session id and repo stored on it.
func mcpCallerOf(t *testing.T, st *store.Store, question string) (session, repo string) {
	t.Helper()
	p := mcpStart(t)
	id := p.request(question)
	p.close()
	d, found, err := st.GetDecision(context.Background(), id)
	if err != nil || !found {
		t.Fatalf("GetDecision(%s): %v %v", id, found, err)
	}
	return d.SessionID, d.Repo
}

// mcpHandshake checks initialize and tools/list.
func mcpHandshake(t *testing.T, p *mcpProc) {
	t.Helper()
	initRes := p.rpc("initialize", map[string]any{"protocolVersion": "2025-06-18"})
	res := mcpAs[map[string]any](t, initRes["result"])
	if name := mcpAs[map[string]any](t, res["serverInfo"])["name"]; name != "curia" {
		t.Errorf("serverInfo.name = %v", name)
	}
	if res["instructions"] != mcp.Instructions {
		t.Errorf("instructions = %q", res["instructions"])
	}
	list := p.rpc("tools/list", map[string]any{})
	var names []string
	for _, tool := range mcpAs[[]any](t, mcpAs[map[string]any](t, list["result"])["tools"]) {
		names = append(names, mcpAs[string](t, mcpAs[map[string]any](t, tool)["name"]))
	}
	if want := []string{
		"search_decisions", "request_decision", "check_decision", "withdraw_decision", "check_messages", "complete_task", "file_task", "submit_review", "update_task", "file_tasks", "save_project_description", "review_checklist",
		"mark_ready", "spawn_task", "pause_task", "resume_task", "clean_task", "approve_review", "push_branch", "answer_decision",
	}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

// mcpQuietEnd closes stdin and checks the run wrote only JSON lines to
// stdout, nothing to stderr, and exited 0.
func mcpQuietEnd(t *testing.T, p *mcpProc) {
	t.Helper()
	if rest := p.close(); len(rest) != 0 {
		t.Errorf("unexpected output after the last response: %q", rest)
	}
	for _, l := range p.lines {
		if !strings.HasSuffix(l, "\n") || strings.Count(l, "\n") != 1 || !json.Valid([]byte(l)) {
			t.Errorf("stdout line %q is not one JSON line", l)
		}
	}
	if p.stderr.Len() != 0 || p.exit != -1 {
		t.Errorf("stderr %q, exit %d; want nothing", p.stderr.String(), p.exit)
	}
}

func TestMCPOverPipes(t *testing.T) {
	db := mcpEnv(t)
	t.Setenv("CURIA_SESSION_ID", "S1")
	p := mcpStart(t)
	mcpHandshake(t, p)
	out, isErr := p.tool("request_decision", mcpTicket("Store webhook events in Postgres or Redis?"))
	if isErr || out["id"] != "D-1" || out["status"] != "open" || out["duplicate"] != false {
		t.Errorf("request_decision = %v (isError %v)", out, isErr)
	}
	if out, isErr := p.tool("check_decision", map[string]any{"id": "D-2"}); !isErr || mcpAs[map[string]any](t, out["error"])["code"] != "not_found" {
		t.Errorf("check D-2 = %v (isError %v), want not_found", out, isErr)
	}
	if m := p.rpc("tools/call", map[string]any{"name": "confirm_decision", "arguments": map[string]any{"id": "D-1"}}); m["error"] == nil {
		t.Errorf("confirm_decision = %v, want a protocol error", m)
	}
	mcpQuietEnd(t, p)
	st := mcpOpenStore(t, db)
	if d, _, _ := st.GetDecision(context.Background(), "D-1"); d.SessionID != "S1" {
		t.Errorf("D-1 session = %q, want S1", d.SessionID)
	}
}

func TestMCPStoreOpenFailureExitsOne(t *testing.T) {
	mcpEnv(t)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CURIA_DB", filepath.Join(blocker, "curia.db"))
	p := mcpStart(t)
	rest := p.close()
	if p.exit != 1 || len(rest) != 0 || p.stderr.Len() != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q; want exit 1 and no output", p.exit, rest, p.stderr.String())
	}
	if log := strings.Join(readLog(t), "\n"); !strings.Contains(log, "store") {
		t.Errorf("log = %q, want the store error", log)
	}
}

func TestCallerFromCuriaSessionID(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	now := time.Now()
	mcpPutSession(t, st, "PANE", "%3", model.StateWorking, now)
	mcpPutSession(t, st, "CC", "%4", model.StateWorking, now)
	t.Setenv("TMUX_PANE", "%3")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "CC")
	t.Setenv("CURIA_SESSION_ID", "SPAWNED")
	if s, _ := mcpCallerOf(t, st, "First question here?"); s != "SPAWNED" {
		t.Errorf("session = %q, want SPAWNED (no row)", s)
	}
	mcpPutSession(t, st, "SPAWNED", "%7", model.StateIdle, now)
	if s, r := mcpCallerOf(t, st, "Second question here?"); s != "SPAWNED" || r != "/repo/SPAWNED" {
		t.Errorf("session %q repo %q, want SPAWNED with its row's repo", s, r)
	}
}

func TestCallerFromTmuxPane(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	now := time.Now()
	mcpPutSession(t, st, "ENDED", "%3", model.StateEnded, now)
	mcpPutSession(t, st, "OLDER", "%3", model.StateIdle, now.Add(-2*time.Minute))
	mcpPutSession(t, st, "NEWER", "%3", model.StateWorking, now.Add(-time.Minute))
	mcpPutSession(t, st, "ELSEWHERE", "%4", model.StateWorking, now)
	t.Setenv("TMUX_PANE", "%3")
	if s, r := mcpCallerOf(t, st, "Which queue?"); s != "NEWER" || r != "/repo/NEWER" {
		t.Errorf("session %q repo %q, want NEWER", s, r)
	}
}

// A pane id names a pane only on its own tmux server (Ruling 133): the
// caller in %3 on server A is not the newer session in %3 on server B.
func TestCallerFromTmuxPaneIgnoresOtherServer(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	now := time.Now()
	mcpPutSession(t, st, "ONA", "%3", model.StateIdle, now.Add(-time.Minute))
	mcpPutSession(t, st, "ONB", "%3", model.StateWorking, now)
	for id, sock := range map[string]string{"ONA": sendSockA, "ONB": sendSockB} {
		if err := st.UpdateSession(context.Background(), id, func(cur model.Session, _ bool) model.Session {
			cur.Socket = sock
			return cur
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMUX_PANE", "%3")
	t.Setenv("TMUX", sendSockA+",1,0")
	if s, _ := mcpCallerOf(t, st, "Which queue?"); s != "ONA" {
		t.Errorf("session = %q, want ONA", s)
	}
}

// With TMUX_PANE but no TMUX the caller's server is unknown: a session with a
// recorded server is not matched by the pane id alone.
func TestCallerByPaneNeedsKnownServer(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	mcpPutSession(t, st, "ONB", "%3", model.StateWorking, time.Now())
	if err := st.UpdateSession(context.Background(), "ONB", func(cur model.Session, _ bool) model.Session {
		cur.Socket = sendSockB
		return cur
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_PANE", "%3")
	t.Setenv("TMUX", "")
	if s, _ := mcpCallerOf(t, st, "Which queue?"); s != "" {
		t.Errorf("session = %q, want none", s)
	}
}

func TestCallerFromClaudeCodeSessionID(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	now := time.Now()
	mcpPutSession(t, st, "LIVE", "%3", model.StateIdle, now)
	mcpPutSession(t, st, "GONE", "%4", model.StateEnded, now)
	t.Setenv("TMUX_PANE", "%8") // no session in this pane
	for i, c := range []struct{ env, want string }{{"LIVE", "LIVE"}, {"GONE", ""}, {"NOROW", ""}} {
		t.Setenv("CLAUDE_CODE_SESSION_ID", c.env)
		if s, _ := mcpCallerOf(t, st, "Question number "+strconv.Itoa(i)+"?"); s != c.want {
			t.Errorf("CLAUDE_CODE_SESSION_ID=%s: session %q, want %q", c.env, s, c.want)
		}
	}
}

// mcpResolved is dir with its symlinks resolved (t.TempDir is under a
// symlink on macOS).
func mcpResolved(t *testing.T, dir string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCallerUnknown(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	proj, cwd := t.TempDir(), t.TempDir()
	t.Chdir(cwd)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "NOROW")
	t.Setenv("TMUX_PANE", "%9")
	t.Setenv("CLAUDE_PROJECT_DIR", proj)
	if s, r := mcpCallerOf(t, st, "From the project dir?"); s != "" || r != mcpResolved(t, proj) {
		t.Errorf("session %q repo %q, want unknown in %q", s, r, mcpResolved(t, proj))
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	if s, r := mcpCallerOf(t, st, "From the working dir?"); s != "" || r != mcpResolved(t, cwd) {
		t.Errorf("session %q repo %q, want unknown in %q", s, r, mcpResolved(t, cwd))
	}
}

func TestCallerAfterClear(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	now := time.Now()
	mcpPutSession(t, st, "S1", "%3", model.StateEnded, now) // SessionEnd reason clear
	mcpPutSession(t, st, "S2", "%3", model.StateIdle, now.Add(-time.Second))
	t.Setenv("TMUX_PANE", "%3")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "S1")
	if s, _ := mcpCallerOf(t, st, "After clear?"); s != "S2" {
		t.Errorf("session = %q, want S2", s)
	}
}

func TestCallerResolvedOnEveryCall(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	now := time.Now()
	mcpPutSession(t, st, "S1", "%3", model.StateIdle, now)
	t.Setenv("TMUX_PANE", "%3")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "S1")
	p := mcpStart(t)
	first := p.request("Before the rebind?")
	mcpPutSession(t, st, "S1", "%3", model.StateEnded, now.Add(time.Second))
	mcpPutSession(t, st, "S2", "%3", model.StateIdle, now.Add(time.Second))
	second := p.request("After the rebind?")
	p.close()
	for id, want := range map[string]string{first: "S1", second: "S2"} {
		if d, _, _ := st.GetDecision(context.Background(), id); d.SessionID != want {
			t.Errorf("%s session = %q, want %q", id, d.SessionID, want)
		}
	}
}

func TestProjectDirDoesNotIdentifyACaller(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	dir := t.TempDir()
	mcpPutSession(t, st, "S1", "%3", model.StateIdle, time.Now(), func(s *model.Session) { s.Cwd = dir })
	t.Setenv("CLAUDE_PROJECT_DIR", dir)
	if s, _ := mcpCallerOf(t, st, "Who am I?"); s != "" {
		t.Errorf("session = %q, want unknown", s)
	}
}

// TestRepoIsTheDirectoryWithoutGit (was TestRepoFallsBackToGit; Ruling 70):
// the server never runs git, so a caller started in a subdirectory of a
// repository gets that subdirectory, not the top level.
func TestRepoIsTheDirectoryWithoutGit(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	dir := filepath.Join(testkit.HermeticGit(t), "repo")
	testkit.GitInit(t, dir, "main")
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv("PATH", t.TempDir()) // no git to run
	want := mcpResolved(t, sub)
	if s, r := mcpCallerOf(t, st, "Which repo?"); s != "" || r != want {
		t.Errorf("session %q repo %q, want unknown in %q", s, r, want)
	}
	// A session without a repo falls back too.
	mcpPutSession(t, st, "NOREPO", "%3", model.StateIdle, time.Now(), func(s *model.Session) { s.Repo = "" })
	t.Setenv("TMUX_PANE", "%3")
	if s, r := mcpCallerOf(t, st, "Which repo now?"); s != "NOREPO" || r != want {
		t.Errorf("session %q repo %q, want NOREPO in %q", s, r, want)
	}
}

func TestRepoResolvesSymlinkedDirectory(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", link+"/./")
	if _, r := mcpCallerOf(t, st, "Through a symlink?"); r != mcpResolved(t, target) {
		t.Errorf("repo %q, want %q", r, mcpResolved(t, target))
	}
}

func TestRepoRelativeIsEmpty(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	t.Chdir(t.TempDir())
	if err := os.Mkdir("rel", 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "rel")
	if _, r := mcpCallerOf(t, st, "A relative project dir?"); r != "" {
		t.Errorf("repo %q, want none", r)
	}
}

func TestRepoMissingPathIsEmpty(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	t.Setenv("CLAUDE_PROJECT_DIR", filepath.Join(t.TempDir(), "missing"))
	if _, r := mcpCallerOf(t, st, "A missing project dir?"); r != "" {
		t.Errorf("repo %q, want none", r)
	}
}

// mcpFakeClock sets clock to a time the test moves, safe to read from the
// server's goroutine.
func mcpFakeClock(t *testing.T, start time.Time) *atomic.Int64 {
	t.Helper()
	var now atomic.Int64
	now.Store(start.UnixNano())
	prev := clock
	clock = func() time.Time { return time.Unix(0, now.Load()).UTC() }
	t.Cleanup(func() { clock = prev })
	return &now
}

func TestNotifyRateLimited(t *testing.T) {
	db := mcpEnv(t)
	cfgDir := filepath.Join(filepath.Dir(db), ".config", "curia") // db is in HOME
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("notify_bell = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := useFakeTmux(t)
	start := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	now := mcpFakeClock(t, start)
	st := mcpOpenStore(t, db)
	mcpPutSession(t, st, "S1", "%3", model.StateWorking, start)
	t.Setenv("CURIA_SESSION_ID", "S1")
	p := mcpStart(t)
	p.request("First blocking question?")
	now.Store(start.Add(time.Second).UnixNano())
	p.request("Second blocking question?")
	out, _ := p.tool("request_decision", mcpTicket("Second blocking question?")) // duplicate
	if out["duplicate"] != true {
		t.Fatalf("retry = %v, want a duplicate", out)
	}
	p.close()
	if want := []string{"Bell %3"}; !slices.Equal(fake.Calls, want) {
		t.Errorf("tmux calls = %q, want %q", fake.Calls, want)
	}

	// Past the 30 s window the next blocking ticket rings again.
	now.Store(start.Add(31 * time.Second).UnixNano())
	p = mcpStart(t)
	p.request("Third blocking question?")
	p.close()
	if want := []string{"Bell %3", "Bell %3"}; !slices.Equal(fake.Calls, want) {
		t.Errorf("tmux calls = %q, want %q", fake.Calls, want)
	}
}

func TestNotifyOffClaimsNoSlot(t *testing.T) {
	db := mcpEnv(t)
	fake := useFakeTmux(t)
	st := mcpOpenStore(t, db)
	mcpPutSession(t, st, "S1", "%3", model.StateWorking, time.Now())
	t.Setenv("CURIA_SESSION_ID", "S1")
	p := mcpStart(t)
	p.request("Blocking with notifications off?")
	p.close()
	if len(fake.Calls) != 0 {
		t.Errorf("tmux calls = %q, want none", fake.Calls)
	}
	won, err := st.ClaimNotifySlot(context.Background(), time.Now(), time.Hour)
	if err != nil || !won {
		t.Errorf("slot already claimed (won %v, err %v): notify with both flags off must not claim it", won, err)
	}
}

// mcpEvents inserts n events at at, in one transaction.
func mcpEvents(t *testing.T, db string, n int, at time.Time) {
	t.Helper()
	raw, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	tx, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stamp := at.UTC().Format("2006-01-02T15:04:05.000000000Z")
	for range n {
		if _, err := tx.Exec(`INSERT INTO events (session_id, kind, at) VALUES ('S', 'Stop', ?)`, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// mcpCountEvents counts the events before and after cut.
func mcpCountEvents(t *testing.T, db string, cut time.Time) (older, newer int) {
	t.Helper()
	raw, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	stamp := cut.UTC().Format("2006-01-02T15:04:05.000000000Z")
	if err := raw.QueryRow(`SELECT count(*) FILTER (WHERE at < ?), count(*) FILTER (WHERE at >= ?) FROM events`,
		stamp, stamp).Scan(&older, &newer); err != nil {
		t.Fatal(err)
	}
	return older, newer
}

func TestMCPStartupPrunesEvents(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	now := time.Now()
	for i := range 10 {
		at := now.Add(-time.Minute)
		if i < 5 {
			at = now.Add(-8 * 24 * time.Hour)
		}
		if err := st.AppendEvent(context.Background(), model.Event{SessionID: "S", Kind: model.Stop, At: at}, nil); err != nil {
			t.Fatal(err)
		}
	}
	p := mcpStart(t)
	p.rpc("ping", nil) // answered only once startup is done
	p.close()
	if older, newer := mcpCountEvents(t, db, now.Add(-7*24*time.Hour)); older != 0 || newer != 5 {
		t.Errorf("events: %d old, %d new; want 0 and 5", older, newer)
	}
}

func TestMCPStartupPruneIsBounded(t *testing.T) {
	db := mcpEnv(t)
	mcpOpenStore(t, db) // migrates
	now := time.Now()
	mcpEvents(t, db, 10_050, now.Add(-30*24*time.Hour))
	mcpEvents(t, db, 3, now)
	p := mcpStart(t)
	p.rpc("ping", nil)
	p.close()
	if older, newer := mcpCountEvents(t, db, now.Add(-7*24*time.Hour)); older != 50 || newer != 3 {
		t.Errorf("events: %d old, %d new; want 50 left by 10 batches of 1000, and 3", older, newer)
	}
}

func TestNotifyWithoutPaneLeavesSlot(t *testing.T) {
	db := mcpEnv(t)
	cfgDir := filepath.Join(filepath.Dir(db), ".config", "curia") // db is in HOME
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("notify_bell = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := useFakeTmux(t)
	start := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	now := mcpFakeClock(t, start)
	st := mcpOpenStore(t, db)
	t.Setenv("CURIA_SESSION_ID", "S1") // no row yet: no pane to ring
	p := mcpStart(t)
	p.request("Blocking without a pane?")
	mcpPutSession(t, st, "S1", "%3", model.StateWorking, start)
	now.Store(start.Add(time.Second).UnixNano())
	p.request("Blocking with a pane?")
	p.close()
	if want := []string{"Bell %3"}; !slices.Equal(fake.Calls, want) {
		t.Errorf("tmux calls = %q, want %q: a ticket that rings nothing must not take the slot", fake.Calls, want)
	}
}

func TestMCPOverPipesChecksMessagesOnce(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	t.Setenv("CURIA_SESSION_ID", "S1")
	for _, m := range []model.Message{
		{Text: "use pnpm, not npm", Sender: model.SenderUser, TargetSession: "S1"},
		{Text: "api tests are green", Sender: model.SenderAgent, TargetSession: "S1"},
		{Text: "for someone else", Sender: model.SenderUser, TargetSession: "S2"},
	} {
		m.Kind, m.RoutedBy, m.Status, m.CreatedAt = model.KindInstruction, model.RoutedAddress, model.MsgQueued, time.Now()
		if _, err := st.CreateMessage(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	p := mcpStart(t)
	mcpHandshake(t, p)
	out, isErr := p.tool("check_messages", map[string]any{"session": "S2"})
	msgs := mcpAs[[]any](t, out["messages"])
	if isErr || len(msgs) != 2 || len(mcpAs[[]any](t, out["typed_earlier"])) != 0 {
		t.Fatalf("check_messages = %v (isError %v), want M-1 and M-2", out, isErr)
	}
	for i, want := range [][2]string{{"M-1", "user"}, {"M-2", "agent"}} {
		m := mcpAs[map[string]any](t, msgs[i])
		if m["id"] != want[0] || m["from"] != want[1] {
			t.Errorf("message %d = %v, want %s from %s", i, m, want[0], want[1])
		}
	}
	if out, _ := p.tool("check_messages", map[string]any{}); len(mcpAs[[]any](t, out["messages"])) != 0 || out["instruction"] != "No messages." {
		t.Errorf("second check_messages = %v, want none", out)
	}
	mcpQuietEnd(t, p)
	if m, _, _ := st.GetMessage(context.Background(), "M-3"); m.Status != model.MsgQueued {
		t.Errorf("S2's M-3 = %s, want queued", m.Status)
	}
}

// mcpTeams points CLAUDE_CONFIG_DIR at a new directory and returns its
// teams directory (not created).
func mcpTeams(t *testing.T) string {
	t.Helper()
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	return filepath.Join(claude, "teams")
}

// mcpCapturedTeam seeds the sessions of the captured team config (lead on
// T-5 in %16, teammates alpha-s in %17 and beta-s in %18, solo in %19) and
// writes that config, with no refresh run.
func mcpCapturedTeam(t *testing.T, st *store.Store) string {
	t.Helper()
	for _, s := range teamsCapturedSessions() {
		if err := st.UpsertSession(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	teams := mcpTeams(t)
	teamsWriteCaptured(t, teams)
	return teams
}

// mcpResolve runs mcpCaller once, in-process, as curia mcp would.
func mcpResolve(t *testing.T, st *store.Store) mcp.Caller {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	return mcpCaller(st, config.Default().LogPath, logger)(context.Background())
}

func TestCallerCarriesTaskAndTeamRole(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	mcpCapturedTeam(t, st)
	for _, c := range []struct {
		pane string
		want mcp.Caller
	}{
		{"%16", mcp.Caller{SessionID: teamsCapturedLead, TaskID: "T-5", Pane: "%16", TeamRole: model.RoleLead}},
		{"%17", mcp.Caller{SessionID: "alpha-s", TaskID: "T-5", Pane: "%17", TeamRole: model.RoleTeammate}},
		{"%19", mcp.Caller{SessionID: "solo", Pane: "%19"}},
	} {
		t.Setenv("TMUX_PANE", c.pane)
		got := mcpResolve(t, st)
		got.Repo = "" // the captured sessions have none: the directory stands in
		if got != c.want {
			t.Errorf("pane %s: caller = %+v, want %+v", c.pane, got, c.want)
		}
	}
	// The lead's ticket carries its task.
	t.Setenv("TMUX_PANE", "%16")
	if s, _ := mcpCallerOf(t, st, "Which queue for retries?"); s != teamsCapturedLead {
		t.Fatalf("session = %q, want the lead", s)
	}
	if d, _, _ := st.GetDecision(context.Background(), "D-1"); d.TaskID != "T-5" {
		t.Errorf("D-1 task = %q, want T-5", d.TaskID)
	}
}

func TestTeammateTicketRefusedBeforeAnyView(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	mcpCapturedTeam(t, st)
	t.Setenv("TMUX_PANE", "%17")
	p := mcpStart(t)
	out, isErr := p.tool("request_decision", mcpTicket("Store webhook events in Postgres or Redis?"))
	e := mcpAs[map[string]any](t, out["error"])
	if !isErr || e["code"] != "ask_lead" ||
		e["message"] != "You are a teammate in an agent team: pass this question to your team lead, because only the lead raises Curia decision tickets." {
		t.Errorf("teammate request_decision = %v (isError %v), want ask_lead", out, isErr)
	}
	if out, isErr := p.tool("check_messages", map[string]any{}); isErr || out["instruction"] != "No messages." {
		t.Errorf("teammate check_messages = %v (isError %v)", out, isErr)
	}
	mcpQuietEnd(t, p)
	if _, found, _ := st.GetDecision(context.Background(), "D-1"); found {
		t.Error("a teammate's ticket was stored")
	}
}

func TestCallerTeamRefreshFailureIsNotAnError(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	mcpPutSession(t, st, "S1", "%3", model.StateIdle, time.Now())
	teams := mcpTeams(t)
	if err := os.MkdirAll(teams, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(teams, 0); err != nil {
		t.Fatal(err)
	}
	// Empty, so t.TempDir's cleanup removes it whatever its mode.
	t.Setenv("TMUX_PANE", "%3")
	if s, _ := mcpCallerOf(t, st, "Which queue for retries?"); s != "S1" {
		t.Errorf("session = %q, want S1", s)
	}
	if c := mcpResolve(t, st); c.SessionID != "S1" || c.TeamRole != "" {
		t.Errorf("caller = %+v, want S1 as solo", c)
	}
}

// With no teams directory a refresh costs one stat, but a row that still
// names a team (the directory removed since the last refresh) is refreshed,
// so a former teammate is not refused.
func TestCallerTeamClearedWhenTeamsDirGone(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	teams := mcpCapturedTeam(t, st)
	t.Setenv("TMUX_PANE", "%17")
	if c := mcpResolve(t, st); c.TeamRole != model.RoleTeammate {
		t.Fatalf("caller = %+v, want a teammate", c)
	}
	if err := os.RemoveAll(teams); err != nil {
		t.Fatal(err)
	}
	// A caller with no team does not refresh: the others keep their rows.
	t.Setenv("TMUX_PANE", "%19")
	if c := mcpResolve(t, st); c.SessionID != "solo" || c.TeamRole != "" {
		t.Errorf("caller = %+v, want solo", c)
	}
	teamsAssert(t, st, "alpha-s", [3]string{teamsCapturedDir, model.RoleTeammate, "alpha"})
	t.Setenv("TMUX_PANE", "%17")
	if c := mcpResolve(t, st); c.SessionID != "alpha-s" || c.TeamRole != "" {
		t.Errorf("caller = %+v, want alpha-s with no team", c)
	}
	teamsAssert(t, st, "alpha-s", [3]string{})
}

// mcpTask stores a local backlog task and returns its id (T-1 first).
func mcpTask(t *testing.T, st *store.Store, title string) string {
	t.Helper()
	tk, err := st.CreateTask(context.Background(), model.Task{
		Title: title, Repo: "/repo/r", Status: model.TaskBacklog, Source: model.SourceLocal, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk.ID
}

func TestCompleteTaskOverPipes(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	id := mcpTask(t, st, "Retry webhooks")
	mcpPutSession(t, st, "S1", "%3", model.StateWorking, time.Now(), func(s *model.Session) { s.TaskID = id })
	t.Setenv("TMUX_PANE", "%3")
	p := mcpStart(t)
	mcpHandshake(t, p)
	out, isErr := p.tool("complete_task", map[string]any{
		"summary": "Added retries.", "tests_status": "passed", "tests_detail": "go test ./... ok", "task": "T-9",
	})
	want := map[string]any{
		"review": "R-1", "task": "T-1", "updated": false,
		"instruction": "The review is waiting for the user. Make sure everything is committed, then end your turn. Do not merge or push. If the user asks for changes, their note arrives as a message.",
	}
	if isErr || !reflect.DeepEqual(out, want) {
		t.Errorf("complete_task = %v (isError %v), want %v", out, isErr, want)
	}
	out, isErr = p.tool("complete_task", map[string]any{"summary": "Again.", "tests_status": "failed"})
	want["updated"] = true
	if isErr || !reflect.DeepEqual(out, want) {
		t.Errorf("second complete_task = %v (isError %v), want %v", out, isErr, want)
	}
	mcpQuietEnd(t, p)
	r, found, err := st.GetReview(context.Background(), "R-1")
	if err != nil || !found || r.TaskID != "T-1" || r.SessionID != "S1" || r.Status != model.ReviewPending ||
		r.Summary != "Again." || r.Tests != model.TestsFailed {
		t.Errorf("R-1 = %+v (found %v, err %v)", r, found, err)
	}
	if tk, _, _ := st.GetTask(context.Background(), "T-1"); tk.Status != model.TaskBacklog {
		t.Errorf("T-1 stored status = %s, want backlog", tk.Status)
	}
}

// TestMCPCompleteTaskRefusals: a teammate (known from the team refresh,
// before any view ran), a session with no task and an unknown caller are
// each refused, and nothing is stored.
func TestMCPCompleteTaskRefusals(t *testing.T) {
	db := mcpEnv(t)
	st := mcpOpenStore(t, db)
	mcpCapturedTeam(t, st) // the lead and alpha-s work on T-5
	for range 5 {
		mcpTask(t, st, "A task")
	}
	mcpPutSession(t, st, "S1", "%3", model.StateWorking, time.Now())
	for _, c := range []struct{ pane, code, message string }{
		{"%17", "ask_lead", "You are a teammate in an agent team. Tell your team lead you are done; only the lead completes the task."},
		{"%3", "no_task", "This session is not linked to a Curia task, so there is nothing to complete. End your turn with a summary instead."},
		{"%99", "no_task", "This session is not linked to a Curia task, so there is nothing to complete. End your turn with a summary instead."},
	} {
		t.Setenv("TMUX_PANE", c.pane)
		p := mcpStart(t)
		out, isErr := p.tool("complete_task", map[string]any{"summary": "Done.", "tests_status": "passed"})
		e, _ := out["error"].(map[string]any)
		if !isErr || e["code"] != c.code || e["message"] != c.message {
			t.Errorf("pane %s: complete_task = %v (isError %v), want %s", c.pane, out, isErr, c.code)
		}
		mcpQuietEnd(t, p)
	}
	if rs, err := st.ListReviews(context.Background(), store.ReviewFilter{}); err != nil || len(rs) != 0 {
		t.Errorf("reviews = %+v (err %v), want none", rs, err)
	}
	// The lead of the same team may complete T-5.
	t.Setenv("TMUX_PANE", "%16")
	p := mcpStart(t)
	if out, isErr := p.tool("complete_task", map[string]any{"summary": "Done.", "tests_status": "passed"}); isErr || out["task"] != "T-5" {
		t.Errorf("lead complete_task = %v (isError %v)", out, isErr)
	}
	mcpQuietEnd(t, p)
}
