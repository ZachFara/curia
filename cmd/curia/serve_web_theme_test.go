package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServewebThemeSettingSetsHTMLAttribute(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	if b := servewebGet(t, f, cookie, "/settings"); !strings.Contains(b, `<html lang="en">`) || !strings.Contains(b, "<small>web.theme</small>") {
		t.Error("default theme: want a plain <html> and a web.theme row")
	}
	dir := filepath.Join(f.home, ".config", "curia")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, theme := range []string{"dark", "light"} {
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[web]\ntheme = \""+theme+"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if b := servewebGet(t, f, cookie, "/settings"); !strings.Contains(b, `<html lang="en" data-theme="`+theme+`">`) {
			t.Errorf("theme %s: <html> has no data-theme", theme)
		}
	}
}
