package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// MIT-511: the switch under a pinned skill is held, then writes review.auto_repos for that repository.
func TestServewebAutoSkillSwitchWritesPerRepoSetting(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	form := url.Values{"repo": {"/src/api"}, "skill": {"code-review"}, "on": {"true"}}
	r := f.post("/w/settings/autoskill", cookie, tok, form)
	if r.StatusCode != http.StatusOK || !strings.Contains(r.body, "/src/api") || !strings.Contains(r.body, "code-review") {
		t.Fatalf("prepare = %d %q, want the repository and skill on the confirm step", r.StatusCode, r.body)
	}
	path, err := configUserPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); err == nil {
		t.Fatal("the file was written before the confirm")
	}
	if c := f.post("/w/confirm", cookie, tok, url.Values{"id": {heldID.FindStringSubmatch(r.body)[1]}}); c.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirm = %d", c.StatusCode)
	}
	if b, rerr := os.ReadFile(filepath.Clean(path)); rerr != nil || !strings.Contains(string(b), `"/src/api" = ["code-review"]`) {
		t.Errorf("the switch was not written: %v %q", rerr, b)
	}
	if r = f.post("/w/settings/autoskill", cookie, tok, url.Values{"repo": {"/src/api"}, "skill": {"not-pinned"}, "on": {"true"}}); r.StatusCode != http.StatusSeeOther {
		t.Errorf("a skill that is not pinned was held: %d", r.StatusCode)
	}
}
