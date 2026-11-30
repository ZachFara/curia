package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/tmux"
)

// noClient is the tmux client of a machine with no attached client: switching fails.
type noClient struct{ tmux.Client }

func (noClient) SwitchTo(context.Context, string) error { return errNoClient }

var errNoClient = errors.New("no current client")

// jumpHold posts a Jump for session s1 and returns the held id.
func jumpHold(t *testing.T, z *zoomFix, session string) string {
	t.Helper()
	r := z.post("/w/jump/switch", z.cookie, z.csrf, url.Values{"session": {session}})
	m := heldID.FindStringSubmatch(r.body)
	if r.StatusCode != http.StatusOK || m == nil || !strings.Contains(r.body, "Nothing has happened yet") {
		t.Fatalf("prepare jump = %d, want a held page:\n%s", r.StatusCode, r.body)
	}
	return m[1]
}

func TestJumpIsHeldThenSwitchesTheClient(t *testing.T) {
	z := zoomNew(t, true, "x")
	id := jumpHold(t, z, "s1")
	if n := countCalls(z.tm.Calls, "SwitchTo"); n != 0 {
		t.Fatalf("SwitchTo before confirm = %d, want 0", n)
	}
	z.confirm(id)
	if n := countCalls(z.tm.Calls, "SwitchTo %1"); n != 1 {
		t.Errorf("calls = %q, want one SwitchTo %%1", z.tm.Calls)
	}
}

func TestJumpWithNoAttachedClientSaysSo(t *testing.T) {
	z := zoomNew(t, true, "x")
	z.web.Tmux = noClient{z.tm}
	z.confirm(jumpHold(t, z, "s1"))
	r := z.do(http.MethodGet, "/sessions", z.cookie, nil)
	if !strings.Contains(r.body, "No tmux client is attached, so nothing was switched.") {
		t.Errorf("page lacks the no-client sentence:\n%s", r.body)
	}
}

func TestJumpRefusesWhatHasNoLiveWindow(t *testing.T) {
	z := zoomNew(t, true, "x")
	z.tm.Panes = nil // the session's pane is gone
	r := z.post("/w/jump/switch", z.cookie, z.csrf, url.Values{"session": {"s1"}})
	if r.StatusCode != http.StatusSeeOther {
		t.Fatalf("a gone pane = %d, want the 303 back with a refusal", r.StatusCode)
	}
	if page := z.do(http.MethodGet, "/sessions", z.cookie, nil); !strings.Contains(page.body, "not held: session s1 has no live window") {
		t.Errorf("page lacks the refusal:\n%s", page.body)
	}
}

func TestJumpButtonIsOnTheSessionsPageWithWriteOn(t *testing.T) {
	z := zoomNew(t, true, "x")
	if r := z.do(http.MethodGet, "/sessions", z.cookie, nil); !strings.Contains(r.body, `action="/w/jump/switch"`) {
		t.Errorf("sessions page lacks the Jump form:\n%s", r.body)
	}
	if r := z.do(http.MethodGet, "/jump/s1", z.cookie, nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("GET /jump/s1 = %d, want 404 (the screen has no page)", r.StatusCode)
	}
}

func countCalls(calls []string, prefix string) int {
	n := 0
	for _, c := range calls {
		if c == prefix || strings.HasPrefix(c, prefix+" ") {
			n++
		}
	}
	return n
}
