package main

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/usage"
)

func TestViewKinds(t *testing.T) {
	for class, want := range map[string]string{
		usage.ClassCoding: "editing", usage.ClassReading: "reading", usage.ClassResearching: "researching",
		usage.ClassThinking: "thinking", usage.ClassOther: "other", usage.ClassCI: "other", "containers": "containers",
	} {
		if got := tlKind(class); got != want {
			t.Errorf("tlKind(%q) = %q, want %q", class, got, want)
		}
	}
	for why, want := range map[string]string{
		usage.WaitAgents: "wait-agents", usage.WaitCommand + usage.ClassTesting: "wait-testing",
		usage.WaitCommand + usage.ClassBuilding: "wait-building", usage.WaitCommand + usage.ClassOther: "wait-other", "": "wait-agents",
	} {
		if got := tlWaitKind(why); got != want {
			t.Errorf("tlWaitKind(%q) = %q, want %q", why, got, want)
		}
	}
	// Every span has a state: its kind for working and waiting on a task, else its class.
	if tlFine("cmd", usage.Span{Class: usage.ClassTesting}) != "cmd" || tlFine("task", usage.Span{Why: usage.WaitAgents}) != "wait-agents" || tlFine("working", usage.Span{Class: usage.ClassGit}) != "git" {
		t.Error("tlFine")
	}
}

func TestViewMenuMarkupAndQuery(t *testing.T) {
	f := servewebWFix(t)
	servewebLanesSeed(t, f)
	cookie := f.login(f.device("phone"))
	page := servewebGet(t, f, cookie, "/timeline?view=waiting")
	for _, want := range []string{
		`View: <b>Kinds of waiting</b>`, `href="?view=Simple"`, `href="?view=Kinds&#43;of&#43;work"`, `href="?view=Everything"`, `aria-current="true"`,
		`action="/timeline/view"`, `value="color:#3e63dd"`, `aria-label="Blue"`, `value="newgroup"`, `value="saveas"`,
		`aria-label="Expand Working on it"`, `aria-label="Collapse Waiting on a task"`, `k-wait-agents`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("timeline page lacks %q", want)
		}
	}
	if n := strings.Count(page, `class="pie"`); n != 1 {
		t.Errorf("%d donuts, want 1", n)
	}
	if page = servewebGet(t, f, cookie, "/sessions?view=Everything"); !strings.Contains(page, `class="panel floor split" data-colors=`) || !strings.Contains(page, `<b>Everything</b>`) {
		t.Error("the floor does not carry the View menu and ?view=Everything")
	}
	if page = servewebGet(t, f, cookie, "/timeline"); !strings.Contains(page, `<b>Simple</b>`) || strings.Contains(page, `class="bar k-testing"`) {
		t.Error("the default view is not Simple")
	}
}

// A custom group, a state a rule made and a color the user chose are drawn, and a state the view does not list falls into Other.
func TestViewCustomGroupAndRuleState(t *testing.T) {
	f := servewebWFix(t)
	servewebLanesSeed(t, f)
	f.web.Activity = config.Activity{Rules: []config.ActivityRule{{Class: "containers", Tool: `^DockerThing$`}}}
	ctx := context.Background()
	if err := f.st.UpsertSession(ctx, model.Session{ID: "s3", Repo: "/r/api", State: model.StateEnded}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		k model.EventKind
		m int
		p string
	}{
		{model.UserPromptSubmit, -30, `{}`},
		{model.PreToolUse, -29, `{"tool_name":"DockerThing"}`},
		{model.PostToolUse, -20, `{}`},
		{model.SessionEnd, -19, `{}`},
	} {
		if err := f.st.AppendEvent(ctx, model.Event{Kind: e.k, SessionID: "s3", At: serveT0.Add(time.Duration(e.m) * time.Minute)}, []byte(e.p)); err != nil {
			t.Fatal(err)
		}
	}
	mine := usage.View{Name: "Mine", Nodes: []usage.ViewNode{
		{ID: "g-slow", Name: "Slow things", Color: "#112233", Group: true, Kids: []usage.ViewNode{{ID: "cmd"}, {ID: "building"}}},
		{ID: "g-ops", Name: "Ops", Group: true, Open: true, Kids: []usage.ViewNode{{ID: "containers"}}},
		{ID: "idle", Hidden: true},
	}}
	if err := usage.SaveViews(viewsPath(), usage.Views{Current: "Mine", Saved: []usage.View{mine}}); err != nil {
		t.Fatal(err)
	}
	cookie := f.login(f.device("phone"))
	page := servewebGet(t, f, cookie, "/timeline")
	for _, want := range []string{
		`View: <b>Mine</b>`, `class="bar k-g-slow"`, `class="bar k-containers"`, `class="bar k-g-other"`, `&#34;g-slow&#34;:&#34;#112233&#34;`, `&#34;containers&#34;:&#34;#`,
		`<i class="sw k-g-slow"></i>Slow things`, `<i class="sw k-containers"></i>containers`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, `class="bar k-idle"`) || strings.Contains(page, `<i class="sw k-idle">`) {
		t.Error("a hidden state is still drawn")
	}
	viewToggles(t, f, cookie)
}

