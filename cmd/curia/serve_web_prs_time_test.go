package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// webPRsTimeFix is a store like the owner's: one repository with 20 pull requests (gh is
// faked, cached), 33k events in the last day over 20 tasks and sessions, 18 recorded phases.
func webPRsTimeFix(t *testing.T) (*servewebFix, string) {
	t.Helper()
	f := servewebWFix(t)
	var none error
	webPRsFakeGH(t, &none, &none)
	ctx := context.Background()
	now := f.clock()
	for i := range 20 {
		tk := f.addTask(model.TaskReady, fmt.Sprintf("task %d", i))
		sid := fmt.Sprintf("s%d", i)
		if err := f.st.UpsertSession(ctx, model.Session{ID: sid, Agent: "claude", Repo: "/r/api", TaskID: tk.ID, State: model.StateWorking, StartedAt: now.Add(-20 * time.Hour), UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		for j := range 1650 {
			kind := model.PreToolUse
			if j%2 == 1 {
				kind = model.PostToolUse
			}
			ev := model.Event{SessionID: sid, Kind: kind, At: now.Add(-time.Duration(1650-j) * 40 * time.Second)}
			if err := f.st.AppendEvent(ctx, ev, []byte(fmt.Sprintf(`{"tool_name":"Bash","tool_input":{"command":"go test"},"tool_use_id":"x%d-%d"}`, i, j))); err != nil {
				t.Fatal(err)
			}
		}
	}
	for n := range 18 {
		if err := f.st.RecordPRPhase(ctx, "/r/api", n+1, "open", now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	return f, f.login(f.device("phone"))
}

// MIT-570: after one load the page is served from caches, well under 200 ms on this store
// (the 24 hour cost read alone took about 220 ms before it was cached).
func TestServewebPRsPageUnder200msOnOwnerSizedStore(t *testing.T) {
	f, cookie := webPRsTimeFix(t)
	f.do(http.MethodGet, "/prs", cookie, nil) // the first load fills the caches
	start := time.Now()
	body := f.do(http.MethodGet, "/prs", cookie, nil).body
	if d := time.Since(start); d > 200*time.Millisecond || body == "" {
		t.Errorf("second /prs load took %v (body %d bytes), want under 200ms", d, len(body))
	}
}
