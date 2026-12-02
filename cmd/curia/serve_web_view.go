package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/usage"
)

// The View menu (MIT-550): a view is a tree of states the user arranged
// (internal/usage/view.go), kept in views.json next to config.toml and shared
// by the Mac app and tmux. Every change is a direct POST /timeline/view
// (MIT-552, serve_web_write.go), not held; ?view=<name> shows another view for one page load.

// viewsPath is the views file, next to config.toml.
func viewsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(configFile(home)), "views.json")
}

// tlKind is the kind of work of an activity class; a class a rule made is its own kind.
func tlKind(class string) string {
	switch class {
	case usage.ClassCoding:
		return "editing"
	case usage.ClassReading, usage.ClassTesting, usage.ClassBuilding, usage.ClassGit, usage.ClassThinking, usage.ClassResearching:
		return class
	case usage.ClassDriving:
		return "driving"
	}
	if slices.Contains(usage.ActivityClasses, class) {
		return "other"
	}
	return class
}

// tlAskKind is what a waiting-on-you span waits for; a span with no reason is a turn end.
func tlAskKind(why string) string {
	switch why {
	case usage.WaitPermission:
		return "wait-permission"
	case usage.WaitDecision:
		return "wait-decision"
	case usage.WaitReview:
		return "wait-review"
	}
	return "wait-turn"
}

// tlWaitKind is what a waiting-on-a-task span waits on.
func tlWaitKind(why string) string {
	switch strings.TrimPrefix(why, usage.WaitCommand) {
	case usage.ClassTesting:
		return "wait-testing"
	case usage.ClassBuilding:
		return "wait-building"
	case usage.ClassLooping:
		return "wait-loop"
	}
	if strings.HasPrefix(why, usage.WaitCommand) {
		return "wait-other"
	}
	return "wait-agents"
}

// tlFine is the state of a span drawn as class: its kind for working and waiting, else the class.
func tlFine(class string, s usage.Span) string {
	switch class {
	case "waiting":
		if k := tlAskKind(s.Why); k != "wait-turn" || s.End.Sub(s.Start) < tlAwayAfter {
			return k
		}
		return "wait-away"
	case "working":
		return tlKind(s.Class)
	case "task":
		if s.Class == usage.ClassLooping {
			return "wait-loop"
		}
		return tlWaitKind(s.Why)
	}
	return class
}

// tlAwayAfter splits turn ended: a wait at the prompt this long or longer is wait-away (you were likely away).
const tlAwayAfter = 5 * time.Minute

// tlView is the view a page draws: the tree with every state in it, and what it makes of each.
type tlView struct {
	Name  string
	View  usage.View
	Res   usage.Resolved
	Vs    usage.Views
	Known []string
}

// loadView reads the views file and picks the view: ?view= (a name), else the current one, else Simple.
func loadView(q string, act config.Activity) tlView {
	vs, _ := usage.LoadViews(viewsPath()) // a bad view is left out; the rest still work
	known := usage.KnownStates(usage.RuleClasses(act.Rules))
	v := vs.Show(q).Effective(known)
	return tlView{Name: v.Name, View: v, Res: v.Resolve(), Vs: vs, Known: known}
}

// bucket is the bucket a state is drawn as, and false when the view hides it.
func (t tlView) bucket(fine string) (string, bool) { return t.Res.Bucket(fine) }

// legendItem is one swatch and name of a legend, muted when it has no share.
type legendItem struct {
	ID, Label, Def string
	Zero           bool
}

// legendOf lists the view's buckets by weight, largest first, ties by name, the empty ones last.
func legendOf(t tlView, weight map[string]int64) []legendItem {
	out := make([]legendItem, 0, len(t.Res.Buckets))
	for _, b := range t.Res.Buckets {
		out = append(out, legendItem{b.ID, b.Label, b.Def, weight[b.ID] <= 0})
	}
	slices.SortStableFunc(out, func(a, b legendItem) int {
		if a.Zero != b.Zero {
			if a.Zero {
				return 1
			}
			return -1
		}
		if wa, wb := weight[a.ID], weight[b.ID]; wa != wb {
			return int(wb - wa)
		}
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})
	return out
}

type servewebViewMenu struct {
	Trigger, Back, CSRF string
	Colors              string // the bucket colors as JSON, for data-colors
	Write, Builtin      bool
	Edited              bool     // a built-in view with saved edits: Delete becomes Reset
	ShowUse             bool     // the view shown is not the stored current one
	HiddenN             int      // the states and groups switched off, or under one that is
	Copies              []string // saved "X copy N" views in use nowhere: offered for deletion
	Views               []servewebViewItem
	Rows                []servewebViewRow
	Targets             []servewebViewTarget
	Palette             []struct{ Name, Hex string }
	Events              []struct{ Class, Label string } // the event kinds a page draws; none on the floor
}

type servewebViewItem struct {
	Name, Href          string
	Current, In, Edited bool // In: a built-in view; Edited: a built-in with saved edits
}

type servewebViewTarget struct{ ID, Label string }

