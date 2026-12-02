package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// codeFix is a write-on fixture with session s1 whose transcript is lines.
func codeFix(t *testing.T, code bool, lines string) (*servewebFix, string, string) {
	t.Helper()
	f := servewebWFix(t)
	f.web.Code = code
	f.session("")
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	err := f.st.UpdateSession(context.Background(), "s1", func(s model.Session, _ bool) model.Session {
		s.Repo, s.Branch, s.TranscriptPath, s.State = "/r/api", "feat/x", p, model.StateWorking
		return s
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	return f, cookie, f.csrf(cookie)
}

func TestCodeRendersConversation(t *testing.T) {
	f, cookie, _ := codeFix(t, true, `{"type":"user","message":{"content":"fix <b>it</b>"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Done.\n`+"```"+`\nx := 1\n`+"```"+`"},{"type":"tool_use","id":"t","name":"Bash","input":{"command":"go test ./..."}}]}}
`)
	for _, p := range []string{"/code", "/code/s1"} {
		r := f.do(http.MethodGet, p, cookie, nil)
		for _, want := range []string{"fix &lt;b&gt;it&lt;/b&gt;", "<pre><code>x := 1</code></pre>", `<b>Bash</b> <span class="arg">go test ./...</span>`, "api@feat/x", "Thinking", `action="/code/send"`} {
			if r.StatusCode != 200 || !strings.Contains(r.body, want) {
				t.Errorf("%s = %d, lacks %q", p, r.StatusCode, want)
			}
		}
	}
	if strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, "<b>it</b>") {
		t.Error("hostile text not escaped")
	}
	if r := f.do(http.MethodGet, "/code/nope", cookie, nil); r.StatusCode != 404 {
		t.Errorf("unknown session = %d", r.StatusCode)
	}
}

func TestCodeSideListMarksCurrent(t *testing.T) {
	f, cookie, _ := codeFix(t, true, `{"type":"user","message":{"content":"hi"}}`+"\n")
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{`<details class="sessions" open>`, `<a href="/code/s1" aria-current="page"><span class="st g" data-s="working">`} {
		if !strings.Contains(body, want) {
			t.Errorf("side list lacks %q", want)
		}
	}
}

func TestCodeWindowAndBefore(t *testing.T) {
	var b strings.Builder
	for i := range 250 {
		fmt.Fprintf(&b, `{"type":"user","message":{"content":"msg%03d"}}`+"\n", i)
	}
	f, cookie, _ := codeFix(t, true, b.String())
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	if !strings.Contains(body, "msg249") || !strings.Contains(body, "msg050") || strings.Contains(body, "msg049") {
		t.Fatalf("not the last 200 entries")
	}
	i := strings.Index(body, "?before=")
	if i < 0 {
		t.Fatal("no load earlier link")
	}
	off := body[i+8 : i+8+strings.IndexByte(body[i+8:], '"')]
	older := f.do(http.MethodGet, "/code/s1?before="+off, cookie, nil).body
	if !strings.Contains(older, "msg049") || !strings.Contains(older, "msg000") || strings.Contains(older, "msg050") {
		t.Errorf("?before= did not show the earlier entries")
	}
	if !strings.Contains(older, `data-panel="code-one/chat?id=s1&amp;before=`+off) { // else a refetch drops back to the newest window
		t.Errorf("panel refetch loses ?before=")
	}
}

func TestCodeSendDeliversWithoutAHold(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	codeState(t, f, model.StateIdle)
	r := f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"hello there"}})
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/code/s1" {
		t.Fatalf("send = %d to %q", r.StatusCode, r.Header.Get("Location"))
	}
	// exactly the owner's text: no "Message M-1 from the user" label, no check_messages
	if got := sent(f); !slices.Equal(got, []string{"SendKeys %1 hello there"}) {
		t.Errorf("typed %q", got)
	}
}

func TestCodeSendRefusals(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	if r := f.post("/code/send", cookie, "bad", url.Values{"session": {"s1"}, "text": {"x"}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("bad csrf = %d", r.StatusCode)
	}
	codeState(t, f, model.StateStale)
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"x"}})
	f.post("/code/send", cookie, csrf, url.Values{"session": {"nope"}, "text": {"x"}})
	if n := len(f.messages()); n != 0 {
		t.Errorf("%d messages for a stale or unknown session", n)
	}
}

