package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// webDecisionSeed makes a decision with two options, a multi-line question and
// context, answered by option A with reasoning, and one later decision reusing it.
func webDecisionSeed(t *testing.T, f *servewebFix) model.Decision {
	t.Helper()
	ctx := context.Background()
	d, _, err := f.st.CreateDecision(ctx, model.Decision{
		SessionID: "S1", Repo: "/r/api", Question: "Which index?\nline two <script>alert(1)</script>",
		Context: "ctx line one\nctx line two", Options: []model.Option{
			{Key: "A", Label: "B-tree", Tradeoffs: "fast reads"},
			{Key: "B", Label: "Hash", Tradeoffs: "no ranges"},
		},
		Recommendation: "A", Rationale: "reads dominate", Reversibility: model.ReversCheap, Mode: model.ModeBlocking,
		Scope: model.ScopeRepo, CreatedAt: serveT0.Add(-2 * time.Hour), ArgsHash: "first",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.st.AnswerDecision(ctx, d.ID, model.Answer{Key: "A", Reasoning: "reason here", Via: model.AnsweredCLI}, serveT0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	again, _, err := f.st.CreateDecision(ctx, model.Decision{
		SessionID: "S1", Repo: "/r/api", Question: "Same index again?", Options: []model.Option{{Key: "A", Label: "x"}},
		Recommendation: "A", Rationale: "r", Reversibility: model.ReversCheap, Mode: model.ModeBlocking, Scope: model.ScopeRepo,
		CreatedAt: serveT0.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.st.WithdrawDecision(ctx, again.ID, "S1", "already decided", d.ID, serveT0); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestServewebDecisionDetailRenders(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	d := webDecisionSeed(t, f)
	cookie := f.login(f.device("phone"))
	r := f.do(http.MethodGet, "/decisions/"+d.ID, cookie, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET decision = %d %q", r.StatusCode, r.body)
	}
	for _, want := range []string{"Which index?", "line two", "ctx line two", "B-tree", "fast reads", "no ranges", "reads dominate", "reason here", "/session/S1", "/r/api", "reused 1"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("decision page lacks %q", want)
		}
	}
	if !strings.Contains(r.body, "&lt;script&gt;alert(1)") || strings.Contains(r.body, "<script>alert") {
		t.Errorf("decision page does not escape the question: %s", r.body)
	}
	servewebCheckClean(t, "/decisions/"+d.ID, r.body)
	if list := f.do(http.MethodGet, "/decisions", cookie, nil); !strings.Contains(list.body, `href="/decisions/`+d.ID+`"`) {
		t.Errorf("the decisions list does not link to %s", d.ID)
	}
	if b := f.do(http.MethodGet, "/decisions/D-999", cookie, nil).body; !strings.Contains(b, "no such decision") {
		t.Errorf("unknown decision page = %q", b)
	}
	if b := f.do(http.MethodGet, "/decisions/nope", cookie, nil).body; !strings.Contains(b, "not a decision id") {
		t.Errorf("bad decision id page = %q", b)
	}
}
