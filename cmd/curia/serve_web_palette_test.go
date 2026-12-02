package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/config"
)

func TestServewebPaletteSettingSetsHTMLAttribute(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	dir := filepath.Join(f.home, ".config", "curia")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("[web]\ntheme = \"dark\"\npalette = \"dracula\"\n")
	if b := servewebGet(t, f, cookie, "/settings"); !strings.Contains(b, `data-theme="dark"`) || !strings.Contains(b, `data-palette="dracula"`) || !strings.Contains(b, "<small>web.palette</small>") {
		t.Error("dracula dark: <html> lacks data-theme or data-palette")
	}
	write("[web]\npalette = \"curia\"\n")
	if b := servewebGet(t, f, cookie, "/settings"); strings.Contains(b, "data-palette=") {
		t.Error("curia palette must render no data-palette")
	}
}

func TestThemesCSSHasLightAndDarkPerPalette(t *testing.T) {
	b, err := servewebFiles.ReadFile("webtmpl/themes.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, p := range config.WebPalettes[1:] {
		sel := `:root[data-palette="` + p + `"]`
		for _, want := range []string{sel + "{", sel + `[data-theme="dark"]{`, sel + `:not([data-theme="light"]){`} {
			if !strings.Contains(css, want) {
				t.Errorf("themes.css lacks %s", want)
			}
		}
	}
}
