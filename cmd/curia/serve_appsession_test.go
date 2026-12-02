package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/transcript"
)

// fakeClaudeMain is the claude of these tests (the real one never runs): it appends its arguments
// and every stdin line to fake.log in its working directory (the session folder) and answers each user line with a result.
func fakeClaudeMain() {
	log, _ := os.OpenFile("fake.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	defer func() { _ = log.Close() }()
	_, _ = log.WriteString("ARGS " + strings.Join(os.Args[1:], " ") + "\n")
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		_, _ = log.WriteString(sc.Text() + "\n")
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success","total_cost_usd":0.25}` + "\n")
	}
}

type appFix struct {
	reg  *appRegistry
	repo string // the folder the fake claude runs in
	log  string
}

func newAppFix(t *testing.T, st *store.Store) *appFix {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CURIA_FAKE_CLAUDE", "1")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	reg := newAppRegistry(ctx, st, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Now, filepath.Join(dir, "cfg"))
	reg.bin, reg.exe = os.Args[0], "/bin/curia"
	repo := t.TempDir()
	return &appFix{reg: reg, repo: repo, log: filepath.Join(repo, "fake.log")}
}

// logHas waits until the fake's log holds want and returns the log.
func (a *appFix) logHas(t *testing.T, want string) string {
	t.Helper()
	var b []byte
	for range 200 {
		b, _ = os.ReadFile(filepath.Clean(a.log))
		if strings.Contains(string(b), want) {
			return string(b)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("fake claude log lacks %q:\n%s", want, b)
	return ""
}

func TestAppStartSendResume(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	ctx := context.Background()
	id, err := a.reg.Start(ctx, a.repo, "haiku", "", "first prompt")
	if err != nil {
		t.Fatal(err)
	}
	s, found, _ := f.st.GetSession(ctx, id)
	if !found || s.Kind != model.SessionKindApp || s.Pane != "" {
		t.Fatalf("row = %+v found %v", s, found)
	}
	logged := a.logHas(t, "first prompt")
	if !strings.Contains(logged, "--session-id "+id) || !strings.Contains(logged, "--permission-prompt-tool") {
		t.Errorf("args: %s", logged)
	}
	cfg, err := os.ReadFile(filepath.Clean(filepath.Join(a.reg.dir, id+".mcp.json")))
	if err != nil || !strings.Contains(string(cfg), `"CURIA_APP_SESSION":"1"`) || !strings.Contains(string(cfg), `"CURIA_SESSION_ID":"`+id+`"`) {
		t.Errorf("mcp config %s, %v", cfg, err)
	}
	// the hook's upsert must not reset the kind
	if err := f.st.UpsertSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := f.st.GetSession(ctx, id); got.Kind != model.SessionKindApp {
		t.Errorf("kind after a hook upsert = %q", got.Kind)
	}
	if err := a.reg.Interrupt(id); err != nil {
		t.Fatal(err)
	}
	a.logHas(t, `"subtype":"interrupt"`)
}

func TestAppResumesAfterTheProcessDies(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	ctx := context.Background()
	id, err := a.reg.Start(ctx, a.repo, "", "", "hi")
	if err != nil {
		t.Fatal(err)
	}
	a.logHas(t, "hi")
	// the process dies; the next send resumes it
	a.reg.Stop(id)
	if a.reg.Running(id) {
		t.Fatal("still running after Stop")
	}
	if err := a.reg.Interrupt(id); err == nil {
		t.Error("interrupt of a stopped session succeeded")
	}
	if err := a.reg.Send(ctx, id, "after the restart"); err != nil {
		t.Fatal(err)
	}
	logged := a.logHas(t, "after the restart")
	if !strings.Contains(logged, "--resume "+id) {
		t.Errorf("no --resume in %s", logged)
	}
}

func TestAppQueuedDelivery(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	ctx := context.Background()
	id, err := a.reg.Start(ctx, a.repo, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.session("") // terminal session s1: never flushed by the app loop
	queue := func(target string, kind model.MessageKind, text string) model.Message {
		m := sayPlanRow(sayPlan{}, text, kind, model.MsgQueued, model.RoutedManual, time.Now())
		m.TargetSession = target
		m, err := f.st.CreateMessage(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m1, m2, m3 := queue(id, model.KindInstruction, "scheduled hello"), queue(id, model.KindCommand, "/compact"), queue("s1", model.KindInstruction, "for the pane")
	if err := a.reg.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	logged := a.logHas(t, "/compact")
	if !strings.Contains(logged, "scheduled hello") {
		t.Errorf("log: %s", logged)
	}
	for _, c := range []struct {
		id   string
		want model.MessageStatus
	}{{m1.ID, model.MsgDelivered}, {m2.ID, model.MsgDelivered}, {m3.ID, model.MsgQueued}} {
		if got, _, _ := f.st.GetMessage(ctx, c.id); got.Status != c.want {
			t.Errorf("%s status = %s, want %s", c.id, got.Status, c.want)
		}
	}
	// delivered once: a second flush writes nothing new
	_ = a.reg.Flush(ctx)
	if b, _ := os.ReadFile(a.log); strings.Count(string(b), "scheduled hello") != 1 {
		t.Errorf("delivered twice: %s", b)
	}
}

// appCodeFix is codeFix with s1 turned into an idle app session whose child the fake plays.
func appCodeFix(t *testing.T) (*servewebFix, *appFix, string, string) {
	t.Helper()
	f, cookie, csrf := codeFix(t, true, "")
	a := newAppFix(t, f.st)
	f.web.Apps = a.reg
	codeState(t, f, model.StateIdle)
	if err := f.st.UpdateSession(context.Background(), "s1", func(s model.Session, _ bool) model.Session { s.Cwd = a.repo; return s }); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetSessionKind(context.Background(), "s1", model.SessionKindApp); err != nil {
		t.Fatal(err)
	}
	return f, a, cookie, csrf
}

func TestAppCodePageAndSend(t *testing.T) {
	f, a, cookie, csrf := appCodeFix(t)
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{"App session · not running", `action="/code/open-term"`, `data-kind="App"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "Terminal session") || strings.Contains(body, `action="/w/jump/switch"`) {
		t.Error("an app session shows terminal furniture")
	}
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"hello app"}})
	if logged := a.logHas(t, "hello app"); !strings.Contains(logged, "--resume s1") {
		t.Errorf("not resumed: %s", logged)
	}
	if got := sent(f); len(got) != 0 {
		t.Errorf("tmux was typed to: %q", got)
	}
	if body = f.do(http.MethodGet, "/code/s1", cookie, nil).body; strings.Contains(body, "Not running") {
		t.Error("still says not running after the resume")
	}
	if !strings.Contains(body, "Starting Claude") || !strings.Contains(body, "hello app") || strings.Contains(body, "No conversation text") {
		t.Errorf("no first-prompt bubble with Starting Claude before the transcript exists: %s", body)
	}
	f.post("/code/stop", cookie, csrf, url.Values{"session": {"s1"}})
	a.logHas(t, `"subtype":"interrupt"`)
	f.post("/code/choose", cookie, csrf, url.Values{"session": {"s1"}, "n": {"1"}})
	if got := sent(f); len(got) != 0 {
		t.Errorf("choose typed to tmux: %q", got)
	}
}

func TestAppPermissionAllowAndDeny(t *testing.T) {
	f, _, cookie, csrf := appCodeFix(t)
	ctx := context.Background()
	add := func(cmd string) int64 {
		in, _ := json.Marshal(map[string]string{"command": cmd})
		id, err := f.st.AddAppPermission(ctx, store.AppPermission{SessionID: "s1", ToolName: "Bash", Input: string(in), ToolUseID: "tu"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a1, a2 := add("touch one"), add("rm -rf two")
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{"touch one", "rm -rf two", `action="/code/perm"`, "Allow", "Deny"} {
		if !strings.Contains(body, want) {
			t.Errorf("card lacks %q", want)
		}
	}
	f.post("/code/perm", cookie, csrf, url.Values{"session": {"s1"}, "id": {strconv.FormatInt(a1, 10)}, "answer": {"allow"}})
	f.post("/code/perm", cookie, csrf, url.Values{"session": {"s1"}, "id": {strconv.FormatInt(a2, 10)}, "answer": {"deny"}, "message": {"not that"}})
	for id, want := range map[int64][2]string{a1: {"allow", ""}, a2: {"deny", "not that"}} {
		p, _, _ := f.st.GetAppPermission(ctx, id)
		if p.Status != want[0] || p.Message != want[1] {
			t.Errorf("prompt %d = %s %q, want %v", id, p.Status, p.Message, want)
		}
	}
	if left, _ := f.st.PendingAppPermissions(ctx, "s1"); len(left) != 0 {
		t.Errorf("%d prompts still pending", len(left))
	}
}

func TestAppPermissionAllowAllButton(t *testing.T) {
	f, _, cookie, csrf := appCodeFix(t)
	ctx := context.Background()
	add := func() int64 {
		id, err := f.st.AddAppPermission(ctx, store.AppPermission{SessionID: "s1", ToolName: "Bash", Input: `{"command":"ls"}`, ToolUseID: "tu"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a1, a2 := add(), add()
	f.post("/code/perm", cookie, csrf, url.Values{"session": {"s1"}, "id": {strconv.FormatInt(a1, 10)}, "answer": {"allowall"}})
	if m, _ := f.st.SessionPermMode(ctx, "s1"); m != "all" {
		t.Errorf("mode = %q, want all", m)
	}
	if p, _, _ := f.st.GetAppPermission(ctx, a2); p.Status != "allow" {
		t.Errorf("other pending prompt = %s", p.Status)
	}
	s, _, _ := f.st.GetSession(ctx, "s1")
	if got := f.web.codeAppPerm(ctx, "d", s, url.Values{"id": {strconv.FormatInt(a2, 10)}, "answer": {"allow"}}, time.Now()); got != "Already allowed" {
		t.Errorf("second click = %q", got)
	}
	f.post("/code/cmd", cookie, csrf, url.Values{"session": {"s1"}, "kind": {"permissions"}, "value": {"ask"}})
	if m, _ := f.st.SessionPermMode(ctx, "s1"); m != "ask" {
		t.Errorf("mode = %q, want ask", m)
	}
}

func TestAppOpenInTerminal(t *testing.T) {
	f, a, cookie, csrf := appCodeFix(t)
	if err := a.reg.Send(context.Background(), "s1", "wake"); err != nil {
		t.Fatal(err)
	}
	a.logHas(t, "wake")
	f.tm.Panes = append(f.tm.Panes, tmux.Pane{ID: "%9", Session: "work", WindowName: "x"})
	f.post("/code/open-term", cookie, csrf, url.Values{"session": {"s1"}})
	var call string
	for _, c := range f.tm.Calls {
		if strings.HasPrefix(c, "NewWindow") {
			call = c
		}
	}
	if !strings.Contains(call, "work curia-s1") || !strings.HasSuffix(call, "claude --resume s1") {
		t.Errorf("window call = %q", call)
	}
	if a.reg.Running("s1") {
		t.Error("child still running after the hand-over")
	}
	if s, _, _ := f.st.GetSession(context.Background(), "s1"); s.Kind == model.SessionKindApp {
		t.Errorf("kind = %q, want terminal", s.Kind)
	}
}

func TestAppOpenInTerminalRefusesWhileWorking(t *testing.T) {
	f, _, cookie, csrf := appCodeFix(t)
	codeState(t, f, model.StateWorking)
	f.post("/code/open-term", cookie, csrf, url.Values{"session": {"s1"}})
	for _, c := range f.tm.Calls {
		if strings.HasPrefix(c, "NewWindow") {
			t.Errorf("window opened while working: %s", c)
		}
	}
}

func TestPlanStartsAppSession(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	f.web.Apps = a.reg
	ctx := context.Background()
	repo := a.repo
	m := sayPlanRow(sayPlan{}, "plan the thing", model.KindSession, model.MsgHeld, model.RoutedConfirmed, time.Now())
	m.TargetRepo, m.HoldUntil = repo, time.Now().Add(time.Minute)
	m, err := f.st.CreateMessage(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ReleaseMessage(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if line := f.web.startApp(ctx, m, "", "", time.Now()); !strings.Contains(line, "started an app session") {
		t.Fatalf("line = %q", line)
	}
	a.logHas(t, "plan the thing")
	got, _, _ := f.st.GetMessage(ctx, m.ID)
	if got.Status != model.MsgDelivered || got.ResultRef == "" {
		t.Fatalf("message = %s %q", got.Status, got.ResultRef)
	}
	if s, _, _ := f.st.GetSession(ctx, got.ResultRef); s.Kind != model.SessionKindApp || s.Cwd != repo {
		t.Errorf("session = %+v", s)
	}
}

func TestAppCostFromResultLine(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	ctx := context.Background()
	id, err := a.reg.Start(ctx, a.repo, "", "", "hi")
	if err != nil {
		t.Fatal(err)
	}
	var got []model.CostSample
	for range 200 { // the fake answers each prompt with a result line carrying total_cost_usd
		got, _ = f.st.CostSince(ctx, time.Now().Add(-time.Hour))
		if len(got) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(got) != 1 || got[0].SessionID != id || got[0].CostUSD != 0.25 {
		t.Errorf("cost samples = %+v", got)
	}
}

func TestAppLiveRowHasNoJump(t *testing.T) {
	f, _, cookie, _ := appCodeFix(t)
	if body := f.do(http.MethodGet, "/sessions", cookie, nil).body; !strings.Contains(body, `id="s-s1"`) || strings.Contains(body, `action="/w/jump/switch"`) {
		t.Errorf("an app row shows Jump, or the row is missing")
	}
}

func TestCodeMergeSent(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	es := []transcript.Entry{
		{Kind: "user", Text: "first", At: t0},
		{Kind: "assistant", Text: "reply", At: t0.Add(10 * time.Second)},
		{Kind: "assistant", Text: "more", At: t0.Add(30 * time.Second)},
	}
	sent := []appSent{
		{At: t0.Add(5 * time.Second), Text: "mid-turn"},    // not in the transcript: shown, in time order
		{At: t0.Add(-time.Second), Text: "first"},          // in the transcript: not doubled
		{At: t0.Add(40 * time.Second), Text: "at the end"}, // after every entry
	}
	var got []string
	for _, e := range codeMergeSent(es, sent, false) {
		got = append(got, e.Text)
	}
	if want := "first,mid-turn,reply,more,at the end"; strings.Join(got, ",") != want {
		t.Errorf("order = %v, want %s", got, want)
	}
}

// MIT-580: a turn's result line leaves the session idle, so the page does not offer Stop on it.
func TestAppResultMarksSessionIdle(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	ctx := context.Background()
	id, err := a.reg.Start(ctx, a.repo, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateSession(ctx, id, func(s model.Session, _ bool) model.Session { s.State = model.StateWorking; return s }); err != nil {
		t.Fatal(err)
	}
	if err := a.reg.Send(ctx, id, "hi"); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if s, _, _ := f.st.GetSession(ctx, id); s.State == model.StateIdle {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Error("session still working after the result line")
}

// A resumed process counts its cost from 0 again; the session's total keeps
// what earlier processes spent, since the store reads the newest sample as the total.
func TestAppCostAddsAcrossProcesses(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	ctx := context.Background()
	id, err := a.reg.Start(ctx, a.repo, "", "", "hi")
	if err != nil {
		t.Fatal(err)
	}
	var first float64
	for range 200 { // the fake's first process reports 0.25
		if first, _ = f.st.NewestCost(ctx, id); first > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	a.reg.recordCost(id, json.RawMessage(`{"type":"result","total_cost_usd":0.25}`), a.reg.costBase(id)) // a resumed process's first result
	if got, err := f.st.NewestCost(ctx, id); err != nil || first != 0.25 || got != 0.5 {
		t.Errorf("first %v, total after a resume %v (%v), want 0.25 then 0.5", first, got, err)
	}
}

// Open in terminal failed live with "refusing window name curia-38dc5b6…":
// the name must pass tmux's window-name rule for a real session id.
func TestAppWindowNameIsValidForTmux(t *testing.T) {
	for _, id := range []string{"38dc5b69-d7db-48d2-b6b2-2ef9caca079a", "s1", "a/b…c"} {
		if n := appWindowName(id); !tmux.ValidWindowName(n) {
			t.Errorf("appWindowName(%q) = %q, refused by tmux", id, n)
		}
	}
	if got := appWindowName("38dc5b69-d7db-48d2-b6b2-2ef9caca079a"); got != "curia-38dc5b69" {
		t.Errorf("name = %q, want curia-38dc5b69", got)
	}
}

// Live test: Open in terminal put its window in the owner's "caffeinate" session.
func TestAppTmuxPickPrefersCuria(t *testing.T) {
	ps := []tmux.Pane{{Session: "caffeinate"}, {Session: "research"}, {Session: "curia"}}
	if got := appTmuxPick(ps); got != "curia" {
		t.Errorf("picked %q, want curia", got)
	}
	if got := appTmuxPick(ps[:2]); got != "caffeinate" {
		t.Errorf("without curia picked %q, want the first", got)
	}
}

// Stop shows only while the app session is working with a live child (MIT-581).
func TestAppStopNeedsLiveChildAndWorking(t *testing.T) {
	f, _, cookie, csrf := appCodeFix(t)
	const hidden = `action="/code/stop" hidden`
	codeState(t, f, model.StateWorking)
	if !strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, hidden) {
		t.Error("Stop shows on a working session with no live child")
	}
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"hi"}})
	codeState(t, f, model.StateWorking)
	if strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, hidden) {
		t.Error("Stop hidden on a working session with a live child")
	}
	codeState(t, f, model.StateIdle)
	if !strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, hidden) {
		t.Error("Stop shows on an idle session")
	}
}

func TestCodeSendAtRoundsUpToFiveMinutes(t *testing.T) {
	for in, want := range map[string]string{"2026-12-01T10:00:00": "2026-12-01T11:00", "2026-12-01T10:01:00": "2026-12-01T11:05", "2026-12-01T23:58:30": "2026-12-02T01:00"} {
		tm, _ := time.ParseInLocation("2006-01-02T15:04:05", in, time.Local)
		if got := codeSendAt(tm); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestAppKeepsModelAndEffortOnResume(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	ctx := context.Background()
	id, err := a.reg.Start(ctx, a.repo, "sonnet", "high", "go")
	if err != nil {
		t.Fatal(err)
	}
	a.logHas(t, "go")
	if got, _ := f.st.SessionEffort(ctx, id); got != "high" {
		t.Fatalf("stored effort = %q", got)
	}
	if sent := a.reg.Sent(id); len(sent) != 1 || sent[0].Text != "go" { // the page's first bubble
		t.Errorf("sent = %+v", sent)
	}
	a.reg.Stop(id) // serve restarts: the next send resumes
	if err := a.reg.Send(ctx, id, "again"); err != nil {
		t.Fatal(err)
	}
	logged := a.logHas(t, "again")
	if !strings.Contains(logged, "--resume "+id+" --model sonnet --effort high") {
		t.Errorf("resume args lack model and effort: %s", logged)
	}
}

func TestHeldSessionStartsAsAppSession(t *testing.T) {
	f := servewebWFix(t)
	a := newAppFix(t, f.st)
	f.web.Apps = a.reg
	ctx := context.Background()
	m := sayPlanRow(sayPlan{}, "talk to me", model.KindSession, model.MsgHeld, model.RoutedConfirmed, time.Now())
	m.TargetRepo, m.HoldUntil = a.repo, time.Now().Add(time.Minute)
	m, err := f.st.CreateMessage(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ReleaseMessage(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if line := f.web.spawnHeldSession(ctx, m, time.Now()); !strings.Contains(line, "app session") {
		t.Fatalf("line = %q", line)
	}
	a.logHas(t, "talk to me")
}
