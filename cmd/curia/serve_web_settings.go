package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/ZachFara/curia/internal/config"
)

func init() {
	registerWebScreen(webScreen{
		Name: "settings", Path: "/settings", Title: "Settings", Order: 80, Tmpl: webTmpl("settings"),
		Page: webSettings, Panels: map[string]webData{"main": webSettings},
		Writes: map[string]webWrite{"set": {Prepare: webSettingsPrepare, Run: webSettingsRun}},
	})
}

// servewebHiddenValue are the keys whose value is a path or a command: the
// config registry has no kind for a key, so they are listed here.
var servewebHiddenValue = map[string]bool{
	"db_path": true, "log_path": true, "obsidian.dir": true, "editor": true, "costlens.analyzer": true,
}

func webSettings(_ *serveWeb, c *webCtx) (any, error) {
	rows, err := settingsSource{}.Rows(c.Ctx)
	for i, r := range rows {
		if servewebHiddenValue[r.Key] { // a path or command under the home directory never leaves the machine
			rows[i].Value = "(set)"
			if r.Source == string(config.SourceDefault) {
				rows[i].Value = "(default)"
			}
		}
	}
	return rows, err
}

// Only the board's display toggles can be changed from the page: they carry no authority.
func webSettingsForm(f url.Values) (key, value string, err error) {
	key, value = f.Get("key"), f.Get("value")
	if !strings.HasPrefix(key, "web.board.") || (value != "true" && value != "false") {
		return "", "", errors.New("the page changes only the web.board toggles, to true or false")
	}
	return key, value, nil
}

func webSettingsPrepare(_ *serveWeb, _ *webCtx, f url.Values) (string, error) {
	key, value, err := webSettingsForm(f)
	return fmt.Sprintf("Set %s to %s", key, value), err
}

func webSettingsRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	key, value, err := webSettingsForm(f)
	if err != nil {
		return "", err
	}
	return settingsSource{st: w.Store}.Set(c.Ctx, key, value)
}
