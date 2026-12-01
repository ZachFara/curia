package main

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/lifecycle"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/testkit"
)

// TestTalkPageIsUsableWithDefaultConfig pins MIT-429: with the shipped defaults
// the Talk page has an enabled text box and a Route button.
func TestTalkPageIsUsableWithDefaultConfig(t *testing.T) {
	f := servewebNewFixW(t, true, "http", config.Default().Serve.WebWrite)
	cookie := f.login(f.device("phone"))
	r := f.do(http.MethodGet, "/say", cookie, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /say = %d, want 200", r.StatusCode)
	}
	for _, want := range []string{`<form method="post" action="/say/route">`, `<fieldset>`, `id="say-text"`, `>Route it<`} {
		if !strings.Contains(r.body, want) {
			t.Errorf("default Talk page lacks %q", want)
		}
	}
	for _, bad := range []string{"<fieldset disabled", "serve.web_write true"} {
		if strings.Contains(r.body, bad) {
			t.Errorf("default Talk page has %q", bad)
		}
	}
}

func TestTalkTabShowsDisabledWithWriteOff(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	r := f.do(http.MethodGet, "/say", cookie, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /say = %d, want 200 with writes off", r.StatusCode)
	}
	for _, want := range []string{">Talk<", "curia config set serve.web_write true", "disabled"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(r.body, "<form") || strings.Contains(r.body, "csrf") {
		t.Errorf("a disabled Talk page holds a form or a token")
	}
}

// talkFix is a zoomFix with a real repository behind session s1 and a stub
// router that answers with reply.
func talkFix(t *testing.T, reply string) (z *zoomFix, repo string) {
	t.Helper()
	z = zoomNew(t, true, "x")
	repo = filepath.Join(testkit.HermeticGit(t), "api")
	testkit.GitInit(t, repo, "main")
	err := z.st.UpdateSession(context.Background(), "s1", func(s model.Session, _ bool) model.Session {
		s.Repo, s.Branch = repo, "feat/x"
		return s
	})
	if err != nil {
		t.Fatal(err)
	}
	prev := lifecycle.SpawnBin
	lifecycle.SpawnBin = func() (string, error) { return testkit.SpawnTestBin, nil }
	t.Cleanup(func() { lifecycle.SpawnBin = prev })
	sayUseRouter(t, sayReply(sayEnvelope(t, reply)))
	return z, repo
}

func (z *zoomFix) route(text string) string {
	z.t.Helper()
	if r := z.post("/say/route", z.cookie, z.csrf, url.Values{"text": {text}}); r.StatusCode != http.StatusSeeOther {
		z.t.Fatalf("route = %d, want 303", r.StatusCode)
	}
	return z.do(http.MethodGet, "/say", z.cookie, nil).body
}

func TestTalkRoutesThenWaitsForTheConfirm(t *testing.T) {
	z, _ := talkFix(t, `{"target":"s1","kind":"instruction","confidence":0.9,"runner_up":"","runner_up_confidence":0}`)
	page := z.route("run the linter")
	for _, want := range []string{"api@feat/x", "the router suggested it (confidence 90%)", `action="/say/cancel"`, "run the linter", `value="session:s1" selected`} {
		if !strings.Contains(page, want) {
			t.Errorf("Talk page lacks %q", want)
		}
	}
	if strings.Contains(page, "/w/say/start") || strings.Contains(page, `action="/say/send"`) {
		t.Errorf("the old pickers remain")
	}
	ms := z.messages()
	if len(ms) != 1 || ms[0].Status != model.MsgHeld || ms[0].TargetSession != "s1" {
		t.Fatalf("messages = %+v, want one held to s1 (nothing auto-sends)", ms)
	}
	z.post("/say/confirm", z.cookie, z.csrf, url.Values{"id": {ms[0].ID}, "target": {"session:s1"}})
	if ms = z.messages(); ms[0].Status == model.MsgHeld {
		t.Errorf("still held after the confirm")
	}
}

func TestTalkCancelSendsNothing(t *testing.T) {
	z, _ := talkFix(t, `{"target":"s1","kind":"instruction","confidence":0.9,"runner_up":"","runner_up_confidence":0}`)
	z.route("run the linter")
	id := z.messages()[0].ID
	z.post("/say/cancel", z.cookie, z.csrf, url.Values{"id": {id}})
	if ms := z.messages(); ms[0].Status != model.MsgUndone {
		t.Errorf("status = %s, want undone", ms[0].Status)
	}
	if strings.Contains(strings.Join(z.tm.Calls, "\n"), "SendKeys") {
		t.Errorf("a canceled message was typed: %q", z.tm.Calls)
	}
}

func TestTalkChangeTargetStartsANewSession(t *testing.T) {
	z, repo := talkFix(t, `{"target":"s1","kind":"instruction","confidence":0.9,"runner_up":"","runner_up_confidence":0}`)
	z.route("fix the build")
	id := z.messages()[0].ID
	z.post("/say/confirm", z.cookie, z.csrf, url.Values{"id": {id}, "target": {"repo:" + repo}})
	var got []model.Message
	for _, m := range z.messages() {
		if m.Status != model.MsgUndone {
			got = append(got, m)
		}
	}
	if len(got) != 1 || got[0].Kind != "session" || got[0].TargetRepo != repo || got[0].Status != "delivered" || got[0].RoutedBy != model.RoutedOverridden {
		t.Fatalf("messages = %+v, want one delivered overridden session message for %s", got, repo)
	}
	if !strings.Contains(strings.Join(z.tm.Calls, "\n"), "NewWindow") {
		t.Errorf("no window was opened: %q", z.tm.Calls)
	}
}

// ?compact=1 marks the page for the quick-speak panel; the stylesheet (say.css) hides the nav for that marker only.
func TestTalkCompactMarker(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	const marker = `class="say-compact"`
	if r := f.do(http.MethodGet, "/say", cookie, nil); strings.Contains(r.body, marker) || !strings.Contains(r.body, "/static/say.css") {
		t.Errorf("plain /say must load say.css without the compact marker")
	}
	if r := f.do(http.MethodGet, "/say?compact=1", cookie, nil); !strings.Contains(r.body, marker) {
		t.Errorf("/say?compact=1 lacks the compact marker")
	}
}
