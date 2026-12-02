package usage

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ZachFara/curia/internal/config"
)

// The state tree (MIT-550): a view arranges the fine states (the leaves) in
// groups of any depth. A state is drawn as its bucket: the outermost collapsed
// group around it, or itself. Pure; the saved views are in viewfile.go.

// FineState is one state a stretch of agent time can be in.
type FineState struct{ ID, Label, Def string }

// FineStates are the built-in leaves, in the order the Everything view lists them.
var FineStates = []FineState{
	{"editing", "editing", "Writing or changing files."},
	{"reading", "reading", "Reading and searching the code."},
	{"testing", "testing", "Running tests."},
	{"building", "building", "Compiling or building."},
	{"git", "git", "Git and GitHub commands."},
	{"thinking", "thinking", "Reasoning, with no tool running."},
	{"researching", "researching", "Fetching web pages, searching the web or looking up documentation."},
	{"driving", "driving the app", "Taking screenshots, clicking, running AppleScript or controlling a browser."},
	{"other", "other work", "Any other tool call."},
	{"cmd", "running a command", "A shell command it started is running and it is waiting for the result."},
	{"ci", "waiting on CI", "Watching a CI run or PR checks it is waiting on to finish."},
	{"wait-turn", "turn ended (under 5 min)", "Its turn ended and the wait at the prompt lasted under 5 minutes: you were likely reading or replying."},
	{"wait-away", "turn ended (5 min or more)", "Its turn ended and it waited at the prompt 5 minutes or more (counted up to the idle cap): you were likely away."},
	{"wait-permission", "permission prompt", "A permission prompt is open and the agent cannot go on until you answer it."},
	{"wait-decision", "decision", "A blocking decision ticket it raised is open and needs your answer."},
	{"wait-review", "review", "Its finished work is in pre-PR review and waits for you to approve it or ask for changes."},
	{"wait-agents", "waiting on sub-agents", "Its turn ended, or it called one, and its sub-agents are still running."},
	{"wait-testing", "waiting on background tests", "Tests it started in the background are still running."},
	{"wait-building", "waiting on a background build", "A build it started in the background is still running."},
	{"wait-loop", "waiting in a loop", "A shell loop or sleep it runs to poll for something (for, while, until, sleep)."},
	{"wait-other", "waiting on a background command", "Another command it left running, such as a server."},
	{"idle", "idle", "Waiting longer than the idle cap with nothing running."},
}

// FineInfo describes a state; a state a rule made has its class as its name.
func FineInfo(id string) FineState {
	for _, f := range FineStates {
		if f.ID == id {
			return f
		}
	}
	return FineState{id, id, "Tool calls your activity rules classify as " + id + "."}
}

// groupDefs are the built-in groups' names and definitions.
var groupDefs = map[string]FineState{
	"working": {"working", "Working on it", "Thinking, reading, editing or testing code in its own turn."},
	"waiting": {"waiting", "Waiting on you", "Its turn ended or it asked you something, and nothing of its own is running (counted up to the idle cap)."},
	"task":    {"task", "Waiting on a task", "Its turn ended but its own sub-agents or background commands are still running."},
}

// ViewNode is a leaf (a state, ID) or a group (Name, Color, Open, Kids).
type ViewNode struct {
	ID     string     `json:"id"`
	Name   string     `json:"name,omitempty"`
	Color  string     `json:"color,omitempty"`
	Group  bool       `json:"group,omitempty"`
	Open   bool       `json:"open,omitempty"`
	Hidden bool       `json:"hidden,omitempty"`
	NoPie  bool       `json:"nopie,omitempty"` // left out of the pie chart only
	Kids   []ViewNode `json:"kids,omitempty"`
}

// View is a named tree.
type View struct {
	Name  string     `json:"name"`
	Nodes []ViewNode `json:"nodes"`
}

// Clone copies the tree.
func (v View) Clone() View {
	v.Nodes = cloneNodes(v.Nodes)
	return v
}

func cloneNodes(ns []ViewNode) []ViewNode {
	out := slices.Clone(ns)
	for i := range out {
		out[i].Kids = cloneNodes(out[i].Kids)
	}
	return out
}

func leaves(ids ...string) []ViewNode {
	out := make([]ViewNode, len(ids))
	for i, id := range ids {
		out[i] = ViewNode{ID: id}
	}
	return out
}

// builtin is one of the four views the menu always offers.
func builtin(name string, workOpen, waitOpen, taskOpen bool) View {
	g := func(id string, open bool, kids ...string) ViewNode {
		return ViewNode{ID: id, Name: groupDefs[id].Label, Group: true, Open: open, Kids: leaves(kids...)}
	}
	n := append([]ViewNode{g("working", workOpen, "editing", "reading", "testing", "building", "git", "thinking", "researching", "driving", "other")}, leaves("cmd", "ci")...)
	n = append(n, g("waiting", waitOpen, "wait-permission", "wait-decision", "wait-review", "wait-turn", "wait-away"), g("task", taskOpen, "wait-agents", "wait-testing", "wait-building", "wait-loop", "wait-other"), ViewNode{ID: "idle"})
	return View{Name: name, Nodes: n}
}

