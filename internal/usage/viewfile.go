package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ZachFara/curia/internal/sanitize"
)

// Views is the file next to config.toml (views.json): the view in use and the
// user's own views. The Mac app and tmux read the same file.
type Views struct {
	Current string `json:"current"`
	Saved   []View `json:"views,omitempty"`
}

// LoadViews reads the file; a missing file is no views. Views that fail
// their checks are left out and the first reason is returned beside the rest.
func LoadViews(path string) (Views, error) {
	var vs Views
	b, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return vs, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &vs)
	}
	if err != nil {
		return Views{}, fmt.Errorf("read views: %w", err)
	}
	var first error
	seen := map[string]bool{}
	vs.Saved = slices.DeleteFunc(vs.Saved, func(v View) bool {
		e := v.validate() // a saved view under a built-in's name is that built-in's edits
		if k := strings.ToLower(v.Name); e == nil && seen[k] {
			e = fmt.Errorf("view %q is saved twice", v.Name)
		} else {
			seen[k] = true
		}
		if e != nil && first == nil {
			first = e
		}
		return e != nil
	})
	if len(vs.Saved) > maxViews {
		vs.Saved = vs.Saved[:maxViews]
	}
	return vs, first
}

// SaveViews writes the file whole, through a temporary file, so a crash keeps the old one.
func SaveViews(path string, vs Views) error {
	b, err := json.MarshalIndent(vs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (vs Views) isBuiltin(name string) bool {
	return slices.ContainsFunc(BuiltinViews(), func(v View) bool { return strings.EqualFold(v.Name, name) })
}

// All are the built-in views, each replaced by its edited version when one is saved
// under its name, then the other saved views.
func (vs Views) All() []View {
	out := BuiltinViews()
	for i, b := range out {
		if j := slices.IndexFunc(vs.Saved, func(v View) bool { return strings.EqualFold(v.Name, b.Name) }); j >= 0 {
			out[i] = vs.Saved[j]
		}
	}
	for _, v := range vs.Saved {
		if !vs.isBuiltin(v.Name) {
			out = append(out, v)
		}
	}
	return out
}

// Edited reports whether name is a built-in view with saved edits.
func (vs Views) Edited(name string) bool { return vs.isBuiltin(name) && vs.savedIndex(name) >= 0 }

// Find is the view a name or an old ?view= key means.
func (vs Views) Find(name string) (View, bool) {
	if k, ok := builtinKeys[name]; ok {
		name = k
	}
	all := vs.All()
	for _, eq := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		if i := slices.IndexFunc(all, func(v View) bool { return eq(v.Name, name) }); i >= 0 {
			return all[i], true
		}
	}
	return View{}, false
}

// Show is the view a page draws: the one ?view= names, else the current one, else Simple.
func (vs Views) Show(q string) View {
	for _, n := range []string{q, vs.Current, "Simple"} {
		if v, ok := vs.Find(n); ok && n != "" {
			return v
		}
	}
	return BuiltinViews()[0]
}

// Names are the view names in menu order.
func (vs Views) Names() []string {
	var out []string
	for _, v := range vs.All() {
		out = append(out, v.Name)
	}
	return out
}

// Path addresses a node: its index among its siblings, and its group's index, from the root ("2.0").
type nodePath []int

func parsePath(s string) (nodePath, error) {
	var p nodePath
	for _, f := range strings.Split(s, ".") {
		i, err := strconv.Atoi(f)
		if err != nil || i < 0 {
			return nil, fmt.Errorf("no such node %q", sanitize.Line(s, 20))
		}
		p = append(p, i)
	}
	return p, nil
}

// slot is the slice that holds the node at p, and its index in it.
func (v *View) slot(s string) (*[]ViewNode, int, error) {
	p, err := parsePath(s)
	if err != nil {
		return nil, 0, err
	}
	list := &v.Nodes
	for _, i := range p[:len(p)-1] {
		if i >= len(*list) || !(*list)[i].Group {
			return nil, 0, fmt.Errorf("no such node %q", s)
		}
		list = &(*list)[i].Kids
	}
	if i := p[len(p)-1]; i < len(*list) {
		return list, i, nil
	}
	return nil, 0, fmt.Errorf("no such node %q", s)
}

// Node is the node at path.
func (v View) Node(path string) (ViewNode, bool) {
	list, i, err := v.slot(path)
	if err != nil {
		return ViewNode{}, false
	}
	return (*list)[i], true
}

// CleanName trims a name the user typed to 1 to 40 characters of plain text.
func CleanName(s string) (string, error) {
	s = strings.Join(strings.Fields(sanitize.Line(s, maxViewName+1)), " ")
	if s == "" || len(s) > maxViewName {
		return "", fmt.Errorf("a name is 1 to %d characters", maxViewName)
	}
	return s, nil
}

// Edit applies one change to the tree: open, hide, rename, color, up, down,
// move (arg is the target group's id, "" for the top level), newgroup (arg is
// its name) or delete (a group; its contents move up). It changes v only on success.
func (v *View) Edit(op, path, arg string) error {
	w := v.Clone()
	if err := w.edit(op, path, arg); err != nil {
		return err
	}
	if err := w.validate(); err != nil {
		return err
	}
	*v = w
	return nil
}

func (v *View) edit(op, path, arg string) error {
	if op == "newgroup" {
		return v.newGroup(arg)
	}
	list, i, err := v.slot(path)
	if err != nil {
		return err
	}
	n := &(*list)[i]
	switch op {
	case "open", "hide", "nopie", "rename", "color", "delete":
		return n.change(op, arg, list, i)
	case "up", "down":
		j := i - 1
		if op == "down" {
			j = i + 1
		}
		if j < 0 || j >= len(*list) {
			return errors.New("it is already there")
		}
		(*list)[i], (*list)[j] = (*list)[j], (*list)[i]
		return nil
	case "move":
		return v.move(list, i, arg)
	}
	return fmt.Errorf("unknown change %q", sanitize.Line(op, 20))
}

func (n *ViewNode) change(op, arg string, list *[]ViewNode, i int) error {
	switch op {
	case "open":
		if !n.Group {
			return errors.New("only a group opens")
		}
		n.Open = !n.Open
		if !n.Open { // closing a group puts its states back in the pie
			clearNoPie(n.Kids)
		}
	case "hide":
		n.Hidden = !n.Hidden
	case "nopie":
		n.NoPie = !n.NoPie
	case "rename":
		name, err := CleanName(arg)
		if err != nil || !n.Group {
			return cmpErr(err, "only a group has a name you can change")
		}
		n.Name = name
	case "color":
		if arg != "" && !colorRe.MatchString(strings.ToLower(arg)) {
			return errors.New("a color is #rrggbb")
		}
		n.Color = strings.ToLower(arg)
	case "delete":
		if !n.Group {
			return errors.New("only a group can be deleted")
		}
		*list = slices.Replace(*list, i, i+1, n.Kids...)
	}
	return nil
}

func clearNoPie(ns []ViewNode) {
	for i := range ns {
		ns[i].NoPie = false
		clearNoPie(ns[i].Kids)
	}
}

func cmpErr(err error, msg string) error {
	if err != nil {
		return err
	}
	return errors.New(msg)
}

// move takes the node out and appends it to the group whose id is to.
func (v *View) move(list *[]ViewNode, i int, to string) error {
	n := (*list)[i]
	*list = slices.Delete(*list, i, i+1)
	if to == "" {
		v.Nodes = append(v.Nodes, n)
		return nil
	}
	dst := v.group(v.Nodes, to)
	if dst == nil {
		return errors.New("no such group")
	}
	dst.Kids = append(dst.Kids, n)
	return nil
}

func (v *View) group(ns []ViewNode, id string) *ViewNode {
	for i := range ns {
		if ns[i].Group && ns[i].ID == id {
			return &ns[i]
		}
		if g := v.group(ns[i].Kids, id); g != nil {
			return g
		}
	}
	return nil
}

// newGroup appends an empty open group with a fresh id and the next palette color.
func (v *View) newGroup(name string) error {
	name, err := CleanName(name)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	groups := 0
	walkNodes(v.Nodes, func(n ViewNode) {
		ids[n.ID] = true
		if n.Group {
			groups++
		}
	})
	id := "g-" + slug(name)
	for k := 2; ids[id]; k++ {
		id = "g-" + slug(name) + strconv.Itoa(k)
	}
	v.Nodes = append(v.Nodes, ViewNode{ID: id, Name: name, Color: ViewPalette[groups%len(ViewPalette)].Hex, Group: true, Open: true})
	return nil
}

// slug is the lowercase letters and digits of s, at most 15, for a group's id.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return cmpOr(b.String()[:min(b.Len(), 15)], "group")
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Apply does one menu command on the view named cur and returns the name of
// the view to show afterwards. An edit to a built-in view is saved under the
// built-in's own name (never as a copy: the owner, 2026-12-01); Delete then
// resets it. The file is not written here.
func (vs *Views) Apply(cur, op, path, arg string, known []string) (string, error) {
	switch op {
	case "use":
		v, ok := vs.Find(cur)
		if !ok {
			return "", errors.New("no such view")
		}
		vs.Current = v.Name
		return v.Name, nil
	case "saveas":
		return vs.saveAs(cur, arg, known)
	case "renameview":
		return vs.rename(cur, arg)
	case "deleteview":
		return vs.remove(cur)
	case "deletecopies":
		doomed := vs.UnusedCopies(cur)
		vs.Saved = slices.DeleteFunc(vs.Saved, func(v View) bool { return slices.Contains(doomed, v.Name) })
		return cur, nil
	}
	v, ok := vs.Find(cur)
	if !ok {
		return "", errors.New("no such view")
	}
	v = v.Effective(known)
	if err := v.Edit(op, path, arg); err != nil {
		return "", err
	}
	if i := vs.savedIndex(v.Name); i >= 0 {
		vs.Saved[i] = v
	} else {
		if len(vs.Saved) >= maxViews {
			return "", fmt.Errorf("at most %d saved views", maxViews)
		}
		vs.Saved = append(vs.Saved, v) // a built-in's first edit
	}
	vs.Current = v.Name
	return v.Name, nil
}

var copyName = regexp.MustCompile(`^.+ copy( \d+)?$`)

// UnusedCopies are the saved "X copy N" views that are neither the stored current view nor the one shown (cur).
func (vs Views) UnusedCopies(cur string) []string {
	var out []string
	for _, v := range vs.Saved {
		if copyName.MatchString(v.Name) && v.Name != cur && v.Name != vs.Current {
			out = append(out, v.Name)
		}
	}
	return out
}

func (vs Views) savedIndex(name string) int {
	return slices.IndexFunc(vs.Saved, func(v View) bool { return v.Name == name })
}

func (vs Views) hasName(name string) bool {
	_, ok := vs.Find(name)
	return ok
}

func (vs *Views) saveAs(cur, name string, known []string) (string, error) {
	name, err := CleanName(name)
	if err != nil {
		return "", err
	}
	v, ok := vs.Find(cur)
	switch {
	case !ok:
		return "", errors.New("no such view")
	case vs.hasName(name):
		return "", fmt.Errorf("a view named %q already exists", name)
	case len(vs.Saved) >= maxViews:
		return "", fmt.Errorf("at most %d saved views", maxViews)
	}
	v = v.Effective(known)
	v.Name = name
	vs.Saved = append(vs.Saved, v)
	vs.Current = name
	return name, nil
}

func (vs *Views) rename(cur, name string) (string, error) {
	name, err := CleanName(name)
	i := vs.savedIndex(cur)
	switch {
	case err != nil:
		return "", err
	case i < 0:
		return "", errors.New("a built-in view cannot be renamed; duplicate it with Save as")
	case vs.hasName(name) && name != cur:
		return "", fmt.Errorf("a view named %q already exists", name)
	}
	vs.Saved[i].Name = name
	if vs.Current == cur {
		vs.Current = name
	}
	return name, nil
}

func (vs *Views) remove(cur string) (string, error) {
	i := vs.savedIndex(cur)
	if i < 0 {
		return "", errors.New("a built-in view cannot be deleted")
	}
	next := cur // an edited built-in is reset and stays shown
	if !vs.isBuiltin(cur) {
		names := vs.Names()
		next = names[slices.Index(names, cur)-1] // the view above it in the menu
	}
	vs.Saved = slices.Delete(vs.Saved, i, i+1)
	vs.Current = next
	return next, nil
}
