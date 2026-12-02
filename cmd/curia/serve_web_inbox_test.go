package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

func TestServewebInboxListsEveryKind(t *testing.T) {
	f := servewebWFix(t)
	ctx := context.Background()
	servewebSeedSession(t, f, model.Session{ID: "s1", Repo: "/r/api", State: model.StateWorking, SeenAt: serveT0, StartedAt: serveT0, UpdatedAt: serveT0})
	if _, err := f.st.AddAppPermission(ctx, store.AppPermission{SessionID: "s1", ToolName: "Bash", Input: `{"command":"make all"}`}, serveT0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	blocking := pushTicket(t, f.st, "Pick the blocking thing?", model.ReversCheap, 2)
	if _, _, err := f.st.CreateDecision(ctx, model.Decision{Question: "Assumed thing?", Reversibility: model.ReversCheap, Scope: model.ScopeTask, Mode: model.ModeAssume, Assumption: "A", CreatedAt: serveT0}); err != nil {
		t.Fatal(err)
	}
	r := webReviewSeed(t, f, "the review summary")
	if _, err := f.st.CreateMessage(ctx, model.Message{Text: "stuck words", Kind: model.KindInstruction, Sender: model.SenderUser, RoutedBy: model.RoutedManual, TargetSession: "s1", Status: model.MsgQueued, CreatedAt: serveT0.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	webPRsCache.Store("/r/api", webPRCached{time.Now(), webPRRepo{Repo: "api", Open: []webPR{{Number: 7, Title: "Failing PR", Phase: "checks failed", URL: "https://example.com/7"}}}})
	t.Cleanup(webPRsCache.Clear)

	cookie := f.login(f.device("phone"))
	page := f.do(http.MethodGet, "/inbox", cookie, nil).body
	last := -1
	for _, w := range []string{`data-kind="permission"`, `data-kind="decision"`, `data-kind="review"`, `data-kind="message"`, `data-kind="pr"`} { // most urgent first
		i := strings.Index(page, w)
		if i < 0 || i < last {
			t.Fatalf("%s missing or out of order in %s", w, page)
		}
		last = i
	}
	for _, w := range []string{"Pick the blocking thing?", "Assumed thing?", "Failing PR", "stuck words", "make all", "/review/" + r.ID, blocking.ID} {
		if !strings.Contains(page, w) {
			t.Errorf("inbox lacks %q", w)
		}
	}
	if n := strings.Count(page, `<li class="ib"`); n != 6 {
		t.Errorf("%d rows, want 6 (permission, 2 decisions, review, message, PR)", n)
	}
	if !strings.Contains(f.do(http.MethodGet, "/sessions", cookie, nil).body, `data-badge="/inbox">6<`) {
		t.Error("the Inbox badge does not show the 6 rows")
	}
}

func TestServewebInboxEmpty(t *testing.T) {
	f := servewebWFix(t)
	body := f.do(http.MethodGet, "/inbox", f.login(f.device("phone")), nil).body
	if !strings.Contains(body, "Nothing is waiting on you.") {
		t.Errorf("empty state missing: %s", body)
	}
}