func TestCodeOffAndWriteOff(t *testing.T) {
	f, cookie, csrf := codeFix(t, false, "")
	for _, p := range []string{"/code", "/code/s1", "/p/code-one/chat?id=s1"} {
		if r := f.do(http.MethodGet, p, cookie, nil); r.StatusCode != 404 {
			t.Errorf("GET %s with web_code off = %d", p, r.StatusCode)
		}
	}
	if r := f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"x"}}); r.StatusCode != 404 || len(f.messages()) != 0 {
		t.Errorf("send with web_code off = %d", r.StatusCode)
	}
	if strings.Contains(f.do(http.MethodGet, "/say", cookie, nil).body, `href="/code"`) {
		t.Error("nav shows Code while off")
	}
	w := servewebNewFix(t, true, "http")
	w.web.Code = true
	w.session("")
	c2 := w.login(w.device("p"))
	if b := w.do(http.MethodGet, "/code/s1", c2, nil).body; strings.Contains(b, "csrf") || !strings.Contains(b, "disabled") {
		t.Errorf("write off: page offers a send form")
	}
	if r := w.do(http.MethodPost, "/code/send", c2, url.Values{"session": {"s1"}, "text": {"x"}}, func(r *http.Request) { r.Header.Set("Origin", w.origin()) }); r.StatusCode != 404 {
		t.Errorf("send with write off = %d", r.StatusCode)
	}
}

func codeState(t *testing.T, f *servewebFix, st model.State) {
	t.Helper()
	if err := f.st.UpdateSession(context.Background(), "s1", func(s model.Session, _ bool) model.Session { s.State = st; return s }); err != nil {
		t.Fatal(err)
	}
}

func TestCodeRendersMarkdownSafely(t *testing.T) {
	md := "## Plan\n\nDo **this** and `that`:\n\n- one\n- two\n\n1. first\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nSee [docs](https://x.io/a) and [bad](javascript:alert(1)) <script>alert(1)</script> **open"
	line, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": md}})
	f, cookie, _ := codeFix(t, true, string(line)+"\n")
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{
		"<h4>Plan</h4>", "<strong>this</strong>", "<code>that</code>", "<ul><li>one</li><li>two</li></ul>", "<ol><li>first</li></ol>", "<th>a</th>", "<td>2</td>",
		`<a href="https://x.io/a" target="_blank" rel="noopener noreferrer">docs</a>`, "&lt;script&gt;", "[bad](javascript:alert(1))", "**open",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, bad := range []string{"<script>alert", `href="javascript`} {
		if strings.Contains(body, bad) {
			t.Errorf("page has %q", bad)
		}
	}
}

func sent(f *servewebFix) []string {
	var out []string
	for _, c := range f.tm.Calls {
		if strings.HasPrefix(c, "SendKeys") || strings.HasPrefix(c, "Press") || strings.HasPrefix(c, "Paste") {
			out = append(out, c)
		}
	}
	return out
}

func TestCodeSlashAndPickersTypeRaw(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	codeState(t, f, model.StateIdle)
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"/compact"}})
	f.post("/code/cmd", cookie, csrf, url.Values{"session": {"s1"}, "kind": {"model"}, "value": {"sonnet"}})
	f.post("/code/cmd", cookie, csrf, url.Values{"session": {"s1"}, "kind": {"effort"}, "value": {"high"}})
	f.post("/code/cmd", cookie, csrf, url.Values{"session": {"s1"}, "kind": {"model"}, "value": {"gpt-9"}})
	f.post("/code/cmd", cookie, csrf, url.Values{"session": {"s1"}, "kind": {"rm"}, "value": {"-rf"}})
	want := []string{"SendKeys %1 /compact", "SendKeys %1 /model sonnet", "SendKeys %1 /effort high"}
	if got := sent(f); !slices.Equal(got, want) {
		t.Errorf("typed %q, want %q", got, want)
	}
	if n := len(f.messages()); n != 0 {
		t.Errorf("%d messages for raw commands", n)
	}
}

func TestCodeStop(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "") // the fixture's session is working
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{`action="/code/stop"`, `action="/code/cmd"`, "<option>opus</option>", "<option>xhigh</option>", `aria-label="Effort" title="Effort"`} {
		if !strings.Contains(body, want) {
			t.Errorf("working page lacks %q", want)
		}
	}
	if r := f.post("/code/stop", cookie, "bad", url.Values{"session": {"s1"}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("bad csrf = %d", r.StatusCode)
	}
	f.post("/code/stop", cookie, csrf, url.Values{"session": {"s1"}})
	if got := sent(f); !slices.Equal(got, []string{"Press %1 Escape"}) {
		t.Errorf("calls = %q", got)
	}
	if strings.Contains(body, `action="/code/stop" hidden`) {
		t.Error("Stop hidden while working")
	}
	codeState(t, f, model.StateIdle)
	if !strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, `action="/code/stop" hidden`) {
		t.Error("Stop shown while idle") // rendered hidden so the live refresh can show it
	}
	f.post("/code/stop", cookie, csrf, url.Values{"session": {"s1"}})
	if len(sent(f)) != 1 {
		t.Errorf("interrupted an idle session: %q", sent(f))
	}
}