type servewebViewRow struct {
	ID, Name, Path      string
	Depth               int
	Group, Open, Hidden bool
	NoPie               bool // left out of the pie chart
	Off                 bool // under a group that is off: greyed, not editable until that group is on
	First, Last         bool
	Def                 string
}

// viewMenuOf builds the menu for a page whose own query is q (the links keep it); back is the screen's path.
func viewMenuOf(c *webCtx, t tlView, back string) servewebViewMenu {
	m := servewebViewMenu{Trigger: t.Name, Back: back, CSRF: c.CSRF, Write: c.Write, Palette: usage.ViewPalette}
	m.ShowUse = t.Name != t.Vs.Show("").Name
	if raw, err := json.Marshal(t.View.Colors()); err == nil {
		m.Colors = string(raw)
	}
	m.Copies = t.Vs.UnusedCopies(t.Name)
	m.Builtin = !slices.ContainsFunc(t.Vs.Saved, func(v usage.View) bool { return v.Name == t.Name })
	m.Edited = t.Vs.Edited(t.Name)
	for _, v := range t.Vs.All() {
		q := url.Values{}
		for k, s := range c.Query {
			q[k] = slices.Clone(s)
		}
		q.Set("view", v.Name)
		m.Views = append(m.Views, servewebViewItem{Name: v.Name, Href: "?" + q.Encode(), Current: v.Name == t.Name, In: t.Vs.Edited(v.Name) || !slices.ContainsFunc(t.Vs.Saved, func(s usage.View) bool { return s.Name == v.Name }), Edited: t.Vs.Edited(v.Name)})
	}
	m.Rows, m.Targets = viewRows(t.View.Nodes, "", 0, false, nil, nil)
	for _, r := range m.Rows {
		if r.Hidden || r.Off {
			m.HiddenN++
		}
	}
	return m
}

// viewRows flattens the tree for the menu: a row per node with its path, and the groups a node can move into.
// off: an ancestor group is switched off, so the node is greyed too.
func viewRows(ns []usage.ViewNode, prefix string, depth int, off bool, rows []servewebViewRow, targets []servewebViewTarget) ([]servewebViewRow, []servewebViewTarget) {
	for i, n := range ns {
		path := prefix + strconv.Itoa(i)
		name, def := n.Name, ""
		if !n.Group {
			f := usage.FineInfo(n.ID)
			name, def = f.Label, f.Def
		}
		rows = append(rows, servewebViewRow{ID: n.ID, Name: name, Path: path, Depth: depth, Group: n.Group, Open: n.Open, Hidden: n.Hidden, NoPie: n.NoPie, Off: off, First: i == 0, Last: i == len(ns)-1, Def: def})
		if n.Group {
			targets = append(targets, servewebViewTarget{n.ID, strings.Repeat("  ", depth) + n.Name})
			rows, targets = viewRows(n.Kids, path+".", depth+1, off || n.Hidden, rows, targets)
		}
	}
	return rows, targets
}

// viewForm reads a menu form: the command, the node and the text it takes.
func viewForm(f url.Values) (op, path, arg, cur string) {
	op, path, cur = f.Get("op"), f.Get("path"), f.Get("view")
	switch {
	case strings.HasPrefix(op, "color:"):
		op, arg = "color", strings.TrimPrefix(f.Get("op"), "color:")
		if arg == "custom" {
			arg = f.Get("custom")
		}
	case op == "move":
		arg = f.Get("to")
	default:
		arg = f.Get("name")
	}
	return op, path, arg, cur
}

// viewApply runs one menu command on the stored views, without writing them.
func viewApply(f url.Values, act config.Activity) (usage.Views, string, error) {
	op, path, arg, cur := viewForm(f)
	vs, _ := usage.LoadViews(viewsPath())
	known := usage.KnownStates(usage.RuleClasses(act.Rules))
	if _, ok := vs.Find(cur); !ok {
		return vs, "", fmt.Errorf("no view named %q", servewebText(cur, 60))
	}
	shown, err := vs.Apply(cur, op, path, arg, known)
	return vs, shown, err
}

// viewWrite applies one View-menu command at once (MIT-552): a view is the viewer's display and no agent is affected,
// so there is no confirm page. It returns the flash text and the page to go back to.
func (w *serveWeb) viewWrite(f url.Values) (string, string) {
	out, err := webViewRun(w, nil, f)
	if err != nil {
		out = "Not changed: " + err.Error()
	}
	w.Log.Info("serve: view command", "op", servewebText(f.Get("op"), 40), "view", servewebText(f.Get("view"), 60), "path", servewebText(f.Get("path"), 60), "result", servewebText(out, 120))
	return servewebText(out, 300), webHeldBack("/timeline", f)
}

func webViewRun(w *serveWeb, _ *webCtx, f url.Values) (string, error) {
	vs, shown, err := viewApply(f, w.Activity)
	if err != nil {
		return "", err
	}
	if err = usage.SaveViews(viewsPath(), vs); err != nil {
		return "", err
	}
	return "Saved. The view in use is " + shown, nil
}
