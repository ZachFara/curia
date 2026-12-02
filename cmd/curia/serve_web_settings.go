package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/ui"
)

func init() {
	registerWebScreen(webScreen{
		Name: "settings", Path: "/settings", Title: "Settings", Order: 80, Tmpl: webTmpl("settings"), Assets: []string{"settings.css"},
		Page: webSettings, Panels: map[string]webData{"main": webSettings},
		Writes: map[string]webWrite{"set": {Prepare: webSettingsPrepare, Run: webSettingsRun}, "autoskill": {Prepare: webAutoSkillPrepare, Run: webAutoSkillRun}},
	})
}

// servewebHiddenValue are the keys whose value is a path, a command or a URL:
// the config registry has no kind for a key, so they are listed here.
var servewebHiddenValue = map[string]bool{
	"db_path": true, "log_path": true, "obsidian.dir": true, "editor": true, "costlens.analyzer": true,
	"cairn.cli": true, "ntfy.url": true, "linear.url": true, "serve.public_url": true,
}

// servewebChoices are the fixed value sets the page offers. The validation
// that refuses any other value is config set's, not this list.
var servewebChoices = map[string][]string{
	"tasks.agent_filed.level": {"off", "backlog", "ready"},
	"mode.default":            {"normal", "edits"},
	"review.approve":          {"merge", "pr"},
	"web.theme":               {"system", "light", "dark"},
	"web.palette":             config.WebPalettes,
}

// webSettingOption is one entry of a dropdown.
type webSettingOption struct {
	Value, Label string
	Selected     bool
}

// webSettingRow is one settings row; Kind is "bool", "choice", "number" or
// "duration" when the page can change it, "" when it is read-only. Checked is
// a bool's toggle position.
type webSettingRow struct {
	Key, Label, Help, Value, Source, Refused string
	Kind                                     string
	Options                                  []webSettingOption
	Input                                    string
	Checked                                  bool
	Tag, Default, Action                     string // Tag: where a non-default value comes from; Default: set by Reset ("" when not offered); Action: the form's route
}

type webSettingGroup struct {
	Name string
	Rows []webSettingRow
}

// webSettingCat is one entry of the left list.
type webSettingCat struct {
	Slug, Name string
	Current    bool
}

// webSettingsHeld is a change of this session waiting for its confirmation, shown at the top of the pane.
type webSettingsHeld struct{ ID, Text string }

// webSettingsView is the page's data: the categories, the rows of the chosen one (or of every match of ?q=),
// the row count and the search text.
type webSettingsView struct {
	Groups      []webSettingGroup
	Cats        []webSettingCat
	Count       int
	Query, Back string
	Cat         string
	Suggest     []webSettingRow // near matches when nothing matches
	Auto        []webAutoRepo   // the per-project skill switches (MIT-511), shown under the Skills category
	Held        *webSettingsHeld
}

// webSettingGroupNames are the plain headings for a key's section (the text
// before its first dot).
var webSettingGroupNames = map[string]string{
	"activity": "Activity", "agent": "Agent permissions", "agent_retry": "Retries", "away": "Away mode",
	"cairn": "Cairn", "cost": "Cost", "costlens": "Cost analyzer", "linear": "Linear", "mode": "Modes",
	"monitor": "Monitor", "ntfy": "Phone pushes", "obsidian": "Obsidian", "pr_watch": "Pull request watch",
	"rc": "Remote control", "resources": "Resources", "restore": "Restore", "review": "Review",
	"routing": "Routing", "schedule": "Schedule", "serve": "Web server", "tasks": "Tasks", "usage": "Usage",
	"web": "Web board",
}

// webSettingGroupName is the heading a key is listed under. A key with no
// dot falls into Context, Tmux keys, Notifications or General by its name.
func webSettingGroupName(key string) string {
	if webSettingsDisplayKeys[key] {
		return "Appearance"
	}
	section, _, dotted := strings.Cut(key, ".")
	if dotted {
		if n, ok := webSettingGroupNames[section]; ok {
			return n
		}
		return section
	}
	switch {
	case strings.HasPrefix(key, "context"), key == "default_context_max":
		return "Context"
	case strings.HasPrefix(key, "key_"):
		return "Tmux keys"
	case strings.HasPrefix(key, "notify_"):
		return "Notifications"
	}
	return "General"
}