func TestCodeNewRoutesOffAndStale(t *testing.T) {
	f, cookie, csrf := codeFix(t, false, "")
	for _, p := range []string{"/code/cmd", "/code/stop"} {
		if r := f.post(p, cookie, csrf, url.Values{"session": {"s1"}, "kind": {"model"}, "value": {"opus"}}); r.StatusCode != 404 {
			t.Errorf("%s with web_code off = %d", p, r.StatusCode)
		}
	}
	f, cookie, csrf = codeFix(t, true, "")
	codeState(t, f, model.StateStale)
	f.post("/code/cmd", cookie, csrf, url.Values{"session": {"s1"}, "kind": {"model"}, "value": {"opus"}})
	f.post("/code/stop", cookie, csrf, url.Values{"session": {"s1"}})
	if got := sent(f); len(got) != 0 {
		t.Errorf("typed into a stale session: %q", got)
	}
}

func TestCodeMultilineIsOnePaste(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	codeState(t, f, model.StateIdle)
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"line one\nline two"}})
	if got := sent(f); !slices.Equal(got, []string{"Paste %1 line one\nline two"}) {
		t.Errorf("typed %q", got)
	}
}

const codePermScreen = " Create file\n hello.txt\n Do you want to create hello.txt?\n \u276f 1. Yes\n   2. Yes, and switch to accept edits for this session (shift+tab)\n   3. No\n\n Esc to cancel \u00b7 Tab to amend\n"

func TestCodePermissionCard(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	codeState(t, f, model.StateWaiting)
	f.tm.Screen = codePermScreen
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{"Do you want to create hello.txt?", `action="/code/choose"`, `value="3">3. No`, "2. Yes, and switch to accept edits"} {
		if !strings.Contains(body, want) {
			t.Errorf("card lacks %q", want)
		}
	}
	f.post("/code/choose", cookie, csrf, url.Values{"session": {"s1"}, "n": {"3"}})
	f.post("/code/choose", cookie, csrf, url.Values{"session": {"s1"}, "n": {"9"}})
	if got := sent(f); !slices.Equal(got, []string{"Press %1 Down Down Enter"}) {
		t.Errorf("keys %q", got)
	}
	codeState(t, f, model.StateIdle)
	f.tm.Screen = decideIdleScreen
	if strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, "/code/choose") {
		t.Error("card shown with no prompt")
	}
}

