package main

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
)

// zoomFix seeds a live session s1 in repo /r/api, one ready task, one
// running task and an open ticket (hostile when evil), and logs in.
type zoomFix struct {
	*servewebFix
	cookie, csrf string
	ready, run   model.Task
	ticket       model.Decision
}

func zoomNew(t *testing.T, write bool, title string) *zoomFix {
	t.Helper()
	f := servewebNewFixW(t, true, "http", write)
	z := &zoomFix{servewebFix: f}
	z.ready = f.addTask(model.TaskReady, title)
	z.run = f.addTask(model.TaskBacklog, "other work")
	f.session(z.run.ID)
	err := f.st.UpdateSession(context.Background(), "s1", func(s model.Session, _ bool) model.Session {
		s.Repo, s.Branch, s.Model, s.CostUSD, s.CostKnown, s.ContextUsed, s.ContextMax = "/r/api", "feat/x", "opus", 1.5, true, 50, 200
		return s
	})
	if err != nil {
		t.Fatal(err)
	}
	z.ticket, _, err = f.st.CreateDecision(context.Background(), model.Decision{
		SessionID: "s1", Repo: "/r/api", Question: title, Options: []model.Option{{Key: "A", Label: "Option A"}, {Key: "B", Label: "Option B"}},
		Recommendation: "A", Reversibility: model.ReversCheap, Mode: model.ModeBlocking, Scope: model.ScopeRepo, CreatedAt: serveT0, ArgsHash: "h",
	})
	if err != nil {
		t.Fatal(err)
	}
	z.cookie = f.login(f.device("phone"))
	if write {
		z.csrf = f.csrf(z.cookie)
	}
	return z
}

var heldID = regexp.MustCompile(`name="id" value="([^"]+)"`)

// hold prepares a write and returns the held id, failing unless it is held.
func (z *zoomFix) hold(action string, form url.Values) string {
	z.t.Helper()
	r := z.post("/w/session/"+action, z.cookie, z.csrf, form)
	m := heldID.FindStringSubmatch(r.body)
	if r.StatusCode != http.StatusOK || m == nil || !strings.Contains(r.body, "Nothing has happened yet") {
		z.t.Fatalf("prepare %s = %d, want a held page:\n%s", action, r.StatusCode, r.body)
	}
	return m[1]
}

func (z *zoomFix) confirm(id string) {
	z.t.Helper()
	if r := z.post("/w/confirm", z.cookie, z.csrf, url.Values{"id": {id}}); r.StatusCode != http.StatusSeeOther {
		z.t.Fatalf("confirm = %d, want 303", r.StatusCode)
	}
}

func TestSessionZoomRendersSeededData(t *testing.T) {
	z := zoomNew(t, true, "the ticket")
	r := z.do(http.MethodGet, "/session/s1", z.cookie, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET /session/s1 = %d", r.StatusCode)
	}
	for _, want := range []string{"api@feat/x", "opus", "25%", "the ticket", z.ready.ID, z.run.ID, "READY", "never given to a running agent", `action="/w/session/answer"`, `action="/w/session/assign"`, `action="/w/session/say"`} {
		if !strings.Contains(r.body, want) {
			t.Errorf("page lacks %q:\n%s", want, r.body)
		}
	}
}

func TestSessionZoomUnknownIdIs404(t *testing.T) {
	z := zoomNew(t, false, "x")
	for _, p := range []string{"/session/nope", "/session/s1x"} {
		if r := z.do(http.MethodGet, p, z.cookie, nil); r.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, r.StatusCode)
		}
	}
}

func TestSessionZoomHostileTitleIsEscaped(t *testing.T) {
	z := zoomNew(t, true, `<script>alert(1)</script>`)
	r := z.do(http.MethodGet, "/session/s1", z.cookie, nil)
	if strings.Contains(r.body, "<script>alert") || !strings.Contains(r.body, "&lt;script&gt;") {
		t.Errorf("hostile title not escaped:\n%s", r.body)
	}
}

