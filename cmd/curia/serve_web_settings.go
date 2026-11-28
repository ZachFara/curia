package main

import "github.com/ZachFara/curia/internal/config"

func init() {
	registerWebScreen(webScreen{
		Name: "settings", Path: "/settings", Title: "Settings", Order: 80, Tmpl: webTmpl("settings"),
		Page: webSettings, Panels: map[string]webData{"main": webSettings},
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
