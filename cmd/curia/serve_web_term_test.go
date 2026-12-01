package main

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

func TestTermRuns(t *testing.T) {
	got := termRuns("plain \x1b[1;31mred <b> & bold\x1b[0m \x1b[38;5;200mx\x1b[42mgreen\x1b[39;49m\x1b[?25h\x1b[2K!")
	want := []termRun{
		{"", "plain "}, {"bd f1", "red <b> & bold"}, {"", " x"}, {"b2", "green"}, {"", "!"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("runs = %q, want %q", got, want)
	}
}

func TestTermPanelMirrorsThePane(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	f.tm.Styled = "\x1b[32mok <script>\x1b[0m\nnext"
	body := f.do(http.MethodGet, "/p/code-one/term?id=s1", cookie, nil).body
	if want := `<span class="f2">ok &lt;script&gt;</span>`; !strings.Contains(body, want) || !strings.Contains(body, "\nnext") || strings.Contains(body, "<script>") {
		t.Errorf("panel = %q", body)
	}
	if page := f.do(http.MethodGet, "/code/s1", cookie, nil).body; !strings.Contains(page, `data-term="/p/code-one/term?id=s1"`) || !strings.Contains(page, `action="/w/code-one/ctrlc"`) {
		t.Error("page has no terminal view")
	}
}

func TestTermKeysAndCtrlCHold(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	f.post("/code/key", cookie, csrf, url.Values{"session": {"s1"}, "key": {"tab"}})
	f.post("/code/key", cookie, csrf, url.Values{"session": {"s1"}, "key": {"C-c"}}) // not a button: refused
	if got := sent(f); !slices.Equal(got, []string{"Press %1 Tab"}) {
		t.Fatalf("keys = %q", got)
	}
	r := f.post("/w/code-one/ctrlc", cookie, csrf, url.Values{"session": {"s1"}})
	m := heldID.FindStringSubmatch(r.body)
	if m == nil || len(sent(f)) != 1 {
		t.Fatalf("ctrl-c not held: %d %q, sent %q", r.StatusCode, r.body, sent(f))
	}
	if r := f.post("/w/confirm", cookie, csrf, url.Values{"id": {m[1]}}); r.Header.Get("Location") != "/code/s1" {
		t.Errorf("confirm goes to %q", r.Header.Get("Location"))
	}
	if got := sent(f); !slices.Equal(got, []string{"Press %1 Tab", "Press %1 C-c"}) {
		t.Errorf("after confirm = %q", got)
	}
}

func termTabsFix(t *testing.T) (*servewebFix, string, string) {
	f, cookie, csrf := codeFix(t, true, "")
	f.tm.Panes = append(f.tm.Panes, tmux.Pane{ID: "%7", Session: "work", WindowName: "curia-term-1"}, tmux.Pane{ID: "%8", Session: "work", WindowName: "editor"})
	return f, cookie, csrf
}

func TestCodeTabsListTerminals(t *testing.T) {
	f, cookie, _ := termTabsFix(t)
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{">Conversation<", `data-pane="%7"`, ">term-1<", "+ Terminal", `action="/w/code-one/closeterm"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, `data-view="term"`) {
		t.Error("the agent's own pane has a tab")
	}
	if strings.Contains(body, `data-pane="%8"`) {
		t.Error("a window not named curia-term-* got a tab")
	}
}

func TestCodeNewTerminalOpensInTheSessionDir(t *testing.T) {
	f, cookie, csrf := termTabsFix(t)
	if err := f.st.UpdateSession(context.Background(), "s1", func(s model.Session, _ bool) model.Session { s.Cwd = "/r/api"; return s }); err != nil {
		t.Fatal(err)
	}
	f.post("/code/term-new", cookie, csrf, url.Values{"session": {"s1"}})
	if !slices.ContainsFunc(f.tm.Calls, func(c string) bool { return strings.HasPrefix(c, "NewWindow work curia-term-2 /r/api ") }) {
		t.Errorf("calls = %q", f.tm.Calls)
	}
}

func TestCodeTermKeysAndCloseStayOnTerminals(t *testing.T) {
	f, cookie, csrf := termTabsFix(t)
	f.post("/code/key", cookie, csrf, url.Values{"session": {"s1"}, "key": {"tab"}, "pane": {"%7"}})
	f.post("/code/key", cookie, csrf, url.Values{"session": {"s1"}, "key": {"tab"}, "pane": {"%8"}}) // not a terminal
	if got := sent(f); !slices.Equal(got, []string{"Press %7 Tab"}) {
		t.Errorf("keys = %q", got)
	}
	kills := func() int {
		return len(slices.DeleteFunc(slices.Clone(f.tm.Calls), func(c string) bool { return !strings.HasPrefix(c, "KillPane") }))
	}
	for _, pane := range []string{"%8", "%1"} { // another window, and the agent's own pane
		if r := f.post("/w/code-one/closeterm", cookie, csrf, url.Values{"session": {"s1"}, "pane": {pane}}); heldID.FindStringSubmatch(r.body) != nil {
			t.Errorf("close of %s was held, want a refusal", pane)
		}
	}
	r := f.post("/w/code-one/closeterm", cookie, csrf, url.Values{"session": {"s1"}, "pane": {"%7"}})
	m := heldID.FindStringSubmatch(r.body)
	if m == nil || kills() != 0 {
		t.Fatalf("close not held: %q, kills %d", r.body, kills())
	}
	f.post("/w/confirm", cookie, csrf, url.Values{"id": {m[1]}})
	if kills() != 1 || !slices.Contains(f.tm.Calls, "KillPane %7") {
		t.Errorf("after confirm calls = %q", f.tm.Calls)
	}
}

func TestCloseTerminalAsksInline(t *testing.T) {
	f, cookie, csrf := termTabsFix(t)
	if r := f.post("/w/code-one/closeterm", cookie, csrf, url.Values{"session": {"s1"}, "pane": {"%7"}, "inline": {"1"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("inline close status %d, want a redirect back to the Code page", r.StatusCode)
	}
	page := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	m := heldID.FindStringSubmatch(page)
	if m == nil || !strings.Contains(page, `action="/w/confirm"`) || !strings.Contains(page, "Close?") {
		t.Fatalf("no inline confirm on the terminal tab: %q", page)
	}
	f.post("/w/confirm", cookie, csrf, url.Values{"id": {m[1]}})
	if !slices.Contains(f.tm.Calls, "KillPane %7") {
		t.Errorf("after confirm calls = %q", f.tm.Calls)
	}
}

func TestCodeSendFlashOnlyForRefusals(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	f.post("/code/key", cookie, csrf, url.Values{"session": {"s1"}, "key": {"tab"}})
	if body := f.do(http.MethodGet, "/code/s1", cookie, nil).body; strings.Contains(body, `class="flash`) {
		t.Error("a routine success shows a banner")
	}
	f.post("/code/term-send", cookie, csrf, url.Values{"session": {"s1"}, "pane": {"%99"}, "text": {"ls"}})
	if body := f.do(http.MethodGet, "/code/s1", cookie, nil).body; !strings.Contains(body, "not sent: that terminal is closed") {
		t.Error("a refusal shows no message")
	}
}

func TestTermRunsDropTrailingBlankRows(t *testing.T) {
	got := termRuns("hi\x1b[1m  \n\x1b[0m\n\n   \n")
	if want := []termRun{{"", "hi"}}; !slices.Equal(got, want) {
		t.Errorf("runs = %q, want %q", got, want)
	}
}