// viewToggles switches the Mine view's states off through the row checkboxes' command (the hide op on a path).
func viewToggles(t *testing.T, f *servewebFix, cookie string) {
	t.Helper()
	toggle := func(path string) string {
		t.Helper()
		if r := f.post("/timeline/view", cookie, f.csrf(cookie), url.Values{"op": {"hide"}, "path": {path}, "view": {"Mine"}}); r.StatusCode != http.StatusSeeOther {
			t.Fatalf("hide %s = %d", path, r.StatusCode)
		}
		return servewebGet(t, f, cookie, "/timeline")
	}
	// Switching a state off drops it from the lanes and the donut; the shares left are of the time still shown.
	page := toggle("1.0")
	if strings.Contains(page, `class="bar k-containers"`) || strings.Contains(page, `class="slice k-containers"`) || !strings.Contains(page, `vm-reopen">2 hidden`) {
		t.Error("a state switched off is still drawn, or the N hidden note is missing")
	}
	sum := 0
	for _, m := range regexp.MustCompile(`<span class="n">(\d+)%</span>`).FindAllStringSubmatch(page, -1) {
		n, _ := strconv.Atoi(m[1])
		sum += n
	}
	if sum != 100 {
		t.Errorf("donut shares sum to %d%%, want 100", sum)
	}
	// Switching a group off hides what is under it; the children are greyed, not editable.
	page = toggle("0")
	if strings.Contains(page, `class="slice k-g-slow"`) || strings.Contains(page, `class="bar k-g-slow"`) || !strings.Contains(page, `class="vm-row d1 off"`) {
		t.Error("a group switched off does not hide its children")
	}
}

// A change applies at once, with no confirm page, to views.json; a built-in view is copied first. The route is refused
// without the CSRF token, with writes off, and is no longer a held write.
func TestViewWriteAppliesAtOnce(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	form := url.Values{"op": {"newgroup"}, "name": {"Slow things"}, "view": {"Simple"}, "back": {"/sessions"}}
	if r := f.post("/timeline/view", cookie, "bad", form); r.StatusCode != http.StatusForbidden {
		t.Fatalf("no CSRF = %d, want 403", r.StatusCode)
	}
	if _, err := os.Stat(viewsPath()); err == nil {
		t.Fatal("a refused change was written")
	}
	if r := f.post("/w/timeline/view", cookie, tok, form); r.StatusCode != http.StatusNotFound {
		t.Errorf("the held route still answers: %d", r.StatusCode)
	}
	c := f.post("/timeline/view", cookie, tok, form)
	if c.StatusCode != http.StatusSeeOther || c.Header.Get("Location") != "/sessions" {
		t.Fatalf("apply = %d to %q", c.StatusCode, c.Header.Get("Location"))
	}
	vs, err := usage.LoadViews(viewsPath())
	if err != nil || vs.Current != "Simple" || len(vs.Saved) != 1 || !vs.Edited("Simple") {
		t.Fatalf("views = %+v, %v", vs, err)
	}
	if page := servewebGet(t, f, cookie, "/timeline"); !strings.Contains(page, `View: <b>Simple</b>`) || !strings.Contains(page, `Slow things`) {
		t.Error("the saved view is not the one shown")
	}
	if r := f.post("/timeline/view", cookie, tok, url.Values{"op": {"deleteview"}, "view": {"Simple"}}); r.StatusCode != http.StatusSeeOther {
		t.Errorf("deleting a built-in view = %d", r.StatusCode)
	}
	w := servewebNewFix(t, true, "http") // writes off
	c2 := w.login(w.device("p"))
	if r := w.do(http.MethodPost, "/timeline/view", c2, url.Values{"op": {"newgroup"}, "name": {"x"}}, func(r *http.Request) { r.Header.Set("Origin", w.origin()) }); r.StatusCode == http.StatusSeeOther {
		t.Errorf("a view changed with writes off: %d", r.StatusCode)
	}
}

