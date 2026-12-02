package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestPlanScreenRendersTheForm(t *testing.T) {
	z, repo := talkFix(t, `{}`)
	r := z.do(http.MethodGet, "/plan", z.cookie, nil)
	for _, want := range []string{">Plan<", `action="/w/plan/start"`, `name="idea"`, `name="folder"`, `<option value="` + repo + `">`} {
		if r.StatusCode != http.StatusOK || !strings.Contains(r.body, want) {
			t.Errorf("GET /plan = %d, lacks %q", r.StatusCode, want)
		}
	}
}

func TestPlanStartIsHeldThenLaunchesWithTheFirstPrompt(t *testing.T) {
	z, repo := talkFix(t, `{}`)
	form := url.Values{"name": {"Atlas"}, "folder": {repo}, "key": {"ATL"}, "idea": {"a map of everything"}}
	r := z.post("/w/plan/start", z.cookie, z.csrf, form)
	m := heldID.FindStringSubmatch(r.body)
	if r.StatusCode != http.StatusOK || m == nil || !strings.Contains(r.body, "Nothing has happened yet") {
		t.Fatalf("start = %d, want a held page:\n%s", r.StatusCode, r.body)
	}
	id := m[1]
	if ms := z.messages(); len(ms) != 0 {
		t.Fatalf("messages before the confirm = %+v, want none", ms)
	}
	z.post("/w/confirm", z.cookie, z.csrf, url.Values{"id": {id}})
	ms := z.messages()
	want := "Use the curia-plan skill. Project: Atlas. Idea: a map of everything. Cairn project: ATL."
	if len(ms) != 1 || ms[0].Text != want || ms[0].TargetRepo != repo || ms[0].Kind != model.KindSession || ms[0].Status != model.MsgDelivered {
		t.Fatalf("messages = %+v, want one delivered session message %q", ms, want)
	}
	if !strings.Contains(strings.Join(z.tm.Calls, "\n"), "NewWindow") {
		t.Errorf("no window was opened: %q", z.tm.Calls)
	}
	if body := z.do(http.MethodGet, "/plan", z.cookie, nil).body; !strings.Contains(body, "Atlas") {
		t.Errorf("the plan is not listed:\n%s", body)
	}
}

// MIT-645: a plan whose folder is gone, or that has been starting for over an hour, is failed.
func TestPlanStateFlagsGoneFoldersAndEndedPlans(t *testing.T) {
	now := serveT0
	cases := []struct {
		name, folder string
		started      time.Time
		linked       bool
		want         string
	}{
		{"folder gone", "/no/such/dir", now, true, "failed"},
		{"no session after an hour", t.TempDir(), now.Add(-2 * time.Hour), false, "ended"},
		{"no session yet", t.TempDir(), now.Add(-10 * time.Minute), false, "starting"},
		{"session linked", t.TempDir(), now.Add(-2 * time.Hour), true, ""},
	}
	for _, c := range cases {
		if got := planState(c.folder, c.started, now, c.linked); got != c.want {
			t.Errorf("%s: planState = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPlanStartRefusesABadFolder(t *testing.T) {
	z, _ := talkFix(t, `{}`)
	r := z.post("/w/plan/start", z.cookie, z.csrf, url.Values{"name": {"A"}, "folder": {"/no/such/dir"}, "idea": {"x"}})
	if strings.Contains(r.body, "Nothing has happened yet") {
		t.Errorf("a missing folder was held")
	}
}

func TestPlanPageShowsTheConversation(t *testing.T) {
	z, _ := talkFix(t, `{}`)
	z.web.Code = true
	r := z.do(http.MethodGet, "/plan/s1", z.cookie, nil)
	for _, want := range []string{"Description", "No description yet", ">Tasks<", `data-panel="code-one/chat?id=s1"`, `action="/code/send"`} {
		if r.StatusCode != http.StatusOK || !strings.Contains(r.body, want) {
			t.Errorf("GET /plan/s1 = %d, lacks %q in %s", r.StatusCode, want, r.body)
		}
	}
	if r = z.do(http.MethodGet, "/plan/nope", z.cookie, nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown plan = %d, want 404", r.StatusCode)
	}
}
