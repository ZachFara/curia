package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/testkit"
)

func TestSessionsScreenHasRunSkillFormAndOneCheckboxPerLiveSession(t *testing.T) {
	f, cookie, _ := skillFix(t)
	page := f.do(http.MethodGet, "/sessions", cookie, nil).body
	for _, want := range []string{`id="skills-form"`, `action="/w/skills/send"`, `<option value="review">review: Review.</option>`, `name="extra"`} {
		if !strings.Contains(page, want) {
			t.Errorf("sessions page lacks %q", want)
		}
	}
	if n := strings.Count(page, `type="checkbox" name="session"`); n != 2 {
		t.Errorf("%d session checkboxes, want 2 (s1 and s2 are live, s3 ended)", n)
	}
	if strings.Contains(page, `value="s3" form=`) {
		t.Error("the ended session has a checkbox")
	}
}

// The panel refresh swaps the table; app.js must carry the ticks across (a string contract like the keys test: there is no JS runner).
func TestAppJSKeepsSkillTicksAcrossRefresh(t *testing.T) {
	f, cookie, _ := skillFix(t)
	js := servewebBody(t, f.do(http.MethodGet, "/static/app.js", cookie, nil))
	for _, want := range []string{`input[form="skills-form"]:checked`, "c.checked = true"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}

func TestSkillEvidenceShowsThreeStates(t *testing.T) {
	repo := testkit.WorktreeRepo(t, "r")
	tk := model.Task{Repo: repo, Branch: "main", BaseBranch: "main"}
	head, err := gitops.BranchHead(t.Context(), tk)
	if err != nil || head == "" {
		t.Fatalf("head %q: %v", head, err)
	}
	at, err := gitops.CommitTime(t.Context(), tk, head)
	if err != nil {
		t.Fatal(err)
	}
	f := servewebWFix(t)
	add := func(k model.EventKind, when time.Time, raw string) {
		t.Helper()
		if aerr := f.st.AppendEvent(context.Background(), model.Event{Kind: k, SessionID: "s1", At: when}, []byte(raw)); aerr != nil {
			t.Fatal(aerr)
		}
	}
	add(model.PreToolUse, at.Add(-time.Hour), `{"tool_name":"Skill","tool_input":{"skill":"code-review"}}`)
	add(model.PreToolUse, at.Add(time.Minute), `{"tool_name":"Skill","tool_input":{"skill":"security-review"}}`)
	c := &webCtx{Ctx: context.Background(), Now: at.Add(time.Hour)}
	got := skillEvidence(c, f.st, tk, model.Review{SessionID: "s1"}, head)
	want := []webSkillEvidence{
		{Name: "code-review", Text: "ran on older commit"},
		{Name: "security-review", Text: "ran 59m ago on " + head[:7]},
		{Name: "simplify", Text: "not run"},
	}
	if len(got) != len(want) {
		t.Fatalf("evidence = %+v", got)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Text != want[i].Text {
			t.Errorf("evidence %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