// servewebKind says what control a key gets on the page, from its default
// value (the registry has no kinds): a bool, a fixed set, a number or a
// duration. Anything else, and every key the page must not change, is "".
func servewebKind(key string) (string, []string) {
	if servewebHiddenValue[key] || settingsNoEdit[key] || strings.HasPrefix(key, "serve.") {
		return "", nil
	}
	if c, ok := servewebChoices[key]; ok {
		return "choice", c
	}
	dv, ok := config.Get(config.Default(), key)
	if !ok {
		return "", nil
	}
	if _, err := strconv.ParseFloat(dv, 64); err == nil || dv == "off" {
		return "number", nil
	}
	if dv == "true" || dv == "false" {
		return "bool", []string{"true", "false"}
	}
	if _, err := time.ParseDuration(dv); err == nil {
		return "duration", nil
	}
	return "", nil
}

// webSettingsDisplayKeys only change how the viewer sees the pages, so they apply at once (MIT-552) with no confirm step.
var webSettingsDisplayKeys = map[string]bool{"web.palette": true, "web.theme": true}

const webSettingsSkills = "skills" // the slug of the per-project skills category

func webSettingSlug(name string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(name)), "-")
}

// webSettingsGroups lists the keys under their headings, each heading where its first key falls.
func webSettingsGroups(keys []string, byKey map[string]webSettingRow) []webSettingGroup {
	var groups []webSettingGroup
	index := map[string]int{}
	for _, k := range keys {
		name := webSettingGroupName(k)
		i, ok := index[name]
		if !ok {
			i = len(groups)
			index[name] = i
			groups = append(groups, webSettingGroup{Name: name})
		}
		groups[i].Rows = append(groups[i].Rows, byKey[k])
	}
	return groups
}

// webSettings is the two-column page: ?cat= picks the category on the right (the first when absent or
// unknown); ?q= lists every match across the categories instead, best match first.
func webSettings(w *serveWeb, c *webCtx) (any, error) {
	rows, err := settingsSource{}.Rows(c.Ctx)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(c.Query.Get("q")))
	view := webSettingsView{Query: q, Auto: webAutoRepos(c, w)}
	byKey := map[string]webSettingRow{}
	keys := make([]string, 0, len(rows))
	for _, r := range rows {
		byKey[r.Key] = webSettingRowOf(r, c.Write)
		keys = append(keys, r.Key)
	}
	all := webSettingsGroups(keys, byKey)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Name == "Appearance" && all[j].Name != "Appearance" })
	for _, g := range all {
		view.Cats = append(view.Cats, webSettingCat{Slug: webSettingSlug(g.Name), Name: g.Name})
	}
	if len(view.Auto) > 0 {
		view.Cats = append(view.Cats, webSettingCat{Slug: webSettingsSkills, Name: "Skills"})
	}
	cat := c.Query.Get("cat")
	if !slices.ContainsFunc(view.Cats, func(k webSettingCat) bool { return k.Slug == cat }) && len(view.Cats) > 0 {
		cat = view.Cats[0].Slug
	}
	view.Cat, view.Back = cat, "/settings?cat="+cat
	if q != "" {
		view.Back = "/settings"
		view.search(keys, byKey)
	} else {
		view.browse(all)
	}
	for i := range view.Auto {
		for j := range view.Auto[i].Skills {
			view.Auto[i].Skills[j].Back = view.Back
		}
	}
	for _, g := range view.Groups {
		view.Count += len(g.Rows)
	}
	if id, text, ok := w.heldFor(c.Key, "settings", c.Now); ok {
		view.Held = &webSettingsHeld{ID: id, Text: text}
	}
	return view, nil
}

const webSettingsSkillsTitle = "skills agents run before submitting"

// search lists every match across the categories, best match first, with near misses when there is none.
func (v *webSettingsView) search(keys []string, byKey map[string]webSettingRow) {
	ranked := rankSettingKeys(v.Query, keys, true)
	if len(ranked) == 0 {
		near := rankSettingKeys(v.Query, keys, false)
		for _, k := range near[:min(3, len(near))] {
			v.Suggest = append(v.Suggest, byKey[k])
		}
	}
	v.Groups = webSettingsGroups(ranked, byKey)
	if !strings.Contains(webSettingsSkillsTitle, v.Query) {
		v.Auto = nil
	}
}

// browse shows the chosen category (v.Cat) and marks it in the list.
func (v *webSettingsView) browse(all []webSettingGroup) {
	for i := range v.Cats {
		v.Cats[i].Current = v.Cats[i].Slug == v.Cat
	}
	for _, g := range all {
		if webSettingSlug(g.Name) == v.Cat {
			v.Groups = []webSettingGroup{g}
		}
	}
	if v.Cat != webSettingsSkills {
		v.Auto = nil
	}
}