func TestCodeCommandsMenu(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	home := t.TempDir()
	t.Setenv("HOME", home) // after the fixture, which sets its own
	for p, c := range map[string]string{
		".claude/commands/ship.md":       "---\ndescription: Ship it <b>now</b>\n---\nbody secret",
		".claude/skills/deploy/SKILL.md": "---\nname: deploy\ndescription: Deploy the app\n---\n",
		".claude/commands/bad name!.md":  "x",
	} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0o750)
		if err := os.WriteFile(filepath.Join(home, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{`data-cmd="/model"`, `data-cmd="/compact"`, `data-cmd="/ship"`, "Ship it &lt;b&gt;now&lt;/b&gt;", `data-cmd="/deploy"`, "Deploy the app"} {
		if !strings.Contains(body, want) {
			t.Errorf("menu lacks %q", want)
		}
	}
	if strings.Contains(body, "bad name") || strings.Contains(body, "body secret") {
		t.Error("menu has a bad name or a file body")
	}
}

func TestCodePill(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	for st, want := range map[model.State]string{model.StateWorking: `data-state="working"`, model.StateNeedsDecision: `data-state="needs"`, model.StateIdle: `data-state="idle"`} {
		codeState(t, f, st)
		if body := f.do(http.MethodGet, "/code/s1", cookie, nil).body; !strings.Contains(body, want) || !strings.Contains(body, `data-heat="0.`) || !strings.Contains(body, "/h · hotter than 0% of your week · CPU ") {
			t.Errorf("%s: no %s, heat or tooltip", st, want)
		}
	}
}

func TestCodeSubAgentView(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, `{"type":"user","message":{"content":"parent text"}}`+"\n")
	var tp string
	if s, ok, _ := f.st.GetSession(context.Background(), "s1"); ok {
		tp = s.TranscriptPath
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(tp), "subagents"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(tp), "subagents", "agent-ag1.jsonl"), []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"sub **says** hi"},{"type":"tool_use","id":"x","name":"Read","input":{"file_path":"/r/a.go"}}]}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateSessionTx(context.Background(), "s1", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
		if err := tx.OpenSubagent(context.Background(), "s1", "ag1", "Explore", "look <around>", serveT0); err != nil {
			return cur, err
		}
		return cur, tx.OpenSubagent(context.Background(), "s1", "../../etc", "Explore", "evil", serveT0)
	}); err != nil {
		t.Fatal(err)
	}
	body := f.do(http.MethodGet, "/code/s1?agent=ag1", cookie, nil).body
	for _, want := range []string{"Sub-agent of", "Explore", "look &lt;around&gt;", "<strong>says</strong>", `<b>Read</b> <span class="arg">/r/a.go</span>`, `href="/code/s1"`} {
		if !strings.Contains(body, want) {
			t.Errorf("sub view lacks %q", want)
		}
	}
	for _, bad := range []string{"parent text", `class="bar"`, `action="/code/stop"`} {
		if strings.Contains(body, bad) {
			t.Errorf("sub view has %q", bad)
		}
	}
	if main := f.do(http.MethodGet, "/code/s1", cookie, nil).body; !strings.Contains(main, `href="/code/s1?agent=ag1"`) {
		t.Error("sidebar does not link the sub-agent")
	}
	for _, p := range []string{"/code/s1?agent=nope", "/code/s1?agent=..%2F..%2Fetc"} {
		if r := f.do(http.MethodGet, p, cookie, nil); r.StatusCode != 404 && strings.Contains(r.body, "parent text") {
			t.Errorf("%s = %d with the parent's text", p, r.StatusCode)
		}
	}
	_ = csrf
}

