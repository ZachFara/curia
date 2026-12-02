package usage

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/ZachFara/curia/internal/config"
)

func TestUnusedCopies(t *testing.T) {
	mk := func(n string) View { v := BuiltinViews()[0]; v.Name = n; return v }
	vs := Views{Current: "Simple copy 3", Saved: []View{mk("Simple copy"), mk("Simple copy 3"), mk("Mine copy"), mk("Slow things"), mk("Copy cat")}}
	if got := vs.UnusedCopies("Simple copy 3"); !slices.Equal(got, []string{"Simple copy", "Mine copy"}) {
		t.Fatalf("UnusedCopies = %v", got)
	}
	if got := vs.UnusedCopies("Mine copy"); slices.Contains(got, "Mine copy") {
		t.Fatalf("the shown view is listed: %v", got)
	}
	shown, err := vs.Apply("Simple copy 3", "deletecopies", "", "", nil)
	if err != nil || shown != "Simple copy 3" || len(vs.Saved) != 3 {
		t.Fatalf("deletecopies = %q %v saved=%d", shown, err, len(vs.Saved))
	}
}

func TestResolveBuiltinsAndDepth(t *testing.T) {
	vs := Views{}
	for name, want := range map[string]string{"Simple": "working", "Kinds of work": "editing", "Kinds of waiting": "working", "Everything": "editing"} {
		v, _ := vs.Find(name)
		if got, _ := v.Resolve().Bucket("editing"); got != want {
			t.Errorf("%s: editing is in %q, want %q", name, got, want)
		}
	}
	if k, _ := vs.Find("waiting"); k.Name != "Kinds of waiting" {
		t.Error("an old ?view= key must find its built-in view")
	}
	// Depth: a collapsed outer group hides the open group inside it; the outermost collapsed one is the bucket.
	v := View{Name: "x", Nodes: []ViewNode{{ID: "g-a", Name: "A", Group: true, Kids: []ViewNode{
		{ID: "g-b", Name: "B", Group: true, Open: true, Kids: []ViewNode{{ID: "reading"}}}, {ID: "editing"},
	}}}}
	if b, _ := v.Resolve().Bucket("reading"); b != "g-a" {
		t.Errorf("collapsed outer group: bucket %q, want g-a", b)
	}
	v.Nodes[0].Open = true
	if b, _ := v.Resolve().Bucket("reading"); b != "reading" {
		t.Errorf("both open: bucket %q, want reading", b)
	}
	v.Nodes[0].Kids[0].Open = false
	if b, _ := v.Resolve().Bucket("reading"); b != "g-b" {
		t.Errorf("inner collapsed: bucket %q, want g-b", b)
	}
}

func TestHiddenNodesAndUnknownStates(t *testing.T) {
	v := View{Name: "x", Nodes: []ViewNode{{ID: "g-a", Name: "A", Group: true, Kids: []ViewNode{{ID: "reading", Hidden: true}, {ID: "editing"}}}, {ID: "idle", Hidden: true}}}
	r := v.Resolve()
	if _, shown := r.Bucket("reading"); shown {
		t.Error("a hidden leaf inside a collapsed group is not counted")
	}
	if b, shown := r.Bucket("editing"); !shown || b != "g-a" {
		t.Errorf("editing = %q %v", b, shown)
	}
	if _, shown := r.Bucket("idle"); shown {
		t.Error("a hidden state is not shown")
	}
	e := v.Effective(KnownStates([]string{"containers"}))
	if b, shown := e.Resolve().Bucket("containers"); !shown || b != otherGroup {
		t.Errorf("a rule-made state lands in Other: %q %v", b, shown)
	}
	if b, _ := e.Resolve().Bucket("cmd"); b != otherGroup {
		t.Errorf("an unlisted built-in state lands in Other: %q", b)
	}
	if got := RuleClasses([]config.ActivityRule{{Class: "containers"}, {Class: "git"}, {Class: "containers"}}); !slices.Equal(got, []string{"containers"}) {
		t.Errorf("RuleClasses = %v", got)
	}
	if !ValidRuleClass("containers") || ValidRuleClass("cmd") || ValidRuleClass("Bad Name") || !ValidRuleClass("git") {
		t.Error("ValidRuleClass")
	}
}

func TestEditAndRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "views.json")
	known := KnownStates([]string{"containers"})
	vs := Views{}
	name, err := vs.Apply("Simple", "newgroup", "", "Slow things", known) // a built-in is edited in place, never copied
	if err != nil || name != "Simple" || len(vs.Saved) != 1 {
		t.Fatalf("newgroup: %q %v %v", name, err, vs.Saved)
	}
	for _, s := range [][3]string{{"move", "0.8", "g-slowthings"}, {"color", "7", "#112233"}, {"up", "7", ""}} { // other work into the new group (node 8, after driving)
		if _, err = vs.Apply(name, s[0], s[1], s[2], known); err != nil {
			t.Fatalf("%v: %v", s, err)
		}
	}
	if err = SaveViews(path, vs); err != nil {
		t.Fatal(err)
	}
	back, err := LoadViews(path)
	if err != nil || len(back.Saved) != 1 || back.Current != "Simple" {
		t.Fatalf("round trip: %v %+v", err, back)
	}
	got, _ := back.Find("Simple")
	if g, ok := got.Node("6"); !ok || g.ID != "g-slowthings" || len(g.Kids) != 1 || g.Kids[0].ID != "other" {
		t.Errorf("other did not move into the new group: %+v", g)
	}
	if got.Colors()["g-slowthings"] != "#112233" {
		t.Errorf("round trip lost the group color: %v", got.Colors())
	}
}

func TestDeleteView(t *testing.T) {
	vs := Views{Current: "x copy", Saved: []View{{Name: "x copy", Nodes: []ViewNode{{ID: "idle"}}}}}
	if _, err := vs.Apply("x copy", "deleteview", "", "", nil); err != nil || len(vs.Saved) != 0 || vs.Current != "Everything" { // the view above it
		t.Errorf("delete: %v %+v", err, vs)
	}
	if _, err := vs.Apply("Simple", "deleteview", "", "", nil); err == nil {
		t.Error("a built-in view cannot be deleted")
	}
	// Deleting a later saved view goes to the one above it in the menu.
	vs = Views{Current: "Simple copy 4", Saved: []View{{Name: "Simple copy", Nodes: []ViewNode{{ID: "idle"}}}, {Name: "Simple copy 4", Nodes: []ViewNode{{ID: "idle"}}}}}
	if shown, err := vs.Apply("Simple copy 4", "deleteview", "", "", nil); err != nil || shown != "Simple copy" || vs.Current != "Simple copy" || len(vs.Saved) != 1 {
		t.Errorf("delete the second copy: %q %v %+v", shown, err, vs)
	}
}

