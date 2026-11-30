package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZachFara/curia/internal/review"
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
	for _, want := range []string{"Add &lt;b&gt;login", `href="https://github.com/o/api/pull/7"`, "checks: 1 failure", "approved", "Old fix", "Before the PR", "the task", "17 characters", "2 lines", "passed", r.TaskID} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q: %s", want, body)
		}
	}
	if strings.Contains(body, "javascript:") || strings.Index(body, "Newer closed") > strings.Index(body, "Old fix") {
		t.Errorf("unsafe link or wrong order: %s", body)
	}
	f.do(http.MethodGet, "/prs", cookie, nil)
	if calls.Load() != 1 {
		t.Errorf("gh called %d times for two page loads, want 1 (cached)", calls.Load())
	}
}
