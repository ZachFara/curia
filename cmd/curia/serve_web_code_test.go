package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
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
		for _, want := range []string{"fix &lt;b&gt;it&lt;/b&gt;", "<pre>x := 1</pre>", "<b>Bash</b> go test ./...", "api@feat/x", "Working", `action="/code/send"`} {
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
}

func TestCodeSendDeliversWithoutAHold(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	codeState(t, f, model.StateIdle)
	r := f.post("/code/send", cookie, csrf, url.Values{"session": {"s1"}, "text": {"hello there"}})
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/code/s1" {
		t.Fatalf("send = %d to %q", r.StatusCode, r.Header.Get("Location"))
	}
	ms := f.messages()
	if len(ms) != 1 || ms[0].Status != model.MsgDelivered || ms[0].Text != "hello there" || ms[0].TargetSession != "s1" {
		t.Fatalf("messages = %+v, want one delivered", ms)
	}
	if !strings.Contains(strings.Join(f.tm.Calls, "\n"), "SendKeys") {
		t.Errorf("nothing was typed: %q", f.tm.Calls)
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
