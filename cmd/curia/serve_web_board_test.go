package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func TestServewebBoardKanbanTableAndRepoFilter(t *testing.T) {
	f := servewebWFix(t)
	ctx := context.Background()
	api := f.addTask(model.TaskReady, "apiwork")
	if _, err := f.st.CreateTask(ctx, model.Task{Title: "webwork", Repo: "/r/web", Status: model.TaskBacklog, CreatedAt: serveT0}); err != nil {
		t.Fatal(err)
	}
	f.session(api.ID)
	cookie := f.login(f.device("phone"))
	kan := servewebGet(t, f, cookie, "/board")
	for _, want := range []string{`class="kanban"`, "READY", "apiwork", "webwork", `href="/board?view=table"`, "cardicon", `action="/task/move"`, `href="/session/`} {
		if !strings.Contains(kan, want) {
			t.Errorf("kanban lacks %q", want)
		}
	}
	if tab := servewebGet(t, f, cookie, "/board?view=table"); strings.Contains(tab, `class="kanban"`) || !strings.Contains(tab, "<table>") || !strings.Contains(tab, "apiwork") {
		t.Error("?view=table is not the table")
	}
	only := servewebGet(t, f, cookie, "/board?repo=web")
	if strings.Contains(only, "apiwork") || !strings.Contains(only, "webwork") {
		t.Error("?repo=web does not filter")
	}
	if strings.Contains(kan, "$0.00") || strings.Contains(kan, "review:") {
		t.Error("a metadata toggle that is off by default shows")
	}
}

func TestServewebBoardToggleIsHeldAndShownInSettings(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	if b := servewebGet(t, f, cookie, "/settings"); !strings.Contains(b, "web.board.cost") || !strings.Contains(b, `action="/w/settings/set"`) {
		t.Error("settings lacks the board toggle form")
	}
	tok := f.csrf(cookie)
	if r := f.post("/w/settings/set", cookie, tok, url.Values{"key": {"web.board.cost"}, "value": {"true"}}); r.StatusCode != http.StatusOK || !strings.Contains(r.body, "web.board.cost") {
		t.Fatalf("prepare = %d %q", r.StatusCode, r.body)
	}
	if r := f.post("/w/settings/set", cookie, tok, url.Values{"key": {"editor"}, "value": {"/bin/evil"}}); r.StatusCode != http.StatusSeeOther {
		t.Errorf("a key outside web.board was held: %d", r.StatusCode)
	}
}
