package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func TestServewebBoardPointsBadge(t *testing.T) {
	f := servewebWFix(t)
	pts := 3.0
	if _, err := f.st.CreateTask(context.Background(), model.Task{Title: "sized", Repo: "/r/api", Status: model.TaskBacklog, CreatedAt: serveT0, Points: &pts}); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	if b := servewebGet(t, f, cookie, "/board"); !strings.Contains(b, `class="points">3 pt`) {
		t.Error("kanban card lacks the points badge")
	}
	if b := servewebGet(t, f, cookie, "/board?view=table"); !strings.Contains(b, "sort=points") || !strings.Contains(b, `<td class="n">3</td>`) {
		t.Error("table lacks the points column")
	}
	f.addTask(model.TaskReady, "unsized")
	if b := servewebGet(t, f, cookie, "/board"); strings.Count(b, `class="points"`) != 1 {
		t.Error("a card without points shows a badge")
	}
}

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
	for _, want := range []string{`class="kanban"`, "Ready", "apiwork", "webwork", `href="/board?view=table"`, "cardicon", `action="/task/move"`, `href="/session/`} {
		if !strings.Contains(kan, want) {
			t.Errorf("kanban lacks %q", want)
		}
	}
	if tab := servewebGet(t, f, cookie, "/board?view=table"); strings.Contains(tab, `class="kanban"`) || !strings.Contains(tab, `<table class="board">`) || !strings.Contains(tab, "apiwork") {
		t.Error("?view=table is not the table")
	}
	only := servewebGet(t, f, cookie, "/board?repo=web")
	if strings.Contains(only, "apiwork") || !strings.Contains(only, "webwork") {
		t.Error("?repo=web does not filter")
	}
	if strings.Contains(kan, "blocked by") {
		t.Error("an unblocked task says blocked by")
	}
	if strings.Contains(kan, "$0.00") || strings.Contains(kan, "review:") {
		t.Error("a metadata toggle that is off by default shows")
	}
}

func TestServewebBoardToggleIsHeldAndShownInSettings(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	if b := servewebGet(t, f, cookie, "/settings?cat=web-board"); !strings.Contains(b, "web.board.cost") || !strings.Contains(b, `action="/w/settings/set"`) {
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

// MIT-431: a project dropdown (GET form, no script) and a stable project tag per card when no project is chosen.
func TestServewebBoardProjectDropdownAndTags(t *testing.T) {
	f := servewebWFix(t)
	ctx := context.Background()
	f.addTask(model.TaskReady, "apiwork")
	if _, err := f.st.CreateTask(ctx, model.Task{Title: "webwork", Repo: "/r/web", Status: model.TaskBacklog, CreatedAt: serveT0}); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	all := servewebGet(t, f, cookie, "/board")
	for _, want := range []string{`<form class="board-filter" method="get" action="/board">`, `<select id="board-repo" name="repo" data-submit>`, `<option value="web">web</option>`, `class="ptag proj-`} {
		if !strings.Contains(all, want) {
			t.Errorf("board lacks %q", want)
		}
	}
	if strings.Contains(all, `href="/board?repo=`) {
		t.Error("the board still links one page per repository")
	}
	if strings.Count(all, `class="ptag proj-`) != 2 {
		t.Errorf("want one project tag per card, got %d", strings.Count(all, `class="ptag proj-`))
	}
	one := servewebGet(t, f, cookie, "/board?repo=web&view=table")
	if strings.Contains(one, `class="ptag`) || !strings.Contains(one, `<option value="web" selected>`) || !strings.Contains(one, `name="view" value="table"`) {
		t.Error("a chosen project shows tags, or the dropdown and view do not keep the choice")
	}
}

// MIT-457: a Cairn task shows its Cairn key on the card, with the T-n id small beside it.
func TestServewebBoardCairnKeyOnCard(t *testing.T) {
	f := servewebWFix(t)
	if _, err := f.st.CreateTask(context.Background(), model.Task{Title: "imported", Repo: "/r/api", Status: model.TaskBacklog, CreatedAt: serveT0, Source: model.SourceCairn, SourceRef: "MIT-457"}); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	kan := servewebGet(t, f, cookie, "/board")
	if !strings.Contains(kan, `<b>MIT-457</b> <small class="meta">T-`) {
		t.Error("a Cairn card does not show its Cairn key before the T-n id")
	}
	if strings.Contains(kan, `href="cairn://`) {
		t.Error("a card links to cairn:// although no Cairn URL scheme is registered")
	}
}

// MIT-491: a card with notes lists them, oldest first, under a collapsed "Notes (n)"; a card without has none.
func TestServewebBoardShowsTaskNotes(t *testing.T) {
	f := servewebWFix(t)
	ctx := context.Background()
	noted, err := f.st.CreateTask(ctx, model.Task{Title: "noted", Repo: "/r/api", Status: model.TaskReady, CreatedAt: serveT0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpdateTask(ctx, noted.ID, func(cur model.Task) (model.Task, error) {
		cur.Notes = "2026-11-30T10:00:00Z s1: first note\n2026-11-30T11:30:00Z s2: second note\n"
		return cur, nil
	}); err != nil {
		t.Fatal(err)
	}
	f.addTask(model.TaskReady, "plain")
	cookie := f.login(f.device("phone"))
	b := servewebGet(t, f, cookie, "/board")
	for _, want := range []string{"Notes (2)", "first note", "second note", "2026-11-30 10:00", `data-task="` + noted.ID + `"`} {
		if !strings.Contains(b, want) {
			t.Errorf("board lacks %q", want)
		}
	}
	if strings.Count(b, `<details class="notes"`) != 1 {
		t.Error("a card without notes shows a notes list")
	}
	if strings.Index(b, "first note") > strings.Index(b, "second note") {
		t.Error("notes are not oldest first")
	}
}

// MIT-457: one select and one Move button per card replace the ready and dropped buttons.
func TestServewebBoardMoveSelect(t *testing.T) {
	f := servewebWFix(t)
	f.addTask(model.TaskBacklog, "idea")
	cookie := f.login(f.device("phone"))
	for _, b := range []string{servewebGet(t, f, cookie, "/board"), servewebGet(t, f, cookie, "/board?view=table")} {
		if !strings.Contains(b, `<option value="" selected disabled>Move to…</option><option value="ready">ready</option><option value="dropped">dropped</option></select>`) || !strings.Contains(b, `>Move</button>`) {
			t.Error("a card lacks the move select with its Move button")
		}
		if strings.Contains(b, `<button type="submit" name="to"`) {
			t.Error("the per-target move buttons are still shown")
		}
	}
}
