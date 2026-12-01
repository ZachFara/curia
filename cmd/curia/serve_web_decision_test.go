package main

import (
	"context"
	"net/http"
	"net/url"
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

func TestServewebDecisionLongAnswerAndPathShown(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	ctx := context.Background()
	repo := "/home/u/repo/.claude/worktrees/agent-x"
	d, _, err := f.st.CreateDecision(ctx, model.Decision{
		SessionID: "S1", Repo: repo, Question: "Which index?", Options: []model.Option{{Key: "A", Label: "B-tree"}},
		Recommendation: "A", Reversibility: model.ReversCheap, Mode: model.ModeBlocking, Scope: model.ScopeRepo,
		CreatedAt: serveT0.Add(-2 * time.Hour), ArgsHash: "long",
	})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("the full answer text ", 12) + "END"
	if _, err = f.st.AnswerDecision(ctx, d.ID, model.Answer{Text: long, Via: model.AnsweredCLI}, serveT0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	body := f.do(http.MethodGet, "/decisions/"+d.ID, f.login(f.device("phone")), nil).body
	if !strings.Contains(body, "END") {
		t.Errorf("decision page cuts the answer short: %s", body)
	}
	if !strings.Contains(body, `title="`+repo+`"`) {
		t.Errorf("decision page lacks the full project path as a hover title")
	}
}

func TestServewebMiddle(t *testing.T) {
	if got := servewebMiddle("abcdefghij", 3); got != "abc…hij" {
		t.Errorf("servewebMiddle = %q, want abc…hij", got)
	}
	if got := servewebMiddle("abcdef", 3); got != "abcdef" {
		t.Errorf("servewebMiddle shortened a short value: %q", got)
	}
}

func TestServewebDecisionDetailRenders(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	d := webDecisionSeed(t, f)
	cookie := f.login(f.device("phone"))
	r := f.do(http.MethodGet, "/decisions/"+d.ID, cookie, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET decision = %d %q", r.StatusCode, r.body)
	}
	for _, want := range []string{"Which index?", "line two", "ctx line two", "B-tree", "fast reads", "no ranges", "reads dominate", "reason here", "/code/S1\"", "/r/api", "reused 1"} {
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

// webRelatedSeed makes an answered decision and an open one about the same
// thing (three shared words, Jaccard well under the strong bar).
func webRelatedSeed(t *testing.T, f *servewebFix, openKeyLabel string) (past, open model.Decision) {
	t.Helper()
	ctx := context.Background()
	past, _, err := f.st.CreateDecision(ctx, model.Decision{
		SessionID: "S1", Repo: "/r/api", Question: "Should the pre-commit hook run the full test suite?",
		Options:        []model.Option{{Key: "A", Label: "Yes"}, {Key: "B", Label: "Static checks only"}},
		Recommendation: "A", Rationale: "r", Reversibility: model.ReversCheap, Mode: model.ModeBlocking, Scope: model.ScopeRepo,
		CreatedAt: serveT0.Add(-3 * time.Hour), ArgsHash: "past",
	})
	if err != nil {
		t.Fatal(err)
	}
	if past, err = f.st.AnswerDecision(ctx, past.ID, model.Answer{Key: "B", Via: model.AnsweredCLI}, serveT0.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	open, _, err = f.st.CreateDecision(ctx, model.Decision{
		SessionID: "S2", Repo: "/r/api", Question: "Commits are slow: drop tests from the pre-commit hook entirely, or run the full suite?",
		Options:        []model.Option{{Key: "B", Label: openKeyLabel}, {Key: "C", Label: "Other"}},
		Recommendation: "C", Rationale: "r", Reversibility: model.ReversCheap, Mode: model.ModeBlocking, Scope: model.ScopeRepo,
		CreatedAt: serveT0.Add(-time.Minute), ArgsHash: "open",
	})
	if err != nil {
		t.Fatal(err)
	}
	return past, open
}

func TestServewebDecisionRelatedAnswerSameWay(t *testing.T) {
	f := servewebWFix(t)
	past, open := webRelatedSeed(t, f, "Static checks only")
	cookie := f.login(f.device("phone"))
	tok := f.csrfOf(cookie)
	body := f.do(http.MethodGet, "/decisions/"+open.ID, cookie, nil).body
	for _, want := range []string{"Related past decisions", `href="/decisions/` + past.ID + `"`, "B: Static checks only", `action="/w/decision/same"`} {
		if !strings.Contains(body, want) {
			t.Errorf("open decision page lacks %q", want)
		}
	}
	// an answered decision never offers to be answered
	if b := f.do(http.MethodGet, "/decisions/"+past.ID, cookie, nil).body; strings.Contains(b, "/w/decision/same") {
		t.Errorf("answered decision offers to answer: %s", b)
	}
	r := f.post("/w/decision/same", cookie, tok, url.Values{"id": {open.ID}, "from": {past.ID}})
	m := webReviewHeldID.FindStringSubmatch(r.body)
	if m == nil {
		t.Fatalf("not held: %d %q", r.StatusCode, r.body)
	}
	if got, _, _ := f.st.GetDecision(context.Background(), open.ID); got.Status != model.StatusOpen {
		t.Fatal("answered before the confirmation")
	}
	f.post("/w/confirm", cookie, tok, url.Values{"id": {m[1]}})
	got, _, _ := f.st.GetDecision(context.Background(), open.ID)
	if got.Status != model.StatusAnswered || got.AnswerKey != "B" || got.AnsweredVia != model.AnsweredSSH {
		t.Errorf("after confirm: %s key %q via %q", got.Status, got.AnswerKey, got.AnsweredVia)
	}
	// a second try on the answered ticket is not held
	if r := f.post("/w/decision/same", cookie, tok, url.Values{"id": {open.ID}, "from": {past.ID}}); webReviewHeldID.MatchString(r.body) {
		t.Error("an answered decision was held again")
	}
}

// A key that means something else on the open ticket is answered as the past
// answer's words, not as the key.
func TestServewebDecisionRelatedKeyWithOtherLabelIsText(t *testing.T) {
	f := servewebWFix(t)
	past, open := webRelatedSeed(t, f, "Something else")
	cookie := f.login(f.device("phone"))
	tok := f.csrfOf(cookie)
	r := f.post("/w/decision/same", cookie, tok, url.Values{"id": {open.ID}, "from": {past.ID}})
	m := webReviewHeldID.FindStringSubmatch(r.body)
	if m == nil {
		t.Fatalf("not held: %q", r.body)
	}
	f.post("/w/confirm", cookie, tok, url.Values{"id": {m[1]}})
	got, _, _ := f.st.GetDecision(context.Background(), open.ID)
	if got.AnswerKey != "" || got.Answer != "B: Static checks only" {
		t.Errorf("answer = key %q text %q", got.AnswerKey, got.Answer)
	}
}

func TestServewebDecisionAnswerForm(t *testing.T) {
	f := servewebWFix(t)
	_, open := webRelatedSeed(t, f, "Static checks only") // recommends C
	cookie := f.login(f.device("phone"))
	body := f.do(http.MethodGet, "/decisions/"+open.ID, cookie, nil).body
	for _, want := range []string{`action="/w/decision/answer"`, `<input type="radio" name="key" value="B">`, `<input type="radio" name="key" value="C" checked>`, "Your answer", "Answer in your own words", `name="why"`} {
		if !strings.Contains(body, want) {
			t.Errorf("open decision page lacks %q", want)
		}
	}
	if list := f.do(http.MethodGet, "/decisions", cookie, nil).body; !strings.Contains(list, "Waiting on you") || !strings.Contains(list, "agent waiting") {
		t.Errorf("decisions list lacks the waiting panel: %s", list)
	}
	list := f.do(http.MethodGet, "/decisions", cookie, nil).body
	_, all, _ := strings.Cut(list, "<h2>Decisions</h2>")
	if strings.Contains(all, "<th>Answer</th>") || strings.Index(all, `data-s="open"`) > strings.Index(all, `data-s="answered"`) {
		t.Errorf("decisions list has an Answer column or lists open after answered: %s", all)
	}
	off := servewebNewFix(t, true, "http")
	_, o := webRelatedSeed(t, off, "Static checks only")
	if b := off.do(http.MethodGet, "/decisions/"+o.ID, off.login(off.device("phone")), nil).body; strings.Contains(b, "<form") {
		t.Error("a form with writes off")
	}
}

func TestServewebDecisionAnswerHeldWrite(t *testing.T) {
	for _, tc := range []struct {
		name, key, text, conf string
		form                  url.Values
	}{
		{"key", "B", "", "with B: Static checks only", url.Values{"key": {"B"}, "why": {"cheap"}}},
		{"text wins", "", "neither, ask later", "your words", url.Values{"key": {"B"}, "text": {"neither, ask later"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := servewebWFix(t)
			_, open := webRelatedSeed(t, f, "Static checks only")
			cookie := f.login(f.device("phone"))
			tok := f.csrfOf(cookie)
			tc.form.Set("id", open.ID)
			r := f.post("/w/decision/answer", cookie, tok, tc.form)
			m := webReviewHeldID.FindStringSubmatch(r.body)
			if m == nil || !strings.Contains(r.body, tc.conf) {
				t.Fatalf("not held with %q: %d %q", tc.conf, r.StatusCode, r.body)
			}
			if got, _, _ := f.st.GetDecision(context.Background(), open.ID); got.Status != model.StatusOpen {
				t.Fatal("answered before the confirmation")
			}
			f.post("/w/confirm", cookie, tok, url.Values{"id": {m[1]}})
			got, _, _ := f.st.GetDecision(context.Background(), open.ID)
			if got.Status != model.StatusAnswered || got.AnswerKey != tc.key || got.AnsweredVia != model.AnsweredSSH || (tc.text != "" && got.Answer != tc.text) {
				t.Errorf("after confirm: %s key %q answer %q via %q", got.Status, got.AnswerKey, got.Answer, got.AnsweredVia)
			}
			if r := f.post("/w/decision/answer", cookie, tok, tc.form); webReviewHeldID.MatchString(r.body) {
				t.Error("an answered decision was held again")
			}
		})
	}
	f := servewebWFix(t)
	_, open := webRelatedSeed(t, f, "x")
	cookie := f.login(f.device("phone"))
	if r := f.post("/w/decision/answer", cookie, f.csrfOf(cookie), url.Values{"id": {open.ID}, "key": {"Z"}}); webReviewHeldID.MatchString(r.body) {
		t.Error("an unknown option was held")
	}
}
