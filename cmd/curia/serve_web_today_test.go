package main

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

func TestServewebTodayShowsAgentWork(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	servewebSeedSession(t, f, model.Session{ID: "sw", State: model.StateWorking, Repo: "/r/api", Branch: "feat/x", UpdatedAt: serveT0, StartedAt: serveT0})
	servewebSeedSession(t, f, model.Session{ID: "sd", State: model.StateEnded, Repo: "/r/old", Branch: "fix/y", UpdatedAt: serveT0.Add(-time.Hour), StartedAt: serveT0.Add(-2 * time.Hour)})
	servewebSeedSession(t, f, model.Session{ID: "sx", State: model.StateEnded, Repo: "/r/ancient", UpdatedAt: serveT0.Add(-72 * time.Hour), StartedAt: serveT0.Add(-73 * time.Hour)})
	page := servewebGet(t, f, cookie, "/")
	for _, want := range []string{"<h2>Agents now</h2>", "api@feat/x", "<h2>Agents finished since yesterday</h2>", "old@fix/y"} {
		if !strings.Contains(page, want) {
			t.Errorf("today lacks %q", want)
		}
	}
	if strings.Contains(page, "ancient") {
		t.Error("a session that ended three days ago is listed")
	}
}

// MIT-573: a main agent idle while its sub-agents work is working, as the Code view and Overview say.
func TestServewebTodayShowsSubagentWork(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	servewebSeedSession(t, f, model.Session{ID: "si", State: model.StateIdle, SubagentsActive: 1, Repo: "/r/api", Branch: "main", UpdatedAt: serveT0, StartedAt: serveT0})
	page := servewebGet(t, f, cookie, "/")
	if !strings.Contains(page, "api@main") {
		t.Errorf("today does not list the session whose sub-agents work")
	}
}

// MIT-462: Today names the needs-you session that has waited longest.
func TestServewebTodayLongestWait(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	servewebSeedSession(t, f, model.Session{ID: "sn1", State: model.StateWaiting, Repo: "/r/api", Branch: "main", UpdatedAt: serveT0.Add(-5 * time.Minute), StartedAt: serveT0.Add(-time.Hour)})
	servewebSeedSession(t, f, model.Session{ID: "sn2", State: model.StateWaiting, Repo: "/r/web", Branch: "main", UpdatedAt: serveT0.Add(-12 * time.Minute), StartedAt: serveT0.Add(-time.Hour)})
	page := servewebGet(t, f, cookie, "/")
	if !strings.Contains(page, "Longest wait: ") || !strings.Contains(page, "waiting 12m") {
		t.Errorf("today lacks the longest wait (12m): %s", page)
	}
}

func TestServewebTodayAwayCard(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	ctx := context.Background()
	run, err := f.st.StartAway(ctx, store.ModeScope{All: true}, serveT0.Add(-3*time.Hour), serveT0.Add(-time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, won, err := f.st.EndAway(ctx, run.ID, serveT0.Add(-time.Hour)); err != nil || !won {
		t.Fatalf("end away: %v %v", won, err)
	}
	page := servewebGet(t, f, cookie, "/")
	if !strings.Contains(page, "While you were away") || !strings.Contains(page, "What each agent did:") || !strings.Contains(page, "Spend: cost") {
		t.Fatalf("no away card with the curia back text:\n%s", page)
	}
	tok := f.csrfOf(cookie)
	r := f.post("/w/today/dismiss", cookie, tok, url.Values{"id": {"away"}})
	m := webReviewHeldID.FindStringSubmatch(r.body)
	if r.StatusCode != http.StatusOK || m == nil {
		t.Fatalf("dismiss not held: %d %s", r.StatusCode, r.body)
	}
	if !strings.Contains(servewebGet(t, f, cookie, "/"), "While you were away") {
		t.Fatal("card gone before the confirmation")
	}
	f.post("/w/confirm", cookie, tok, url.Values{"id": {m[1]}})
	if strings.Contains(servewebGet(t, f, cookie, "/"), "While you were away") {
		t.Error("card still there after dismissing")
	}
	if _, ok, _ := f.st.UnshownAway(ctx); ok {
		t.Error("the period is still unshown: curia back would print it again")
	}
}

func TestServewebTodayGapCard(t *testing.T) {
	f := servewebWFix(t)
	servewebVisits = map[string]servewebVisit{}
	cookie := f.login(f.device("phone"))
	if strings.Contains(servewebGet(t, f, cookie, "/"), "While you were away") {
		t.Fatal("card on the first visit")
	}
	for d, v := range servewebVisits { // the device last came 9 hours ago
		v.last = serveT0.Add(-9 * time.Hour)
		servewebVisits[d] = v
	}
	page := servewebGet(t, f, cookie, "/")
	if !strings.Contains(page, "While you were away") || !strings.Contains(page, "Spend: cost") || strings.Contains(page, "mode rows") {
		t.Fatalf("no gap card or wrong text:\n%s", page)
	}
	tok := f.csrfOf(cookie)
	r := f.post("/w/today/dismiss", cookie, tok, url.Values{"id": {"gap"}})
	f.post("/w/confirm", cookie, tok, url.Values{"id": {webReviewHeldID.FindStringSubmatch(r.body)[1]}})
	if strings.Contains(servewebGet(t, f, cookie, "/"), "While you were away") {
		t.Error("gap card still there after dismissing")
	}
}

// A session with no Curia task names itself by its repo and window, and its
// title is its last update.
func TestServewebTodayAgentWithoutTask(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	servewebSeedSession(t, f, model.Session{ID: "e1716eb0-04c5-4248-b4ce", State: model.StateWorking, Repo: "/r/api", Branch: "feat/x", TmuxSession: "curia", TmuxWindow: "@3", LastUpdate: "running the parser tests", UpdatedAt: serveT0, StartedAt: serveT0})
	page := servewebGet(t, f, cookie, "/")
	for _, want := range []string{"api@feat/x · @3"} { // no transcript: the title stays empty, never the last tool call (MIT-645)
		if !strings.Contains(page, want) {
			t.Errorf("today lacks %q", want)
		}
	}
	if strings.Contains(page, ">e1716eb0-04c5-4248-b4ce<") {
		t.Error("today shows the raw session id")
	}
}

// MIT-645: an agent with no task is titled by its last prompt, never by its last raw tool call.
func TestServewebTodayAgentTitleIsPrompt(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	tr := filepath.Join(t.TempDir(), "t.jsonl")
	line := `{"type":"user","message":{"role":"user","content":"Fix the login page\nmore detail"},"timestamp":"2026-12-01T10:00:00Z"}` + "\n" +
		`{"type":"user","message":{"role":"user","content":"<task-notification>agent done</task-notification>"},"timestamp":"2026-12-01T10:01:00Z"}` + "\n" +
		`{"type":"user","message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context."},"timestamp":"2026-12-01T10:02:00Z"}` + "\n"
	if err := os.WriteFile(tr, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	servewebSeedSession(t, f, model.Session{ID: "st", State: model.StateWorking, Repo: "/r/api", Branch: "main", LastUpdate: "Bash S=/private/tmp/x", TranscriptPath: tr, UpdatedAt: serveT0, StartedAt: serveT0})
	page := servewebGet(t, f, cookie, "/")
	if !strings.Contains(page, "Fix the login page") {
		t.Error("today does not title the agent by its last prompt")
	}
	if strings.Contains(page, "Bash S=") {
		t.Error("today shows the raw tool call as the agent's title")
	}
}