func TestLegendSortsByShareThenName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	v := loadView("", config.Activity{})
	got := legendOf(v, map[string]int64{"working": 5, "cmd": 9, "ci": 5, "idle": 0})
	var ids []string
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	// cmd 9, then the 5s by name ("waiting on ci" < "working on it" by lower case), then the empty ones by name.
	if want := "cmd ci working idle task waiting"; strings.Join(ids, " ") != want {
		t.Errorf("legend order = %v, want %s", ids, want)
	}
	if !got[3].Zero || got[0].Zero {
		t.Error("only the empty buckets are muted")
	}
}

// MIT-571: unused "X copy" views are listed in the menu and removed only by the confirm command.
func TestViewMenuOffersUnusedCopies(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	vs := usage.Views{Saved: []usage.View{{Name: "Simple copy", Nodes: []usage.ViewNode{{ID: "idle"}}}}} // left over from before copies stopped
	if err := usage.SaveViews(viewsPath(), vs); err != nil {
		t.Fatal(err)
	}
	f.post("/timeline/view", cookie, tok, url.Values{"op": {"saveas"}, "name": {"fc-test"}, "view": {"Simple copy"}})
	page := servewebGet(t, f, cookie, "/timeline")
	if !strings.Contains(page, "Delete unused copies…") || !strings.Contains(page, "Not used anywhere: Simple copy") || !strings.Contains(page, `autocapitalize="off"`) {
		t.Fatal("the unused copy is not offered")
	}
	if vs, _ := usage.LoadViews(viewsPath()); len(vs.Saved) != 2 {
		t.Fatalf("listing deleted views: %d left", len(vs.Saved))
	}
	f.post("/timeline/view", cookie, tok, url.Values{"op": {"deletecopies"}, "view": {"fc-test"}})
	if vs, _ := usage.LoadViews(viewsPath()); len(vs.Saved) != 1 || vs.Saved[0].Name != "fc-test" {
		t.Fatalf("after confirm: %+v", vs.Saved)
	}
}

// Edits never make a copy (the owner, 2026-12-01: deleted views kept coming back as new copies). Editing a
// built-in saves it under its own name; Reset (deleteview) puts it back, and nothing else appears.
func TestViewCommandsMakeNoCopy(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	for _, form := range []url.Values{
		{"op": {"hide"}, "path": {"0"}, "view": {"Simple"}},
		{"op": {"hide"}, "path": {"1"}, "view": {"Simple"}},
		{"op": {"hide"}, "path": {"2"}, "view": {"Simple"}},
	} {
		if r := f.post("/timeline/view", cookie, tok, form); r.StatusCode != http.StatusSeeOther {
			t.Fatalf("%v = %d", form, r.StatusCode)
		}
	}
	if vs, _ := usage.LoadViews(viewsPath()); len(vs.Saved) != 1 || vs.Saved[0].Name != "Simple" {
		t.Fatalf("saved views = %+v, want only Simple's edits", vs.Saved)
	}
	if page := servewebGet(t, f, cookie, "/timeline"); !strings.Contains(page, "built in · edited") || !strings.Contains(page, `value="deleteview">Reset</button>`) {
		t.Error("the edited built-in is not marked, or has no Reset")
	}
	f.post("/timeline/view", cookie, tok, url.Values{"op": {"deleteview"}, "view": {"Simple"}})
	if vs, _ := usage.LoadViews(viewsPath()); len(vs.Saved) != 0 {
		t.Fatalf("after reset: %+v", vs.Saved)
	}
	if page := servewebGet(t, f, cookie, "/timeline"); strings.Contains(page, " copy") || strings.Contains(page, "edited") || !strings.Contains(page, `View: <b>Simple</b>`) {
		t.Error("a copy or the edits are still in the menu")
	}
}
