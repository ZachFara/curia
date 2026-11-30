package main

import (
	"net/http"
	"strings"
	"testing"
)

// The keyboard handler lives in the one embedded app.js (no inline script under the CSP).
func TestServewebKeyboardNav(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	js := servewebBody(t, f.do(http.MethodGet, "/static/app.js", cookie, nil))
	for _, want := range []string{"keydown", "'j'", "'k'", "'Enter'", "'Escape'", "'?'", "kbd", "history.back"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks the keyboard handler piece %q", want)
		}
	}
	page := servewebBody(t, f.do(http.MethodGet, "/", cookie, nil))
	if !strings.Contains(page, `id="keys"`) || !strings.Contains(page, `id="keyhint"`) {
		t.Errorf("layout lacks the keys hint box or its button")
	}
}
