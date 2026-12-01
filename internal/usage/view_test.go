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
	name, err := vs.Apply("Simple", "newgroup", "", "Slow things", known) // a built-in is copied first
	if err != nil || name != "Simple copy" || len(vs.Saved) != 1 {
		t.Fatalf("newgroup: %q %v %v", name, err, vs.Saved)
	}
	for _, s := range [][3]string{{"move", "0.7", "g-slowthings"}, {"color", "7", "#112233"}, {"up", "7", ""}} { // other work into the new group (node 7, after Other at 6)
		if _, err = vs.Apply(name, s[0], s[1], s[2], known); err != nil {
			t.Fatalf("%v: %v", s, err)
		}
	}
	if err = SaveViews(path, vs); err != nil {
		t.Fatal(err)
	}
	back, err := LoadViews(path)
	if err != nil || len(back.Saved) != 1 || back.Current != "Simple copy" {
		t.Fatalf("round trip: %v %+v", err, back)
	}
	got, _ := back.Find("Simple copy")
	if g, ok := got.Node("6"); !ok || g.ID != "g-slowthings" || len(g.Kids) != 1 || g.Kids[0].ID != "other" {
		t.Errorf("other did not move into the new group: %+v", g)
	}
	if got.Colors()["g-slowthings"] != "#112233" {
		t.Errorf("round trip lost the group color: %v", got.Colors())
	}
}

func TestDeleteView(t *testing.T) {
	vs := Views{Current: "x copy", Saved: []View{{Name: "x copy", Nodes: []ViewNode{{ID: "idle"}}}}}
	if _, err := vs.Apply("x copy", "deleteview", "", "", nil); err != nil || len(vs.Saved) != 0 || vs.Current != "Simple" {
		t.Errorf("delete: %v %+v", err, vs)
	}
	if _, err := vs.Apply("Simple", "deleteview", "", "", nil); err == nil {
		t.Error("a built-in view cannot be deleted")
	}
	if _, err := vs.Apply("Simple", "rename", "1", "Nope", nil); err == nil {
		t.Error("a leaf cannot be renamed")
	}
}

func TestLoadDropsBadViews(t *testing.T) {
	path := filepath.Join(t.TempDir(), "views.json")
	if err := SaveViews(path, Views{Saved: []View{{Name: "Simple"}, {Name: "ok", Nodes: []ViewNode{{ID: "idle"}}}, {Name: "bad", Nodes: []ViewNode{{ID: "Bad Id"}}}}}); err != nil {
		t.Fatal(err)
	}
	vs, err := LoadViews(path)
	if err == nil || len(vs.Saved) != 1 || vs.Saved[0].Name != "ok" {
		t.Errorf("got %v %+v", err, vs.Saved)
	}
}
