package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/store"
)

const webPRsJSON = `[
 {"number":7,"title":"Add <b>login</b>","state":"OPEN","mergeable":"MERGEABLE","url":"https://github.com/o/api/pull/7","reviewDecision":"APPROVED","updatedAt":"2026-11-28T10:00:00Z",
  "statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"FAILURE"}]},
 {"number":5,"title":"Old fix","state":"MERGED","mergeable":"UNKNOWN","url":"https://github.com/o/api/pull/5","updatedAt":"2026-11-20T10:00:00Z","statusCheckRollup":[]},
 {"number":6,"title":"Newer closed","state":"CLOSED","mergeable":"UNKNOWN","url":"javascript:alert(1)","updatedAt":"2026-11-25T10:00:00Z","statusCheckRollup":[]}]`

func TestServewebPRsListsPullRequestsAndPrePR(t *testing.T) {
	f := servewebWFix(t)
	r := webReviewSeed(t, f, "line one\nline two")
	var calls atomic.Int32
	prev := review.GH
	review.GH = func(context.Context, string, ...string) ([]byte, error) { calls.Add(1); return []byte(webPRsJSON), nil }
	t.Cleanup(func() { review.GH = prev; webPRsCache.Clear() })
	webPRsCache.Clear()
	cookie := f.login(f.device("phone"))
	body := f.do(http.MethodGet, "/prs", cookie, nil).body
	for _, want := range []string{"Add &lt;b&gt;login", `href="https://github.com/o/api/pull/7"`, "checks: 1 failure", "approved", "Old fix", "Before the PR", "the task", "8 characters", "17 characters", "2 lines", "passed", r.TaskID} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q: %s", want, body)
		}
	}
	if strings.Contains(body, "javascript:") || strings.Index(body, "Newer closed") > strings.Index(body, "Old fix") {
		t.Errorf("unsafe link or wrong order: %s", body)
	}
	f.do(http.MethodGet, "/prs", cookie, nil)
	if calls.Load() != 2 {
		t.Errorf("gh called %d times for two page loads, want 2 (list, then checks; cached)", calls.Load())
	}
}

// webPRsFakeGH answers the cheap list from webPRsJSON; the checks call (the one that asks for
// statusCheckRollup) gets checks. A nil list error and a nil checks error mean success.
func webPRsFakeGH(t *testing.T, list, checks *error) {
	t.Helper()
	prev := review.GH
	review.GH = func(_ context.Context, _ string, a ...string) ([]byte, error) {
		if strings.Contains(strings.Join(a, " "), "statusCheckRollup") {
			return []byte(webPRsJSON), *checks
		}
		return []byte(webPRsJSON), *list
	}
	t.Cleanup(func() { review.GH = prev; webPRsCache.Clear() })
	webPRsCache.Clear()
}

func TestServewebPRsListSurvivesSlowChecksAndRetries(t *testing.T) {
	f := servewebWFix(t)
	f.addTask(model.TaskReady, "a task")
	var list, checks error = nil, errors.New("signal: terminated")
	webPRsFakeGH(t, &list, &checks)
	cookie := f.login(f.device("phone"))
	body := f.do(http.MethodGet, "/prs", cookie, nil).body
	for _, want := range []string{"Add &lt;b&gt;login", "Old fix", "Could not read CI checks from GitHub"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q: %s", want, body)
		}
	}
	checks = nil // not cached: the next load asks again and gets the checks
	if body = f.do(http.MethodGet, "/prs", cookie, nil).body; !strings.Contains(body, "checks: 1 failure") || strings.Contains(body, "Could not read CI checks") {
		t.Errorf("failure was cached: %s", body)
	}
}

func TestServewebPRsListFailureIsPlainAndNotCached(t *testing.T) {
	f := servewebWFix(t)
	f.addTask(model.TaskReady, "a task")
	var list, checks error = errors.New("signal: terminated"), nil
	webPRsFakeGH(t, &list, &checks)
	cookie := f.login(f.device("phone"))
	body := f.do(http.MethodGet, "/prs", cookie, nil).body
	if !strings.Contains(body, "Could not read pull requests from GitHub") || !strings.Contains(body, "<details>") || !strings.Contains(body, "signal: terminated") {
		t.Errorf("want a plain message with the raw text under details: %s", body)
	}
	list = nil
	if body := f.do(http.MethodGet, "/prs", cookie, nil).body; !strings.Contains(body, "Old fix") {
		t.Errorf("failure was cached: %s", body)
	}
}

func TestServewebPRAndReviewRowsShowCost(t *testing.T) {
	f := servewebWFix(t)
	task, sid := chartsSeed(t, f.st)
	ctx := context.Background()
	r, _, err := f.st.CompleteTask(ctx, model.Review{TaskID: task, SessionID: sid, Summary: "x", Tests: model.TestsPassed, CreatedAt: serveT0})
	if err != nil {
		t.Fatal(err)
	}
	other := webReviewSeed(t, f, "no cost here") // a task with no session
	var list, checks error
	webPRsFakeGH(t, &list, &checks)
	cookie := f.login(f.device("phone"))
	const want = "$12.00 · 10m agent time"
	if body := f.do(http.MethodGet, "/review", cookie, nil).body; !strings.Contains(body, want) || !strings.Contains(body, "$0.00 · 0m agent time") {
		t.Errorf("review list lacks cost: %s", body)
	}
	if _, _, err = f.st.CloseReview(ctx, r.ID, store.ReviewClose{Status: model.ReviewApproved, How: model.ApprovePR, Head: "abc", PRURL: "https://github.com/o/api/pull/7", Via: model.AnsweredSSH}, serveT0); err != nil {
		t.Fatal(err)
	}
	body := f.do(http.MethodGet, "/prs", cookie, nil).body
	if strings.Count(body, want) != 1 || !strings.Contains(body, "no task linked") || !strings.Contains(body, other.TaskID) {
		t.Errorf("prs page cost cells wrong: %s", body)
	}
}

func TestWebPRsPreFlagsALongTitle(t *testing.T) {
	r := model.Review{Summary: "abc"}
	for n, want := range map[int]bool{72: false, 73: true} {
		p := webPRsPre(t.Context(), model.Task{Title: strings.Repeat("é", n)}, r)
		if p.TitleChars != n || p.TitleLong != want || p.Chars != 3 {
			t.Errorf("title of %d: got %+v", n, p)
		}
	}
}
