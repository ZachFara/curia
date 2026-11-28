package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// acSession is an idle session whose transcript ends in an API error with
// the given code at errAt ("" code: an ordinary turn).
func acSession(t *testing.T, id, pane, code string, errAt time.Time) model.Session {
	t.Helper()
	line := `{"type":"assistant","timestamp":"` + errAt.UTC().Format(time.RFC3339) + `","message":{"content":[{"type":"text","text":"ok"}]}}`
	if code != "" {
		line = `{"type":"assistant","timestamp":"` + errAt.UTC().Format(time.RFC3339) + `","isApiErrorMessage":true,"error":"` + code + `","message":{"content":[{"type":"text","text":"API Error"}]}}`
	}
	p := filepath.Join(t.TempDir(), id+".jsonl")
	if err := os.WriteFile(p, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readSession(id, model.StateIdle, pane)
	s.TranscriptPath = p
	return s
}

func TestAutoContinue(t *testing.T) {
	old, fresh := schedNow.Add(-2*time.Minute), schedNow.Add(-30*time.Second)
	e, _, fake := schedFixture(t,
		acSession(t, "due", "%1", "server_error", old),
		acSession(t, "fresh", "%2", "server_error", fresh),        // inside the backoff
		acSession(t, "quota", "%3", "authentication_failed", old), // not retryable
		acSession(t, "fine", "%4", "", old),                       // no error
	)
	ctx := context.Background()
	if err := e.autoContinue(ctx); err != nil || len(schedMessages(t, e.st)) != 0 {
		t.Fatalf("disabled: err=%v messages=%d, want none", err, len(schedMessages(t, e.st)))
	}
	e.cfg.AgentRetry.Enabled = true
	for range 2 { // the second tick must not retry the same error
		if err := e.autoContinue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	ms := schedMessages(t, e.st)
	if len(ms) != 1 || ms[0].TargetSession != "due" || ms[0].Status != model.MsgDelivered {
		t.Fatalf("messages = %+v, want one delivered to due", ms)
	}
	if typed := sendTyped(fake); len(typed) == 0 {
		t.Error("nothing was typed")
	}
}

func TestAutoContinueStopsAfterMax(t *testing.T) {
	e, _, _ := schedFixture(t, acSession(t, "a", "%1", "rate_limit", schedNow.Add(-2*time.Minute)))
	e.cfg.AgentRetry.Enabled, e.cfg.AgentRetry.MaxPerSession = true, 2
	s, _, err := e.st.GetSession(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	now := schedNow
	for range 4 { // each round the agent fails again, a minute and more after the last retry
		e.now = func() time.Time { return now }
		s.TranscriptPath = acSession(t, "a", "%1", "rate_limit", now.Add(-2*time.Minute)).TranscriptPath
		if err = e.st.UpsertSession(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		if err = e.autoContinue(context.Background()); err != nil {
			t.Fatal(err)
		}
		now = now.Add(5 * time.Minute)
	}
	if n := len(schedMessages(t, e.st)); n != 2 {
		t.Errorf("retries = %d, want the max of 2", n)
	}
}
