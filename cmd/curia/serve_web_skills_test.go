package main

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

func skillWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSkillListReadsUserProjectAndEnabledPlugins(t *testing.T) {
	home, repo, plug := t.TempDir(), t.TempDir(), t.TempDir()
	skillWrite(t, filepath.Join(home, ".claude", "skills"), "review", "---\nname: review\ndescription: Review a change. Use it often.\n---\nbody")
	skillWrite(t, filepath.Join(home, ".claude", "skills"), "folded", "---\ndescription: >\n  Folded text\n  goes on. More.\n---\n")
	skillWrite(t, filepath.Join(repo, ".claude", "skills"), "local", "---\ndescription: \"Project one\"\n---\n")
	skillWrite(t, filepath.Join(plug, "skills"), "audit", "---\ndescription: Audit it.\n---\n")
	pd := filepath.Join(home, ".claude", "plugins")
	_ = os.MkdirAll(pd, 0o750)
	_ = os.WriteFile(filepath.Join(pd, "installed_plugins.json"), []byte(`{"plugins":{"p@m":[{"installPath":"`+plug+`"}],"q@m":[{"installPath":"/nope"}]}}`), 0o600)
	_ = os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"enabledPlugins":{"p@m":true,"q@m":false}}`), 0o600)

	var got []string
	for _, s := range skillList(home, []string{repo}) {
		got = append(got, s.Name+"|"+s.Desc+"|"+s.Source)
	}
	want := []string{
		"folded|Folded text goes on.|user",
		"local|Project one|project " + filepath.Base(repo),
		"p:audit|Audit it.|plugin p",
		"review|Review a change.|user",
	}
	if !slices.Equal(got, want) {
		t.Errorf("skills = %q, want %q", got, want)
	}
}

// skillFix is a write-on fixture with sessions s1 and s2 idle, s3 ended, and one skill.
func skillFix(t *testing.T) (*servewebFix, string, string) {
	t.Helper()
	f := servewebWFix(t)
	f.session("")
	skillWrite(t, filepath.Join(f.home, ".claude", "skills"), "review", "---\ndescription: Review.\n---\n")
	ctx := context.Background()
	for id, st := range map[string]model.State{"s2": model.StateIdle, "s3": model.StateEnded} {
		s := readSession(id, st, "%"+id[1:])
		s.UpdatedAt, s.StartedAt = f.clock(), f.clock()
		if err := f.st.UpsertSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		f.tm.Panes = append(f.tm.Panes, tmux.Pane{ID: s.Pane, Session: "work", WindowID: "@" + id[1:], ServerStart: f.clock().Add(-time.Hour)})
	}
	cookie := f.login(f.device("phone"))
	return f, cookie, f.csrf(cookie)
}

func TestSkillBatchIsHeldThenSentWithPerSessionResults(t *testing.T) {
	f, cookie, csrf := skillFix(t)
	r := f.post("/w/skills/send", cookie, csrf, url.Values{"skill": {"review"}, "extra": {"the PR"}, "session": {"s1", "s2", "s3"}})
	m := heldID.FindStringSubmatch(r.body)
	if r.StatusCode != http.StatusOK || m == nil || !strings.Contains(r.body, "/review the PR into 3 sessions") {
		t.Fatalf("prepare = %d:\n%s", r.StatusCode, r.body)
	}
	if got := sent(f); len(got) != 0 {
		t.Fatalf("typed before the confirmation: %q", got)
	}
	if r := f.post("/w/confirm", cookie, csrf, url.Values{"id": {m[1]}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirm = %d", r.StatusCode)
	}
	want := []string{"SendKeys %1 /review the PR", "SendKeys %2 /review the PR"}
	if got := sent(f); !slices.Equal(got, want) {
		t.Errorf("typed %q, want %q", got, want)
	}
	page := f.do(http.MethodGet, "/say", cookie, nil).body
	for _, w := range []string{"Sent /review the PR to 2 of 3 sessions.", "Not sent: s3", "(ended)"} {
		if !strings.Contains(page, w) {
			t.Errorf("result lacks %q:\n%s", w, page)
		}
	}
}

func TestSkillBatchNamesAPermissionPromptAndRefusesBadForms(t *testing.T) {
	f, cookie, csrf := skillFix(t)
	if err := f.st.UpdateSession(context.Background(), "s2", func(s model.Session, _ bool) model.Session { s.State = model.StateWaiting; return s }); err != nil {
		t.Fatal(err)
	}
	rs := f.web.skillSend(&webCtx{Ctx: context.Background(), Now: f.clock()}, "/review", []string{"s1", "s2", "nope"})
	if rs[0].Why != "" || rs[1].Why != "waiting on a permission prompt" || rs[2].Why != "no such session" {
		t.Errorf("results = %+v", rs)
	}
	for _, form := range []url.Values{{"skill": {"nope"}, "session": {"s1"}}, {"skill": {"review"}}, {"skill": {"review"}, "session": {"zz"}}} {
		f.post("/w/skills/send", cookie, csrf, form)
	}
	if got := sent(f); len(got) != 1 {
		t.Errorf("typed %q, want only the direct send to s1", got)
	}
}
