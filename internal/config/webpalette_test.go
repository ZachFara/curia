package config

import "testing"

func TestWebPaletteValidation(t *testing.T) {
	if p := Default().Web.Palette; p != "curia" {
		t.Fatalf("default palette = %q", p)
	}
	if c, _, err := Resolve(layerRepo(t, "[web]\npalette = \"dracula\"\n", "")); err != nil || c.Web.Palette != "dracula" {
		t.Fatalf("dracula: %+v, %v", c.Web, err)
	}
	if _, _, err := Resolve(layerRepo(t, "[web]\npalette = \"neon\"\n", "")); err == nil {
		t.Fatal("palette neon accepted")
	}
}
