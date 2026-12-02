package main

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// MIT-582: the New session screen lists recent folders, validates the folder and starts an app
// session there with the text as its first prompt.

func TestCodeFolderOK(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for dir, ok := range map[string]bool{dir: true, dir + "/": false, dir + "/../" + filepath.Base(dir): false, "rel/dir": false, file: false, dir + "/missing": false, "": false} {
		if got := codeFolderOK(dir) == nil; got != ok {
			t.Errorf("codeFolderOK(%q) ok = %v, want %v", dir, got, ok)
		}
	}
}

func TestCodeNewFolders(t *testing.T) {
	now := time.Now()
	home := t.TempDir()
	proj, scratch := filepath.Join(home, "Ark", "proj"), filepath.Join(home, "Library", "Application Support", "Claude", "x")
	for _, d := range []string{proj, scratch} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	var ss []model.Session
	for i, cwd := range []string{scratch, "/tmp", "/private/tmp", proj, proj, home} {
		ss = append(ss, model.Session{Cwd: cwd, UpdatedAt: now.Add(-time.Duration(i+1) * time.Hour)})
	}
	got := codeNewFolders(ss, home, now)
	if len(got) != 2 || got[0].Path != proj || got[0].Name != "proj" || got[0].Parent != "~/Ark" || got[0].Age != "4h" || got[1].Parent != filepath.Dir(home) {
		t.Errorf("folders = %+v", got)
	}
}

func TestCodeNewPageAndStart(t *testing.T) {
	f, a, cookie, _ := appCodeFix(t) // s1 is an app session in a.repo
	page := f.do(http.MethodGet, "/code/new", cookie, nil)
	for _, want := range []string{"Describe a task or ask a question", "Choose a folder", `data-folder="` + a.repo + `"`, `name="model"`, `name="effort"`, `action="/code/start"`} {
		if !strings.Contains(page.body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if body := f.do(http.MethodGet, "/code/s1", cookie, nil).body; !strings.Contains(body, `href="/code/new"`) {
		t.Error("the Code page has no New session entry")
	}
}

func TestCodeNewRefusalsAndStart(t *testing.T) {
	f, a, cookie, csrf := appCodeFix(t)
	for name, form := range map[string]url.Values{
		"no text":    {"folder": {a.repo}, "text": {" "}},
		"bad folder": {"folder": {a.repo + "/nope"}, "text": {"x"}},
		"bad model":  {"folder": {a.repo}, "text": {"x"}, "model": {"gpt"}},
	} {
		r := f.post("/code/start", cookie, csrf, form)
		if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/code/new" {
			t.Errorf("%s: %d %q, want a redirect back to /code/new", name, r.StatusCode, r.Header.Get("Location"))
		}
	}
	if _, err := os.Stat(a.log); err == nil {
		t.Error("a refused form started claude")
	}
	r := f.post("/code/start", cookie, csrf, url.Values{"folder": {a.repo}, "text": {"fix the build"}, "model": {"haiku"}, "effort": {"high"}})
	loc := r.Header.Get("Location")
	if r.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, "/code/") || loc == "/code/new" {
		t.Fatalf("start = %d %q", r.StatusCode, loc)
	}
	logged := a.logHas(t, "fix the build")
	if !strings.Contains(logged, "--model haiku") || !strings.Contains(logged, "--effort high") {
		t.Errorf("model or effort not passed: %s", logged)
	}
	s, found, _ := f.st.GetSession(context.Background(), strings.TrimPrefix(loc, "/code/"))
	if !found || s.Kind != model.SessionKindApp || s.Cwd != a.repo {
		t.Errorf("session = %+v found %v", s, found)
	}
}

func TestCodeNewOffWithoutApps(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	if r := f.do(http.MethodGet, "/code/new", cookie, nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("/code/new without app sessions = %d, want 404", r.StatusCode)
	}
	if body := f.do(http.MethodGet, "/code/s1", cookie, nil).body; strings.Contains(body, "New session") {
		t.Error("New session offered without app sessions")
	}
}

// MIT-601: a terminal session with no tmux pane is watch only; Continue forks it into an app session.
func TestCodeOutsideSessionContinue(t *testing.T) {
	f, a, cookie, csrf := appCodeFix(t)
	ctx := context.Background()
	if err := f.st.SetSessionKind(ctx, "s1", model.SessionKindTerminal); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateSession(ctx, "s1", func(s model.Session, _ bool) model.Session { s.Pane, s.Model = "", "haiku"; return s }); err != nil {
		t.Fatal(err)
	}
	body := f.do(http.MethodGet, "/code/s1", cookie, nil).body
	for _, want := range []string{"Outside tmux · watch only", "Curia can only watch this session. Continue it here to reply.", `action="/code/continue"`, "Continue in Curia"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if !strings.Contains(body, `aria-label="Message" autocomplete="off" disabled`) || strings.Contains(body, `action="/w/jump/switch"`) {
		t.Error("composer not disabled or Jump offered")
	}
	r := f.post("/code/continue", cookie, csrf, url.Values{"session": {"s1"}, "text": {"carry on"}})
	loc := r.Header.Get("Location")
	if !strings.HasPrefix(loc, "/code/") || loc == "/code/s1" {
		t.Fatalf("continue redirected to %q", loc)
	}
	logged := a.logHas(t, "carry on")
	if !strings.Contains(logged, "--resume s1 --fork-session --session-id "+strings.TrimPrefix(loc, "/code/")) || !strings.Contains(logged, "--model haiku") {
		t.Errorf("fork args: %s", logged)
	}
	if s, _, _ := f.st.GetSession(ctx, strings.TrimPrefix(loc, "/code/")); s.Kind != model.SessionKindApp || s.Cwd != a.repo {
		t.Errorf("forked session = %+v", s)
	}
}

func TestCodeKindClaudeApp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for cwd, want := range map[string]string{home + "/Library/Application Support/Claude/scratch-workspaces/x": "Claude app", home + "/proj": "Outside tmux"} {
		if got := codeKind(model.Session{Cwd: cwd}); got != want {
			t.Errorf("codeKind(%s) = %q, want %q", cwd, got, want)
		}
	}
	if got := codeKind(model.Session{Pane: "%1"}); got != "Terminal" {
		t.Errorf("codeKind with a pane = %q", got)
	}
}

// Enter in the new-session prompt uses the Code composer's handler (app.js has no second copy).
func TestCodeNewEnterSendsLikeTheComposer(t *testing.T) {
	f, _, cookie, _ := appCodeFix(t)
	js := servewebBody(t, f.do(http.MethodGet, "/static/app.js", cookie, nil))
	for _, want := range []string{"function enterSends(e)", "box.addEventListener('keydown', enterSends)", "ns.elements.text.addEventListener('keydown', enterSends)"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}
