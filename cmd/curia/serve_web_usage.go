package main

import "bytes"

func init() {
	registerWebScreen(webScreen{
		Name: "usage", Path: "/usage", Title: "Usage", Order: 55, Tmpl: webTmpl("usage"), // W5 replaces this with /charts
		Page: webUsage, Panels: map[string]webData{"main": webUsage},
	})
}

func webUsage(w *serveWeb, c *webCtx) (any, error) {
	rep, err := usageBuild(c.Ctx, w.Store, c.Now)
	var buf bytes.Buffer
	if err == nil {
		err = usagePrint(&buf, rep, c.Now)
	}
	return buf.String(), err
}
