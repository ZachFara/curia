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
		Writes: map[string]webWrite{"set": {Prepare: webSettingsPrepare, Run: webSettingsRun}},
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
// "duration" when the page can change it, "" when it is read-only.
type webSettingRow struct {
	Key, Value, Source, Refused string
	Kind                        string
	Options                     []webSettingOption
	Input                       string
}

type webSettingGroup struct {
	Name string
	Rows []webSettingRow
}

// webSettingsView is the panel's data: the groups and the row count.
type webSettingsView struct {
	Groups []webSettingGroup
	Count  int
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

func webSettings(_ *serveWeb, c *webCtx) (any, error) {
	rows, err := settingsSource{}.Rows(c.Ctx)
	if err != nil {
		return nil, err
	}
	view := webSettingsView{Count: len(rows)}
	for _, r := range rows {
		section := "general"
		if s, _, ok := strings.Cut(r.Key, "."); ok {
			section = s
		}
		if n := len(view.Groups); n == 0 || view.Groups[n-1].Name != section {
			view.Groups = append(view.Groups, webSettingGroup{Name: section})
		}
		g := &view.Groups[len(view.Groups)-1]
		g.Rows = append(g.Rows, webSettingRowOf(r, c.Write))
	}
	return view, nil
}

// webSettingRowOf is one row as the page shows it: a path or command as
// "(set)", and a control only for a key the page may change.
func webSettingRowOf(r ui.SettingRow, write bool) webSettingRow {
	row := webSettingRow{Key: r.Key, Value: r.Value, Source: r.Source, Refused: r.Refused}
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
	case "bool", "choice":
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