// BuiltinViews are the views no one can delete or change, only duplicate.
func BuiltinViews() []View {
	return []View{builtin("Simple", false, false, false), builtin("Kinds of work", true, false, false), builtin("Kinds of waiting", false, true, true), builtin("Everything", true, true, true)}
}

// builtinKeys are the names the first ?view= links used.
var builtinKeys = map[string]string{"simple": "Simple", "work": "Kinds of work", "waiting": "Kinds of waiting", "all": "Everything"}

// RuleClasses are the classes the user's activity rules make beyond the built-in ones, in rule order.
func RuleClasses(rules []config.ActivityRule) []string {
	var out []string
	for _, r := range rules {
		if !slices.Contains(ActivityClasses, r.Class) && !slices.Contains(out, r.Class) {
			out = append(out, r.Class)
		}
	}
	return out
}

// KnownStates are every state a span can have: the built-in ones and the rule-made classes.
func KnownStates(ruleClasses []string) []string {
	out := make([]string, 0, len(FineStates)+len(ruleClasses))
	for _, f := range FineStates {
		out = append(out, f.ID)
	}
	return append(out, ruleClasses...)
}

const otherGroup = "g-other"

// Effective is v with every state it does not list put in a collapsed "Other" group at the end, so nothing disappears.
func (v View) Effective(known []string) View {
	v = v.Clone()
	seen := map[string]bool{}
	walkNodes(v.Nodes, func(n ViewNode) { seen[n.ID] = true })
	var missing []ViewNode
	for _, id := range known {
		if !seen[id] && !placeBuiltin(v.Nodes, id) { // a built-in state added later joins its group (2026-12-01)
			missing = append(missing, ViewNode{ID: id})
		}
	}
	if len(missing) == 0 {
		return v
	}
	if i := slices.IndexFunc(v.Nodes, func(n ViewNode) bool { return n.ID == otherGroup && n.Group }); i >= 0 {
		v.Nodes[i].Kids = append(v.Nodes[i].Kids, missing...)
		return v
	}
	v.Nodes = append(v.Nodes, ViewNode{ID: otherGroup, Name: "Other", Group: true, Kids: missing})
	return v
}

// placeBuiltin puts a built-in state the saved tree lacks into its built-in group, after the
// state before it in the Everything view when that one is there; false when the group is not.
func placeBuiltin(ns []ViewNode, id string) bool {
	for _, g := range builtin("", true, true, true).Nodes {
		i := slices.IndexFunc(g.Kids, func(k ViewNode) bool { return k.ID == id })
		if !g.Group || i < 0 {
			continue
		}
		var after string
		if i > 0 {
			after = g.Kids[i-1].ID
		}
		return insertInto(ns, g.ID, after, ViewNode{ID: id})
	}
	return false
}

func insertInto(ns []ViewNode, group, after string, n ViewNode) bool {
	for i := range ns {
		if ns[i].Group && ns[i].ID == group {
			j := slices.IndexFunc(ns[i].Kids, func(k ViewNode) bool { return k.ID == after }) + 1
			ns[i].Kids = slices.Insert(ns[i].Kids, j, n)
			return true
		}
		if insertInto(ns[i].Kids, group, after, n) {
			return true
		}
	}
	return false
}

// walkNodes calls f on every node, depth first.
func walkNodes(ns []ViewNode, f func(ViewNode)) {
	for _, n := range ns {
		f(n)
		walkNodes(n.Kids, f)
	}
}

// ViewBucket is what a page draws: one swatch, label and definition.
type ViewBucket struct{ ID, Label, Def string }

// Resolved maps each state to its bucket.
type Resolved struct {
	Of      map[string]string     // state -> bucket id; "" for a hidden state
	Info    map[string]ViewBucket // bucket id -> what to show
	Buckets []ViewBucket          // the visible buckets, in tree order
	PieOff  map[string]bool       // state or bucket id -> left out of the pie (its node or a group above it)
}

// Resolve works out the bucket of every state of v: the outermost collapsed
// group on its path, or itself; a state under a hidden node has none.
func (v View) Resolve() Resolved {
	r := Resolved{Of: map[string]string{}, Info: map[string]ViewBucket{}, PieOff: map[string]bool{}}
	r.walk(v.Nodes, "", false, false)
	return r
}