// The owner, 2026-12-01: edits never make copies. A built-in is edited in place and Reset (deleteview) puts it back.
func TestEditBuiltinInPlace(t *testing.T) {
	vs := Views{}
	for range 3 {
		if _, err := vs.Apply("Simple", "hide", "1", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(vs.Saved) != 1 || vs.Saved[0].Name != "Simple" || !vs.Edited("Simple") || len(vs.All()) != len(BuiltinViews()) {
		t.Fatalf("three edits of a built-in: %+v", vs.Saved)
	}
	if shown, err := vs.Apply("Simple", "deleteview", "", "", nil); err != nil || shown != "Simple" || len(vs.Saved) != 0 || vs.Edited("Simple") {
		t.Errorf("reset: %q %v %+v", shown, err, vs)
	}
	if _, err := vs.Apply("Simple", "rename", "1", "Nope", nil); err == nil {
		t.Error("a leaf cannot be renamed")
	}
}

func TestLoadDropsBadViews(t *testing.T) {
	path := filepath.Join(t.TempDir(), "views.json")
	if err := SaveViews(path, Views{Saved: []View{{Name: "ok", Nodes: []ViewNode{{ID: "idle"}}}, {Name: "OK", Nodes: []ViewNode{{ID: "idle"}}}, {Name: "bad", Nodes: []ViewNode{{ID: "Bad Id"}}}}}); err != nil {
		t.Fatal(err)
	}
	vs, err := LoadViews(path)
	if err == nil || len(vs.Saved) != 1 || vs.Saved[0].Name != "ok" {
		t.Errorf("got %v %+v", err, vs.Saved)
	}
}

// Closing a group puts its states back in the pie (the owner, 2026-12-01): a state left out while its group was open
// counts again once the group closes, both for an older file (ignored while closed) and through the open command (cleared).
func TestClosingAGroupPutsItsStatesBack(t *testing.T) {
	vs := Views{}
	for _, c := range [][2]string{{"open", "3"}, {"nopie", "3.3"}} { // open Waiting on you, leave turn ended out
		if _, err := vs.Apply("Simple", c[0], c[1], "", nil); err != nil {
			t.Fatal(err)
		}
	}
	v, _ := vs.Find("Simple")
	if !v.Resolve().PieOff["wait-turn"] {
		t.Fatal("turn ended is not left out while its group is open")
	}
	stale := v
	stale.Nodes = cloneNodes(v.Nodes)
	stale.Nodes[3].Open = false // an older file: closed, the child's flag still set
	if stale.Resolve().PieOff["wait-turn"] {
		t.Error("a closed group still leaves its state out")
	}
	if _, err := vs.Apply("Simple", "open", "3", "", nil); err != nil {
		t.Fatal(err)
	}
	v, _ = vs.Find("Simple")
	if v.Nodes[3].Kids[3].NoPie || v.Resolve().PieOff["wait-turn"] {
		t.Errorf("closing did not clear it: %+v", v.Nodes[3].Kids[3])
	}
}

// 2026-12-01: most of "other" was shell commands behind a cd/export step, shell reads and edits,
// screen driving and polling loops. Each now has its class.
func TestShellCommandsAreClassified(t *testing.T) {
	r, err := NewActivityRules(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ tool, cmd, want string }{
		{"Bash", "cd /r && export PATH=/x:$PATH && go install ./cmd/curia", ClassBuilding},
		{"Bash", "cd /r && go test ./...", ClassTesting},
		{"Bash", "cd /r && git commit -m 'x'", ClassGit},
		{"Bash", "sed -n 1,20p a.go", ClassReading},
		{"Bash", "cd /r && grep -n foo a.go", ClassReading},
		{"Bash", "sed -i '' 's/a/b/' a.go", ClassCoding},
		{"Bash", "cat > a.txt <<'EOF'", ClassCoding},
		{"Bash", "screencapture -x out.png", ClassDriving},
		{"Bash", "swift $S/click.swift 41 331 && osascript -e 'delay 4'", ClassDriving},
		{"mcp__claude-in-chrome__computer", "", ClassDriving},
		{"Bash", "for i in 1 2 3; do curl -s x; sleep 5; done", ClassLooping},
		{"Bash", "until [ -f done ]; do sleep 2; done", ClassLooping},
		{"Bash", "sleep 30", ClassLooping},
		{"Bash", "python3 - <<'EOF'", ClassOther},
		{"Bash", "category=x echo hi", ClassOther},
	} {
		if got := r.Class(c.tool, c.cmd); got != c.want {
			t.Errorf("%s %q = %q, want %q", c.tool, c.cmd, got, c.want)
		}
	}
}

// A saved view made before a state existed gets it in its built-in group, after the state before it, not in "Other".
func TestNewStatesJoinTheirGroup(t *testing.T) {
	old := builtin("Mine", true, true, true)
	old.Nodes[0].Kids = slices.DeleteFunc(old.Nodes[0].Kids, func(n ViewNode) bool { return n.ID == "driving" })
	old.Nodes[3].Kids = slices.DeleteFunc(old.Nodes[3].Kids, func(n ViewNode) bool { return n.ID == "wait-away" })
	v := old.Effective(KnownStates(nil))
	if g, _ := v.Node("0.7"); g.ID != "driving" {
		t.Errorf("working kid 7 = %q, want driving", g.ID)
	}
	if g, _ := v.Node("3.4"); g.ID != "wait-away" {
		t.Errorf("waiting kid 4 = %q, want wait-away", g.ID)
	}
	if slices.ContainsFunc(v.Nodes, func(n ViewNode) bool { return n.ID == otherGroup }) {
		t.Error("a built-in state went to Other")
	}
}