// webSettingRowOf is one row as the page shows it: a path or command as
// "(set)", and a control only for a key the page may change.
func webSettingRowOf(r ui.SettingRow, write bool) webSettingRow {
	lb, ok := webSettingLabels[r.Key]
	if !ok {
		lb = webSettingLabel{Label: r.Key}
	}
	row := webSettingRow{Key: r.Key, Label: lb.Label, Help: lb.Help, Value: r.Value, Source: r.Source, Refused: r.Refused}
	if servewebHiddenValue[r.Key] { // a path or command under the home directory never leaves the machine
		row.Value = "(set)"
		if r.Source == string(config.SourceDefault) {
			row.Value = "(default)"
		}
	}
	kind, opts := servewebKind(r.Key)
	if kind == "" || !r.Editable || !write {
		return row
	}
	row.Kind, row.Action = kind, "/w/settings/set"
	if webSettingsDisplayKeys[r.Key] {
		row.Action = "/settings/display"
	}
	if r.Source != string(config.SourceDefault) {
		row.Tag = map[string]string{"user": "user file", "repo": "repo file", "flag": "flag"}[r.Source]
		if r.Source == string(config.SourceUser) {
			row.Default, _ = config.Get(config.Default(), r.Key)
		}
	}
	switch kind {
	case "bool":
		row.Checked = r.Value == "true"
	case "choice":
		row.Options = servewebOptions(opts, r.Value)
	default:
		row.Input = r.Value
		if r.Value == "off" {
			row.Input = "0"
		}
	}
	return row
}

func servewebOptions(values []string, current string) []webSettingOption {
	out := make([]webSettingOption, 0, len(values))
	for _, v := range values {
		label := v
		if n, ok := webOptionNames[v]; ok {
			label = n
		}
		out = append(out, webSettingOption{Value: v, Label: label, Selected: v == current})
	}
	return out
}

// webOptionNames are display names for choice values that read badly raw (the palettes and light or dark).
var webOptionNames = map[string]string{
	"system": "Match my Mac", "light": "Light", "dark": "Dark",
	"curia": "Curia", "solarized": "Solarized", "github": "GitHub", "one": "One", "gruvbox": "Gruvbox",
	"catppuccin": "Catppuccin", "tokyonight": "Tokyo Night", "rosepine": "Rosé Pine", "dracula": "Dracula",
}

// webSettingsForm checks that the page may change key to value at all; the
// value's own rules are config set's and are checked where it is applied.
func webSettingsForm(f url.Values) (key, value string, err error) {
	key, value = f.Get("key"), f.Get("value")
	if kind, _ := servewebKind(key); kind == "" {
		return "", "", fmt.Errorf("the page cannot change %s; use curia config set on the machine", key)
	}
	return key, value, nil
}

func webSettingsPrepare(_ *serveWeb, c *webCtx, f url.Values) (string, error) {
	key, value, err := webSettingsForm(f)
	if err != nil {
		return "", err
	}
	path, err := configUserPath()
	if err != nil {
		return "", err
	}
	cur, err := configReadUser(path)
	if err != nil {
		return "", err
	}
	data, err := config.UpdateFile(cur, key, value) // the same check curia config set makes, before anything is held
	if err != nil {
		return "", err
	}
	nv, _ := config.FileValue(data, key)
	old := "(unknown)"
	if rows, rerr := (settingsSource{}).Rows(c.Ctx); rerr == nil {
		for _, r := range rows {
			if r.Key == key {
				old = r.Value
			}
		}
	}
	text := fmt.Sprintf("Set %s from %s to %s", key, old, nv)
	if strings.HasPrefix(key, "agent.") && nv == "true" {
		text += fmt.Sprintf(". Warning: %s lets agents %s in every repository without its own agent.repos setting.",
			key, strings.TrimPrefix(key, "agent."))
	}
	return text, nil
}

func webSettingsRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	key, value, err := webSettingsForm(f)
	if err != nil {
		return "", err
	}
	return settingsSource{st: w.Store}.Set(c.Ctx, key, value)
}

// settingsDisplay applies web.palette or web.theme at once: a change of the viewer's own display needs no
// confirm page (the View menu does the same). It returns the failure line, "" on success.
func (w *serveWeb) settingsDisplay(ctx context.Context, f url.Values) string {
	key := f.Get("key")
	if !webSettingsDisplayKeys[key] {
		return "not changed: only the palette and theme apply at once"
	}
	if _, err := (settingsSource{st: w.Store}).Set(ctx, key, f.Get("value")); err != nil {
		return servewebText("not changed: "+err.Error(), 300)
	}
	return ""
}
