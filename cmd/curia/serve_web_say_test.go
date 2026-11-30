package main

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/lifecycle"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/testkit"
)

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

func TestTalkListsSessionsAndStartsANewOne(t *testing.T) {
	z := zoomNew(t, true, "x")
	repo := filepath.Join(testkit.HermeticGit(t), "api")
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
	page := z.do(http.MethodGet, "/say", z.cookie, nil).body
	for _, want := range []string{"api@feat/x · idle", `action="/say/send"`, `action="/w/say/start"`, `value="repo:` + repo + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("Talk page lacks %q", want)
		}
	}
	if r := z.post("/w/say/start", z.cookie, z.csrf, url.Values{"repo": {"repo:/nowhere"}, "text": {"hi"}}); heldID.MatchString(r.body) {
		t.Errorf("an unknown repository was held")
	}
	r := z.post("/w/say/start", z.cookie, z.csrf, url.Values{"repo": {"repo:" + repo}, "text": {"fix the build"}})
	m := heldID.FindStringSubmatch(r.body)
	if m == nil {
		t.Fatalf("not held:\n%s", r.body)
	}
	id := m[1]
	if len(z.messages()) != 0 {
		t.Fatalf("a message exists before the confirmation")
	}
	z.confirm(id)
	ms := z.messages()
	if len(ms) != 1 || ms[0].Kind != "session" || ms[0].TargetRepo != repo || ms[0].Status != "delivered" {
		t.Fatalf("messages = %+v, want one delivered session message for %s", ms, repo)
	}
	if !strings.Contains(strings.Join(z.tm.Calls, "\n"), "NewWindow") {
		t.Errorf("no window was opened: %q", z.tm.Calls)
	}
}
