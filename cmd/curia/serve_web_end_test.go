package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

// endAdd stores a session; a non-empty pane also becomes a live tmux pane.
func endAdd(t *testing.T, z *zoomFix, id string, state model.State, pane string, app bool) {
	t.Helper()
	ctx := context.Background()
	s := readSession(id, state, pane)
	s.UpdatedAt, s.StartedAt, s.Cwd = z.clock(), z.clock().Add(-time.Hour), "/r/"+id
	if err := z.st.UpsertSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if app {
		if err := z.st.SetSessionKind(ctx, id, model.SessionKindApp); err != nil {
			t.Fatal(err)
		}
	}
	if pane != "" {
		z.tm.Panes = append(z.tm.Panes, tmux.Pane{ID: pane, Session: "work", WindowID: "@" + pane[1:], ServerStart: z.clock().Add(-time.Hour)})
	}
}

func endState(t *testing.T, z *zoomFix, id string) model.Session {
	t.Helper()
	s, _, err := z.st.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (z *zoomFix) holdEnd(form url.Values) string {
	z.t.Helper()
	r := z.post("/w/endsession/end", z.cookie, z.csrf, form)
	m := heldID.FindStringSubmatch(r.body)
	if m == nil {
		z.t.Fatalf("end not held = %d:\n%s", r.StatusCode, r.body)
	}
	return m[1]
}

func TestEndSessionByKind(t *testing.T) {
	z := zoomNew(t, true, "x")
	endAdd(t, z, "app1", model.StateIdle, "", true)
	endAdd(t, z, "out1", model.StateIdle, "", false)
	for _, id := range []string{"s1", "app1", "out1"} {
		z.confirm(z.holdEnd(url.Values{"session": {id}}))
		if s := endState(t, z, id); s.State != model.StateEnded || s.EndReason != endReason {
			t.Errorf("%s = %s %q, want ended by owner", id, s.State, s.EndReason)
		}
	}
	if countCalls(z.tm.Calls, "RespawnPane") != 1 || countCalls(z.tm.Calls, "RespawnPane %1") != 1 || countCalls(z.tm.Calls, "KillPane") != 0 {
		t.Errorf("tmux calls = %q, want one RespawnPane %%1 and no KillPane", z.tm.Calls)
	}
}

func TestEndPreviewSaysWhatHappens(t *testing.T) {
	z := zoomNew(t, true, "x")
	endAdd(t, z, "out1", model.StateIdle, "", false)
	if r := z.post("/w/endsession/end", z.cookie, z.csrf, url.Values{"session": {"s1"}}); !strings.Contains(r.body, "The pane stays") {
		t.Errorf("terminal preview:\n%s", r.body)
	}
	if r := z.post("/w/endsession/end", z.cookie, z.csrf, url.Values{"session": {"out1"}}); !strings.Contains(r.body, "Curia cannot stop it") {
		t.Errorf("outside preview:\n%s", r.body)
	}
	if page := z.do(http.MethodGet, "/sessions", z.cookie, nil); !strings.Contains(page.body, ">End session</button>") {
		t.Errorf("sessions page lacks the End buttons:\n%s", page.body)
	}
}

func TestEndWorkingNeedsForce(t *testing.T) {
	z := zoomNew(t, true, "x")
	endAdd(t, z, "w1", model.StateWorking, "%2", false)
	r := z.post("/w/endsession/end", z.cookie, z.csrf, url.Values{"session": {"w1"}})
	if !strings.Contains(r.body, "End anyway") {
		t.Fatalf("a working session's confirm lacks End anyway:\n%s", r.body)
	}
	z.confirm(heldID.FindStringSubmatch(r.body)[1]) // plain confirm: refused
	if s := endState(t, z, "w1"); s.State != model.StateWorking || countCalls(z.tm.Calls, "RespawnPane") != 0 {
		t.Fatalf("a working session was ended without force: %s %q", s.State, z.tm.Calls)
	}
	id := z.holdEnd(url.Values{"session": {"w1"}})
	z.post("/w/confirm", z.cookie, z.csrf, url.Values{"id": {id}, "force": {"1"}})
	if s := endState(t, z, "w1"); s.State != model.StateEnded || countCalls(z.tm.Calls, "RespawnPane %2") != 1 {
		t.Errorf("End anyway: %s %q", s.State, z.tm.Calls)
	}
}

func TestEndTickedEndsEachRow(t *testing.T) {
	z := zoomNew(t, true, "x")
	endAdd(t, z, "app1", model.StateIdle, "", true)
	endAdd(t, z, "out1", model.StateWaiting, "", false)
	z.confirm(z.holdEnd(url.Values{"session": {"s1", "app1", "out1"}}))
	for _, id := range []string{"s1", "app1", "out1"} {
		if s := endState(t, z, id); s.State != model.StateEnded {
			t.Errorf("%s = %s, want ended", id, s.State)
		}
	}
}
