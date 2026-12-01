package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/ui"
)

func init() {
	registerWebScreen(webScreen{
		Name: "settings", Path: "/settings", Title: "Settings", Order: 80, Tmpl: webTmpl("settings"),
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
}

type webSettingGroup struct {
	Name string
	Rows []webSettingRow
}

// webSettingsView is the panel's data: the groups, the row count and the search text.
type webSettingsView struct {
	Groups []webSettingGroup
	Count  int
	Query  string
	Auto   []webAutoRepo // the per-project skill switches (MIT-511)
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

// webSettings lists the rows grouped under their headings, keeping only the
// rows whose key or label contains the ?q= text (case-insensitive).
func webSettings(w *serveWeb, c *webCtx) (any, error) {
	rows, err := settingsSource{}.Rows(c.Ctx)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(c.Query.Get("q")))
	view := webSettingsView{Query: q}
	index := map[string]int{}
	for _, r := range rows {
		row := webSettingRowOf(r, c.Write)
		if q != "" && !strings.Contains(strings.ToLower(row.Key+" "+row.Label), q) {
			continue
		}
		name := webSettingGroupName(r.Key)
		i, ok := index[name]
		if !ok {
			i = len(view.Groups)
			index[name] = i
			view.Groups = append(view.Groups, webSettingGroup{Name: name})
		}
		view.Groups[i].Rows = append(view.Groups[i].Rows, row)
		view.Count++
	}
	view.Auto = webAutoRepos(c, w)
	return view, nil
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
	row.Kind = kind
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
		out = append(out, webSettingOption{Value: v, Label: v, Selected: v == current})
	}
	return out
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
