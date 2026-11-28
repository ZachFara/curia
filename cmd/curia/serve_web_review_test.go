package main

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

var webReviewHeldID = regexp.MustCompile(`name="id" value="([^"]+)"`)

// webReviewSeed makes a task with a pending review whose summary is s.
func webReviewSeed(t *testing.T, f *servewebFix, s string) model.Review {
	t.Helper()
	tk := f.addTask(model.TaskReady, "the task")
	r, _, err := f.st.CompleteTask(context.Background(), model.Review{TaskID: tk.ID, SessionID: "s1", Summary: s, Tests: model.TestsPassed, CreatedAt: serveT0})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestServewebReviewListAndOneRender(t *testing.T) {
	f := servewebWFix(t)
	r := webReviewSeed(t, f, `<script>alert(1)</script> done`)
	if _, _, err := f.st.CreateDecision(context.Background(), model.Decision{TaskID: r.TaskID, Question: "q?", Reversibility: model.ReversCheap, Scope: model.ScopeTask, Mode: model.ModeAssume, Assumption: "assume A", Status: model.StatusOpen, CreatedAt: serveT0}); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	list := f.do(http.MethodGet, "/review", cookie, nil)
	if list.StatusCode != http.StatusOK || !strings.Contains(list.body, `href="/review/`+r.ID+`"`) || strings.Contains(list.body, "<script>alert") {
		t.Errorf("list = %d %q", list.StatusCode, list.body)
	}
	one := f.do(http.MethodGet, "/review/"+r.ID, cookie, nil)
	for _, want := range []string{"the task", "&lt;script&gt;alert(1)", "assume A", "Diff stat", "Approve (open a pull request)", "no branch"} {
		if !strings.Contains(one.body, want) {
			t.Errorf("review page lacks %q: %s", want, one.body)
		}
	}
	if strings.Contains(one.body, "<script>alert") || strings.Contains(one.body, ">Merge") {
		t.Errorf("review page has unescaped text or a merge button: %s", one.body)
	}
	if r := f.do(http.MethodGet, "/review/R-999", cookie, nil); !strings.Contains(r.body, "no such review") {
		t.Errorf("unknown review = %d %q", r.StatusCode, r.body)
	}
}

func TestServewebReviewCITimeoutSaysChecking(t *testing.T) {
	f := servewebWFix(t)
	r := webReviewSeed(t, f, "x")
	_, err := f.st.UpdateTask(context.Background(), r.TaskID, func(tk model.Task) (model.Task, error) { tk.Branch = "feat/x"; return tk, nil })
	if err != nil {
		t.Fatal(err)
	}
	old := webReviewCITimeout
	webReviewCITimeout = time.Nanosecond
	t.Cleanup(func() { webReviewCITimeout = old })
	cookie := f.login(f.device("phone"))
	if b := f.do(http.MethodGet, "/review/"+r.ID, cookie, nil).body; !strings.Contains(b, "checking…") {
		t.Errorf("page = %s, want checking…", b)
	}
}

func TestServewebReviewWritesAreHeldThenConfirmed(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrfOf(cookie)
	hold := func(action string, form url.Values) string {
		r := f.post("/w/review/"+action, cookie, tok, form)
		m := webReviewHeldID.FindStringSubmatch(r.body)
		if r.StatusCode != http.StatusOK || m == nil {
			t.Fatalf("%s prepare = %d %q, want a held action", action, r.StatusCode, r.body)
		}
		return m[1]
	}
	a, b := webReviewSeed(t, f, "one"), webReviewSeed(t, f, "two")
	status := func(id string) model.ReviewStatus {
		got, _, _ := f.st.GetReview(context.Background(), id)
		return got.Status
	}
	// request changes: held, nothing closed until confirmed
	id := hold("changes", url.Values{"id": {a.ID}, "note": {"fix the tests"}})
	if status(a.ID) != model.ReviewPending {
		t.Fatal("review closed before the confirmation")
	}
	f.post("/w/confirm", cookie, tok, url.Values{"id": {id}})
	if got, _, _ := f.st.GetReview(context.Background(), a.ID); got.Status != model.ReviewChanges || got.Notes != "fix the tests" {
		t.Errorf("after confirm: %s %q", got.Status, got.Notes)
	}
	// drop
	id = hold("drop", url.Values{"id": {b.ID}})
	if status(b.ID) != model.ReviewPending {
		t.Fatal("dropped before the confirmation")
	}
	f.post("/w/confirm", cookie, tok, url.Values{"id": {id}})
	if status(b.ID) != model.ReviewDropped {
		t.Errorf("after confirm: %s", status(b.ID))
	}
	// approve: held; the confirmed run opens a PR through the review package, which refuses here (no branch), leaving it pending
	c := webReviewSeed(t, f, "three")
	if r := f.post("/w/review/approve", cookie, tok, url.Values{"id": {c.ID}}); !strings.Contains(f.do(http.MethodGet, "/review", cookie, nil).body+r.body, "not held") {
		t.Error("approve without a head was held")
	}
	id = hold("approve", url.Values{"id": {c.ID}, "head": {"0123456789abcdef"}})
	f.post("/w/confirm", cookie, tok, url.Values{"id": {id}})
	if status(c.ID) != model.ReviewPending {
		t.Errorf("approve with no branch closed the review: %s", status(c.ID))
	}
	// an empty note is not held
	if r := f.post("/w/review/changes", cookie, tok, url.Values{"id": {c.ID}, "note": {" "}}); webReviewHeldID.MatchString(r.body) {
		t.Error("empty note was held")
	}
}

func TestServewebReviewWritesRefusedWithWritesOff(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	r := webReviewSeed(t, f, "x")
	cookie := f.login(f.device("phone"))
	if b := f.do(http.MethodGet, "/review/"+r.ID, cookie, nil).body; strings.Contains(b, "/w/review/") {
		t.Errorf("forms shown with writes off: %s", b)
	}
	for _, a := range []string{"approve", "changes", "drop", "confirm"} {
		if got := f.do(http.MethodPost, "/w/review/"+a, cookie, url.Values{"id": {r.ID}}, func(q *http.Request) { q.Header.Set("Origin", f.origin()) }); got.StatusCode != http.StatusNotFound {
			t.Errorf("POST /w/review/%s = %d, want 404", a, got.StatusCode)
		}
	}
	if got, _, _ := f.st.GetReview(context.Background(), r.ID); got.Status != model.ReviewPending {
		t.Errorf("status = %s", got.Status)
	}
}