func TestSessionZoomWritesRefusedWithWritesOff(t *testing.T) {
	z := zoomNew(t, false, "x")
	if b := z.do(http.MethodGet, "/session/s1", z.cookie, nil).body; strings.Contains(b, "<form") {
		t.Error("a form is shown with writes off")
	}
	for _, a := range []string{"answer", "say", "assign"} {
		r := z.do(http.MethodPost, "/w/session/"+a, z.cookie, url.Values{"session": {"s1"}}, func(r *http.Request) { r.Header.Set("Origin", z.origin()) })
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("POST /w/session/%s = %d, want 404", a, r.StatusCode)
		}
	}
}

func TestSessionZoomAnswerIsHeldThenConfirmed(t *testing.T) {
	z := zoomNew(t, true, "the ticket")
	id := z.hold("answer", url.Values{"session": {"s1"}, "decision": {z.ticket.ID}, "key": {"B"}})
	if d, _, _ := z.st.GetDecision(context.Background(), z.ticket.ID); d.Status != model.StatusOpen {
		t.Fatalf("held answer already acted: %s", d.Status)
	}
	z.confirm(id)
	d, _, _ := z.st.GetDecision(context.Background(), z.ticket.ID)
	if d.Status == model.StatusOpen || d.AnswerKey != "B" {
		t.Errorf("after confirm: status %s key %q, want answered B", d.Status, d.AnswerKey)
	}
}

func TestSessionZoomAnswerRefusals(t *testing.T) {
	z := zoomNew(t, true, "x")
	irr, _, err := z.st.CreateDecision(context.Background(), model.Decision{
		SessionID: "s1", Repo: "/r/api", Question: "drop it?", Options: []model.Option{{Key: "A", Label: "yes"}},
		Reversibility: model.ReversIrreversible, Mode: model.ModeBlocking, Scope: model.ScopeRepo, CreatedAt: serveT0, ArgsHash: "i",
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, form := range map[string]url.Values{
		"irreversible":  {"session": {"s1"}, "decision": {irr.ID}, "key": {"A"}},
		"bad key":       {"session": {"s1"}, "decision": {z.ticket.ID}, "key": {"Z"}},
		"other session": {"session": {"s2"}, "decision": {z.ticket.ID}, "key": {"A"}},
	} {
		r := z.post("/w/session/answer", z.cookie, z.csrf, form)
		if r.StatusCode != http.StatusSeeOther || len(heldID.FindStringSubmatch(r.body)) > 0 {
			t.Errorf("%s: %d, want a refusal redirect and nothing held", name, r.StatusCode)
		}
	}
}

func TestSessionZoomSayIsHeldThenConfirmed(t *testing.T) {
	z := zoomNew(t, true, "x")
	id := z.hold("say", url.Values{"session": {"s1"}, "text": {"please rebase"}})
	if n := len(z.messages()); n != 0 {
		t.Fatalf("%d messages before the confirmation, want 0", n)
	}
	z.confirm(id)
	ms := z.messages()
	if len(ms) != 1 || ms[0].TargetSession != "s1" || ms[0].Status == model.MsgHeld {
		t.Errorf("messages after confirm = %+v, want one to s1, released", ms)
	}
}

func TestSessionZoomAssignSpawnsAReadyTaskOfTheRepoOnly(t *testing.T) {
	z := zoomNew(t, true, "x")
	var spawned []string
	prev := webSpawnTask
	webSpawnTask = func(_ context.Context, _ *store.Store, _ tmux.Client, id string) (string, error) {
		spawned = append(spawned, id)
		return id + " launched", nil
	}
	t.Cleanup(func() { webSpawnTask = prev })
	other, err := z.st.CreateTask(context.Background(), model.Task{Title: "elsewhere", Body: "b", Repo: "/r/other", Status: model.TaskReady, CreatedAt: serveT0})
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"not ready": z.run.ID, "other repository": other.ID} {
		r := z.post("/w/session/assign", z.cookie, z.csrf, url.Values{"session": {"s1"}, "task": {id}})
		if r.StatusCode != http.StatusSeeOther {
			t.Errorf("%s: %d, want a refusal redirect", name, r.StatusCode)
		}
	}
	id := z.hold("assign", url.Values{"session": {"s1"}, "task": {z.ready.ID}})
	if len(spawned) != 0 {
		t.Fatal("spawned before the confirmation")
	}
	z.confirm(id)
	if len(spawned) != 1 || spawned[0] != z.ready.ID {
		t.Errorf("spawned %v, want [%s]", spawned, z.ready.ID)
	}
}