// MIT-446: the session that needs you lists first, ahead of a more recent one, and /code opens it.
func TestCodeSessionsNeedsYouFirst(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	s := readSession("s2", model.StateWaiting, "%2")
	s.UpdatedAt, s.StartedAt = f.clock().Add(-time.Hour), f.clock().Add(-2*time.Hour)
	if err := f.st.UpsertSession(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	body := f.do(http.MethodGet, "/code", cookie, nil).body
	if i, j := strings.Index(body, `href="/code/s2"`), strings.Index(body, `href="/code/s1"`); i < 0 || j < 0 || i > j {
		t.Errorf("waiting s2 at %d, working s1 at %d; want s2 listed first", i, j)
	}
	if !strings.Contains(body, `name="session" value="s2"`) {
		t.Error("/code did not open the session that needs you")
	}
}

func TestCodeSidebarSubagents(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	ctx := context.Background()
	if err := f.st.UpdateSessionTx(ctx, "s1", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
		for _, k := range []string{"old", "run"} {
			if err := tx.OpenSubagent(ctx, "s1", k, "Agent-"+k, "desc "+k, serveT0); err != nil {
				return cur, err
			}
		}
		return cur, tx.CloseSubagent(ctx, "s1", "", "Agent-old", model.SubagentStats{TokensIn: 40000, TokensOut: 2500, LastTool: "Grep", Failed: true}, serveT0.Add(time.Minute))
	}); err != nil {
		t.Fatal(err)
	}
	s1, _, _ := f.st.GetSession(ctx, "s1")
	sd := filepath.Join(filepath.Dir(s1.TranscriptPath), "subagents")
	if err := os.MkdirAll(sd, 0o750); err != nil {
		t.Fatal(err)
	}
	live := `{"type":"assistant","message":{"usage":{"input_tokens":7000,"output_tokens":500},"content":[{"type":"text","text":"Waiting for store-before.time profile"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(sd, "agent-run.jsonl"), []byte(live), 0o600); err != nil {
		t.Fatal(err)
	}
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	run, old := strings.Index(body, "Agent-run"), strings.Index(body, "Agent-old")
	if run < 0 || old < 0 || run > old {
		t.Fatalf("running not listed first (run %d, old %d)", run, old)
	}
	checkAgentsSection(t, body, run, old)
	for _, want := range []string{`data-s="running"`, `data-s="failed"`, "Waiting for store-before.time profile", "7.5k tok", "Last tool: Grep", "43k tok"} {
		if !strings.Contains(body, want) {
			t.Errorf("sidebar lacks %q", want)
		}
	}
}

func TestCodeToolCallOpensUp(t *testing.T) {
	long := strings.Repeat("x", 5000)
	tr := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/r/a.go"}},{"type":"tool_use","id":"t2","name":"Agent","input":{"description":"dig"}}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"` + long + `"},{"type":"tool_result","tool_use_id":"t2","content":"done\nagentId: ag1"}]}}` + "\n"
	f, cookie, _ := codeFix(t, true, tr)
	s, _, _ := f.st.GetSession(context.Background(), "s1")
	if err := os.MkdirAll(filepath.Join(filepath.Dir(s.TranscriptPath), "subagents"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(s.TranscriptPath), "subagents", "agent-ag1.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateSessionTx(context.Background(), "s1", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
		if err := tx.OpenSubagent(context.Background(), "s1", "ag1", "Explore", "has one", serveT0); err != nil {
			return cur, err
		}
		return cur, tx.OpenSubagent(context.Background(), "s1", "ag2", "Explore", "has none", serveT0)
	}); err != nil {
		t.Fatal(err)
	}
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{
		`<details class="call" data-id="t1">`, `<b>Read</b>`, "<h4>Input</h4>", "&#34;file_path&#34;: &#34;/r/a.go&#34;", "<h4>Result</h4>", "show all",
		`<p><a href="/code/s1?agent=ag1">Open this sub-agent`, `<a class="sa" href="/code/s1?agent=ag1">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "agent=ag2") || !strings.Contains(body, `<div class="sa">`) {
		t.Error("a sub-agent without a transcript must not be a link")
	}
}

// A send while the pane cannot take typing (a prompt is open) is queued for the
// agent's next stop, shown as a pending bubble, and can be canceled (MIT-514).
func TestCodeSendWhileBusyQueuesAndShowsPending(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	f.tm.Screen = codePermScreen
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"when you can, rebase"}})
	if got := sent(f); len(got) != 0 {
		t.Errorf("typed %q into a busy pane", got)
	}
	ms := f.messages()
	if len(ms) != 1 || ms[0].Status != model.MsgQueued || ms[0].TargetSession != "s1" || ms[0].Text != "when you can, rebase" {
		t.Fatalf("messages = %+v, want one queued for s1", ms)
	}
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{"when you can, rebase", "Queued · a dialog is open", `action="/code/unqueue"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	f.post("/code/unqueue", cookie, csrf, url.Values{"session": {"s1"}, "id": {ms[0].ID}})
	if got := f.messages()[0].Status; got != model.MsgCanceled {
		t.Errorf("status after cancel = %s", got)
	}
	if body := f.do(http.MethodGet, "/code/s1", cookie, nil).body; strings.Contains(body, "not received yet") {
		t.Error("a canceled message is still shown as pending")
	}
}

// MIT-584: a message queued behind the feedback survey (which stays after the 0
// key) shows as a pending bubble that says so.
func TestCodeQueuedBehindSurveyShowsWhy(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	survey, err := os.ReadFile("../../internal/deliver/testdata/prompt/lc5-survey-idle.txt")
	if err != nil {
		t.Fatal(err)
	}
	f.tm.Screen = string(survey)
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"hello there"}})
	if got := sent(f); !slices.Equal(got, []string{"Press %1 0"}) {
		t.Errorf("sent %q, want only the 0 that dismisses the survey", got)
	}
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{"hello there", "Queued · waiting for the feedback survey"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

// MIT-595: a message queued over a minute says since when on Code and the
// Overview, and Retry types it once the pane takes it.
func TestCodeStuckMessageShowsSinceAndRetries(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	f.tm.Screen = codePermScreen
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"when you can, rebase"}})
	if strings.Contains(f.do(http.MethodGet, "/code/s1", cookie, nil).body, "/code/retry") {
		t.Error("Retry offered before a minute")
	}
	f.now.Store(f.clock().Add(2 * time.Minute).UnixNano())
	for _, p := range []string{"/code/s1", "/sessions"} {
		body := f.do(http.MethodGet, p, cookie, nil).body
		for _, want := range []string{"a dialog is open", "waiting 2m", `action="/code/retry"`, `action="/code/unqueue"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", p, want)
			}
		}
	}
	f.post("/code/retry", cookie, csrf, url.Values{"session": {"s1"}, "id": {f.messages()[0].ID}})
	if got := f.messages()[0].Status; got != model.MsgQueued || len(sent(f)) != 0 {
		t.Fatalf("retry into a dialog: status %s, sent %q", got, sent(f))
	}
	idle, err := os.ReadFile("../../internal/deliver/testdata/prompt/lc3-idle-auto-200col.txt")
	if err != nil {
		t.Fatal(err)
	}
	f.tm.Screen = string(idle)
	f.post("/code/retry", cookie, csrf, url.Values{"session": {"s1"}, "id": {f.messages()[0].ID}})
	if got := f.messages()[0].Status; got != model.MsgDelivered || len(sent(f)) != 1 {
		t.Errorf("retry at an idle prompt: status %s, sent %q", got, sent(f))
	}
}

// MIT-558: a slash command the pane cannot take is held (kind command, never
// text for the agent), shown as waiting to run, and can be canceled.
func TestCodeSlashWhileBusyIsHeld(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	f.tm.Screen = codePermScreen
	f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"/compact"}})
	if got := sent(f); len(got) != 0 {
		t.Errorf("typed %q into a busy pane", got)
	}
	ms := f.messages()
	if len(ms) != 1 || ms[0].Kind != model.KindCommand || ms[0].Status != model.MsgQueued || ms[0].Text != "/compact" {
		t.Fatalf("messages = %+v, want one queued command", ms)
	}
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{"/compact", "Waiting to run", `action="/code/unqueue"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	f.post("/code/unqueue", cookie, csrf, url.Values{"session": {"s1"}, "id": {ms[0].ID}})
	if got := f.messages()[0].Status; got != model.MsgCanceled {
		t.Errorf("status after cancel = %s", got)
	}
}

// The composer is outside the panel the 10-second refresh swaps, so a draft survives it.
func TestCodeComposerIsOutsideTheRefreshedPanel(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	if body := f.do(http.MethodGet, "/p/code-one/chat?id=s1", cookie, nil).body; strings.Contains(body, "<textarea") {
		t.Error("the refreshed panel holds the composer")
	}
	if body := f.do(http.MethodGet, "/code/s1", cookie, nil).body; !strings.Contains(body, `name="text"`) {
		t.Error("the page has no composer")
	}
}

// checkAgentsSection wants one Agents section with the finished agents folded after the running one.
func checkAgentsSection(t *testing.T, body string, run, old int) {
	t.Helper()
	if strings.Count(body, "<h3>Agents</h3>") != 1 || strings.Contains(body, "Background tasks") || strings.Contains(body, "Sub-agents</h3>") {
		t.Error("want exactly one Agents section")
	}
	for _, want := range []string{`<header class="dh">`, `data-info aria-label="Close session info"`, "1 running", `<span class="dim tk">`} {
		if !strings.Contains(body, want) {
			t.Errorf("drawer lacks %q", want)
		}
	}
	if fin := strings.Index(body, `<details class="fin"`); fin < 0 || fin > old || run > fin || !strings.Contains(body, "1 finished") {
		t.Errorf("finished agents are not folded after the running one (run %d, fold %d, old %d)", run, fin, old)
	}
}

// Owner, 2026-11-30: the grid keeps going while sub-agents work after the main
// agent goes idle, labeled as sub-agents, with no Stop (it would interrupt main).
func TestCodePillSubagentsWorkingWhileMainIdle(t *testing.T) {
	var v webCodeView
	codePillFor(&v, model.Session{ID: "s", State: model.StateIdle, SubagentsActive: 3})
	if v.Pill != "working" || v.PillLabel != "3 sub-agents working" || v.Working {
		t.Errorf("pill %q %q working %v", v.Pill, v.PillLabel, v.Working)
	}
}

func TestCodeLabelShowsHomeFolderSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	id := "abcdef123456"
	for _, c := range []struct {
		s    model.Session
		want string
	}{
		{model.Session{ID: id, Cwd: home}, "~"},
		{model.Session{ID: id}, "session abcdef12"},
		{model.Session{ID: id, Cwd: home, Repo: "/r/taskapp", Branch: "fix/x"}, "taskapp@fix/x · ~"},
		{model.Session{ID: id, Cwd: "/r/taskapp", Repo: "/r/taskapp", Branch: "main"}, "taskapp@main"},
	} {
		if got := codeLabel(c.s); got != c.want {
			t.Errorf("codeLabel(%+v) = %q, want %q", c.s, got, c.want)
		}
	}
}
