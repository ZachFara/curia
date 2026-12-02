package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	body := webGetReady(t, f, cookie, "/prs")
	for _, want := range []string{"Add &lt;b&gt;login", `href="https://github.com/o/api/pull/7"`, "checks: 1 failure", "approved", "Old fix", "Before the PR", "the task", "Title 8 / 72", "17 characters", "2 lines", "passed", r.TaskID} {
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

func TestServewebPRsPendingRowHasApproveAndSendBack(t *testing.T) {
	f := servewebWFix(t)
	r := webReviewSeed(t, f, "x")
	var none error
	webPRsFakeGH(t, &none, &none)
	cookie := f.login(f.device("phone"))
	body := webGetReady(t, f, cookie, "/prs")
	for _, want := range []string{`action="/w/review/approve"`, `action="/w/review/changes"`, `aria-label="Approve ` + r.ID + `"`, `name="back" value="/prs"`, `name="note"`} {
		if !strings.Contains(body, want) {
			t.Errorf("pending row lacks %q: %s", want, body)
		}
	}
	if _, _, err := f.st.CloseReview(context.Background(), r.ID, store.ReviewClose{Status: model.ReviewApproved, How: model.ApprovePR}, serveT0); err != nil {
		t.Fatal(err)
	}
	if body = webGetReady(t, f, cookie, "/prs"); strings.Contains(body, "/w/review/") {
		t.Errorf("closed review still has controls: %s", body)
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
	body := webGetReady(t, f, cookie, "/prs")
	for _, want := range []string{"Add &lt;b&gt;login", "Old fix", "Could not read CI checks from GitHub"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q: %s", want, body)
		}
	}
	checks = nil // the failure is served from the cache until webPRsTTL passes, gh is not waited on again
	if body = webGetReady(t, f, cookie, "/prs"); !strings.Contains(body, "Could not read CI checks") {
		t.Errorf("the failure was not served from the cache: %s", body)
	}
}

func TestServewebPRsListFailureIsPlainAndCached(t *testing.T) {
	f := servewebWFix(t)
	f.addTask(model.TaskReady, "a task")
	var list, checks error = errors.New("signal: terminated"), nil
	webPRsFakeGH(t, &list, &checks)
	cookie := f.login(f.device("phone"))
	body := webGetReady(t, f, cookie, "/prs")
	if !strings.Contains(body, "Could not read pull requests from GitHub") || !strings.Contains(body, "<details>") || !strings.Contains(body, "signal: terminated") {
		t.Errorf("want a plain message with the raw text under details: %s", body)
	}
	list = nil // gh works again, but the failure is served from the cache until webPRsTTL passes
	if body := webGetReady(t, f, cookie, "/prs"); !strings.Contains(body, "Could not read pull requests from GitHub") {
		t.Errorf("the failure was not served from the cache: %s", body)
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
	body := webGetReady(t, f, cookie, "/prs")
	if strings.Count(body, want) != 1 || strings.Contains(body, "no task linked") || !strings.Contains(body, other.TaskID) {
		t.Errorf("prs page cost cells wrong: %s", body)
	}
}

// A stale cache entry is served at once; gh is read again in the background (MIT-570).
func TestWebPRsRepoServesStaleWhileRefreshing(t *testing.T) {
	release := make(chan struct{})
	prev := review.GH
	review.GH = func(context.Context, string, ...string) ([]byte, error) { <-release; return []byte(webPRsJSON), nil }
	t.Cleanup(func() { review.GH = prev; webPRsCache.Clear() })
	webPRsCache.Clear()
	old := time.Now().Add(-time.Hour)
	webPRsCache.Store("/r/api", webPRCached{old, webPRRepo{Repo: "api"}})
	done := make(chan webPRRepo)
	go func() { done <- webPRsRepo(t.Context(), "/r/api", time.Now()) }()
	select {
	case got := <-done:
		if got.Repo != "api" {
			t.Errorf("got %+v, want the stale entry", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stale entry waited for gh")
	}
	close(release)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if v, ok := webPRsCache.Load("/r/api"); ok && webPRsAt(v).After(old) {
			return
		}
	}
	t.Error("the background read never refreshed the cache")
}

// A failed gh read is cached too, so the page shows its note at once instead of waiting on gh again (MIT-570).
func TestWebPRsRepoCachesAFailedRead(t *testing.T) {
	var calls atomic.Int32
	prev := review.GH
	review.GH = func(context.Context, string, ...string) ([]byte, error) {
		calls.Add(1)
		return nil, errors.New("gh is slow")
	}
	t.Cleanup(func() { review.GH = prev; webPRsCache.Clear() })
	webPRsCache.Clear()
	webPRsRepo(t.Context(), "/r/api", time.Now())
	n := calls.Load()
	got := webPRsRepo(t.Context(), "/r/api", time.Now())
	if calls.Load() != n {
		t.Errorf("gh read again at once after a failure: %d calls, want %d", calls.Load(), n)
	}
	if got.Note == "" {
		t.Error("the failure note is lost")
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

// A 73-rune title is long; both screens read "Title 73 / 72, long" and "1,840 characters".
func TestServewebCharCountsMarkLongTitle(t *testing.T) {
	f := servewebWFix(t)
	tk := f.addTask(model.TaskReady, strings.Repeat("é", 73))
	r, _, err := f.st.CompleteTask(t.Context(), model.Review{TaskID: tk.ID, SessionID: "s1", Summary: strings.Repeat("x", 1840), Tests: model.TestsPassed, CreatedAt: serveT0})
	if err != nil {
		t.Fatal(err)
	}
	var list, checks error
	webPRsFakeGH(t, &list, &checks)
	cookie := f.login(f.device("phone"))
	pages := map[string]string{
		"review": f.do(http.MethodGet, "/review/"+r.ID, cookie, nil).body,
		"prs":    webGetReady(t, f, cookie, "/prs"),
	}
	for name, body := range pages {
		for _, want := range []string{"Title 73 / 72, long", "1,840 characters"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s page lacks %q", name, want)
			}
		}
	}
}

// The project filter keeps one repository's rows in all three lists; an unknown project is ignored.
func TestServewebPRsProjectFilterKeepsOneProject(t *testing.T) {
	f := servewebWFix(t)
	webReviewSeed(t, f, "api summary")
	wt, err := f.st.CreateTask(t.Context(), model.Task{Title: "web task", Repo: "/r/web", Status: model.TaskReady, CreatedAt: serveT0})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.CompleteTask(t.Context(), model.Review{TaskID: wt.ID, SessionID: "s1", Summary: "web summary", Tests: model.TestsPassed, CreatedAt: serveT0}); err != nil {
		t.Fatal(err)
	}
	prev := review.GH
	review.GH = func(_ context.Context, repo string, _ ...string) ([]byte, error) {
		if repo == "/r/web" {
			return []byte(`[{"number":9,"title":"Web change","state":"OPEN","mergeable":"MERGEABLE","url":"https://github.com/o/web/pull/9","updatedAt":"2026-11-28T10:00:00Z","statusCheckRollup":[]}]`), nil
		}
		return []byte(webPRsJSON), nil
	}
	t.Cleanup(func() { review.GH = prev; webPRsCache.Clear() })
	webPRsCache.Clear()
	cookie := f.login(f.device("phone"))
	all := webGetReady(t, f, cookie, "/prs")
	for _, want := range []string{`<form class="prs-filter" method="get" action="/prs">`, `<option value="api">api</option>`, `<option value="web">web</option>`, "Web change", "Add &lt;b&gt;login", "web task"} {
		if !strings.Contains(all, want) {
			t.Errorf("unfiltered PRs page lacks %q", want)
		}
	}
	web := webGetReady(t, f, cookie, "/prs?project=web")
	for _, want := range []string{`<option value="web" selected>web</option>`, "Web change", "web task"} {
		if !strings.Contains(web, want) {
			t.Errorf("?project=web lacks %q", want)
		}
	}
	for _, not := range []string{"Add &lt;b&gt;login", "Old fix", "Newer closed", `<option value="api" selected>`} {
		if strings.Contains(web, not) {
			t.Errorf("?project=web still shows %q", not)
		}
	}
	if bogus := webGetReady(t, f, cookie, "/prs?project=nope"); !strings.Contains(bogus, "Add &lt;b&gt;login") || !strings.Contains(bogus, "Web change") {
		t.Error("an unknown project must be ignored and show every row")
	}
}

func webPRsAt(v any) time.Time {
	e, _ := v.(webPRCached)
	return e.at
}

// MIT-645: rows are sorted by number, newest first, and a column empty for every row is hidden.
func TestServewebPRsSortByNumberAndHideEmptyColumns(t *testing.T) {
	const order = `[
 {"number":207,"title":"Lower open","state":"OPEN","mergeable":"MERGEABLE","url":"https://github.com/o/api/pull/207","updatedAt":"2026-11-28T10:00:00Z","statusCheckRollup":[]},
 {"number":214,"title":"Higher open","state":"OPEN","mergeable":"MERGEABLE","url":"https://github.com/o/api/pull/214","updatedAt":"2026-11-27T10:00:00Z","statusCheckRollup":[]},
 {"number":213,"title":"Merged one","state":"MERGED","mergeable":"UNKNOWN","url":"https://github.com/o/api/pull/213","updatedAt":"2026-11-20T10:00:00Z","statusCheckRollup":[]}]`
	f := servewebWFix(t)
	webReviewSeed(t, f, "a repo the page reads")
	prev := review.GH
	review.GH = func(context.Context, string, ...string) ([]byte, error) { return []byte(order), nil }
	t.Cleanup(func() { review.GH = prev; webPRsCache.Clear() })
	webPRsCache.Clear()
	cookie := f.login(f.device("phone"))
	body := webGetReady(t, f, cookie, "/prs")
	if strings.Index(body, "Higher open") > strings.Index(body, "Lower open") {
		t.Errorf("rows are not sorted by number descending: %s", body)
	}
	if strings.Contains(body, "<th>Review</th>") {
		t.Errorf("the Review column is shown though every row is empty")
	}
}