func (r *Resolved) walk(nodes []ViewNode, in string, hidden, nopie bool) {
	for _, n := range nodes {
		// inside a closed group (in != "") a state's own NoPie does not count: closing the group puts its states back (owner, 2026-12-01)
		h, b, np := hidden || n.Hidden, in, nopie || (n.NoPie && in == "")
		if b == "" && (!n.Group || !n.Open) {
			b = n.ID
			r.Info[b] = n.bucket()
		}
		if np {
			r.PieOff[n.ID] = true
		}
		if n.Group {
			r.walk(n.Kids, b, h, np)
			continue
		}
		r.Of[n.ID] = ""
		if h {
			continue
		}
		r.Of[n.ID] = b
		if !slices.ContainsFunc(r.Buckets, func(k ViewBucket) bool { return k.ID == b }) {
			r.Buckets = append(r.Buckets, r.Info[b])
		}
	}
}

func (n ViewNode) bucket() ViewBucket {
	if !n.Group {
		f := FineInfo(n.ID)
		return ViewBucket(f)
	}
	def := "A group of states you arranged."
	if g, ok := groupDefs[n.ID]; ok {
		def = g.Def
	}
	return ViewBucket{n.ID, n.Name, def}
}

// Bucket is the bucket id of a state, and whether it is shown. A state the
// view does not list is its own bucket (Effective prevents that).
func (r Resolved) Bucket(state string) (string, bool) {
	id, ok := r.Of[state]
	if !ok {
		return state, true
	}
	return id, id != ""
}

// InfoOf is what to show for a bucket id.
func (r Resolved) InfoOf(id string) ViewBucket {
	if b, ok := r.Info[id]; ok {
		return b
	}
	f := FineInfo(id)
	return ViewBucket(f)
}

// ViewPalette is the colors the menu offers: mid tones that read on the dark ground and the light one.
var ViewPalette = []struct{ Name, Hex string }{
	{"Red", "#e5484d"},
	{"Orange", "#f76b15"},
	{"Amber", "#ffb224"},
	{"Lime", "#99d52a"},
	{"Green", "#30a46c"},
	{"Teal", "#12a594"},
	{"Cyan", "#00a2c7"},
	{"Blue", "#3e63dd"},
	{"Indigo", "#6e56cf"},
	{"Purple", "#ab4aba"},
	{"Pink", "#d6409f"},
	{"Grey", "#8b8d98"},
	{"Brown", "#ad7f58"},
}

var (
	colorRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	idRe    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)
)

// hasToken says the stylesheet already colors the id (a built-in state or group).
func hasToken(id string) bool {
	_, g := groupDefs[id]
	return g || slices.ContainsFunc(FineStates, func(f FineState) bool { return f.ID == id })
}

// Colors are the colors a page must set for v's buckets: a chosen color, and a
// default for each group and rule-made state the stylesheet has none for.
func (v View) Colors() map[string]string {
	out := map[string]string{}
	walkNodes(v.Nodes, func(n ViewNode) {
		switch {
		case n.Color != "":
			out[n.ID] = n.Color
		case !hasToken(n.ID):
			out[n.ID] = ViewPalette[hashID(n.ID)%len(ViewPalette)].Hex
		}
	})
	return out
}

func hashID(id string) (h int) {
	for _, c := range id {
		h = (h*31 + int(c)) % 1009
	}
	return h
}

// ValidRuleClass says a user rule may name this class: a built-in one, or a new lowercase name that is not already a state.
func ValidRuleClass(class string) bool {
	return slices.Contains(ActivityClasses, class) || (idRe.MatchString(class) && !hasToken(class) && !strings.HasPrefix(class, "g-"))
}

// Limits on a view.
const (
	maxViewNodes = 200
	maxViewDepth = 5
	maxViews     = 32
	maxViewName  = 40
)

// validate checks a view read from the user's file.
func (v View) validate() error {
	if n := strings.TrimSpace(v.Name); n == "" || len(n) > maxViewName {
		return fmt.Errorf("view name %q: 1 to %d characters", v.Name, maxViewName)
	}
	ids := map[string]bool{}
	var walk func(ns []ViewNode, depth int) error
	walk = func(ns []ViewNode, depth int) error {
		if depth > maxViewDepth {
			return fmt.Errorf("view %q: groups nest at most %d deep", v.Name, maxViewDepth)
		}
		for _, n := range ns {
			if !idRe.MatchString(n.ID) || ids[n.ID] || (n.Color != "" && !colorRe.MatchString(n.Color)) || len(n.Name) > maxViewName || (!n.Group && len(n.Kids) > 0) {
				return fmt.Errorf("view %q: bad or repeated node %q", v.Name, n.ID)
			}
			ids[n.ID] = true
			if err := walk(n.Kids, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(v.Nodes, 1); err != nil {
		return err
	}
	if len(ids) > maxViewNodes {
		return fmt.Errorf("view %q: at most %d nodes", v.Name, maxViewNodes)
	}
	return nil
}
