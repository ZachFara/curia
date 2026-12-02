package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/config"
)

// Tests of the settings page's controls (owner, 2026-11-29): a select for a
// bool or a fixed-set key, an input for a number or duration, held until
// confirmed, validated by the same path as curia config set.

var webSettingsSelect = regexp.MustCompile(`<select name="value"`)

// webSettingsRowOf is one key's row of the page.
func webSettingsRowOf(page, key string) string {
	return regexp.MustCompile(`(?s)<li class="srow" data-key="` + regexp.QuoteMeta(key) + `">.*?</li>`).FindString(page)
}

func TestServewebSettingsBoolRowHasToggle(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	b := servewebGet(t, f, cookie, "/settings?cat=web-board")
	row := webSettingsRowOf(b, "web.board.cost")
	if row == "" || webSettingsSelect.MatchString(row) || !strings.Contains(row, `role="switch"`) {
		t.Errorf("web.board.cost row lacks a switch: %q", row)
	}
	num := webSettingsRowOf(servewebGet(t, f, cookie, "/settings?cat=retries"), "agent_retry.backoff")
	if !strings.Contains(num, `<input type="text" name="value"`) {
		t.Errorf("a duration row has no input: %q", num)
	}
	if !strings.Contains(b, "<h2>Web board</h2>") {
		t.Error("settings are not grouped by plain section name")
	}
}

func TestServewebSettingsEveryKeyHasLabel(t *testing.T) {
	for _, k := range config.Keys() {
		if _, ok := webSettingLabels[k]; !ok {
			t.Errorf("%s has no label in serve_web_settings_labels.go", k)
		}
	}
	for k := range webSettingLabels {
		if _, ok := config.Get(config.Default(), k); !ok {
			t.Errorf("label entry %s names no config key", k)
		}
	}
}

func TestServewebSettingsLabelAndHelpShown(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	b := servewebGet(t, f, cookie, "/settings?cat=agent-permissions")
	if !strings.Contains(b, "<b>Agents may answer decision tickets</b>") || !strings.Contains(b, "Off by default.") {
		t.Error("agent.answer_ticket shows no plain label and help")
	}
	if !strings.Contains(b, "<h2>Agent permissions</h2>") || !strings.Contains(b, `>Retries</a>`) {
		t.Error("groups have no plain headings")
	}
}

func TestServewebSettingsSearchFilters(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	b := servewebGet(t, f, cookie, "/settings?q=backoff")
	if !strings.Contains(b, "<small>agent_retry.backoff</small>") || strings.Contains(b, "<small>web.board.cost</small>") {
		t.Error("?q=backoff does not keep only the matching rows")
	}
	if !strings.Contains(b, `q=backoff"`) {
		t.Error("the panel refresh drops the search") // it reverted to all rows a few seconds after a search
	}
	if p := servewebGet(t, f, cookie, "/p/settings/main?q=backoff"); strings.Contains(p, "<small>web.board.cost</small>") {
		t.Error("the panel ignores ?q")
	}
}

func TestServewebSettingsReadOnlyWithoutWrite(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	if b := servewebGet(t, f, cookie, "/settings"); strings.Contains(b, "<select") || strings.Contains(b, `action="/w/settings/set"`) {
		t.Error("the settings page has controls with serve.web_write off")
	}
}

func TestServewebSettingsNoControlForServeHiddenOrText(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	b := servewebGet(t, f, cookie, "/settings")
	for _, key := range []string{"serve.web", "serve.listen", "editor", "ntfy.url", "linear.url", "cairn.cli", "routing.auto_send", "ntfy.devices", "key_dashboard"} {
		if strings.Contains(b, `name="key" value="`+key+`"`) {
			t.Errorf("%s has a control", key)
		}
	}
	tok := f.csrf(cookie)
	for _, key := range []string{"serve.web_write", "serve.listen", "ntfy.url", "editor", "key_dashboard"} {
		if r := f.post("/w/settings/set", cookie, tok, url.Values{"key": {key}, "value": {"true"}}); r.StatusCode != http.StatusSeeOther {
			t.Errorf("a forged change to %s was held: %d", key, r.StatusCode)
		}
	}
}

func TestServewebSettingsHeldChangeConfirms(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	r := f.post("/w/settings/set", cookie, tok, url.Values{"key": {"tasks.agent_filed.level"}, "value": {"ready"}})
	if r.StatusCode != http.StatusOK || !strings.Contains(r.body, "from backlog to ready") {
		t.Fatalf("prepare = %d %q, want the old and new value on the confirm step", r.StatusCode, r.body)
	}
	path, err := configUserPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); err == nil {
		t.Fatal("the file was written before the confirm")
	}
	id := heldID.FindStringSubmatch(r.body)[1]
	if c := f.post("/w/confirm", cookie, tok, url.Values{"id": {id}}); c.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirm = %d", c.StatusCode)
	}
	if b, err := os.ReadFile(filepath.Clean(path)); err != nil || !strings.Contains(string(b), `level = "ready"`) {
		t.Errorf("the change was not applied: %v %q", err, b)
	}
}

func TestServewebSettingsInvalidValueRefused(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	r := f.post("/w/settings/set", cookie, tok, url.Values{"key": {"tasks.agent_filed.level"}, "value": {"never"}})
	if r.StatusCode != http.StatusSeeOther {
		t.Fatalf("an invalid value was held: %d", r.StatusCode)
	}
	if b := servewebGet(t, f, cookie, "/settings"); !strings.Contains(b, "must be off, backlog or ready") {
		t.Error("the config set refusal is not shown")
	}
}

func TestServewebSettingsAgentTurnOnWarns(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	r := f.post("/w/settings/set", cookie, tok, url.Values{"key": {"agent.push"}, "value": {"true"}})
	if r.StatusCode != http.StatusOK || !strings.Contains(r.body, "Warning") || !strings.Contains(r.body, "agent.push") {
		t.Errorf("turning agent.push on shows no warning: %d %q", r.StatusCode, r.body)
	}
}

func TestServewebSettingsCategorySelection(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	b := servewebGet(t, f, cookie, "/settings")
	if !strings.Contains(b, `<a href="/settings?cat=appearance" aria-current="page">Appearance</a>`) || webSettingsRowOf(b, "web.palette") == "" {
		t.Error("the first category is not Appearance with the palette row")
	}
	b = servewebGet(t, f, cookie, "/settings?cat=retries")
	if webSettingsRowOf(b, "agent_retry.backoff") == "" || webSettingsRowOf(b, "web.palette") != "" || !strings.Contains(b, `href="/settings?cat=retries" aria-current="page"`) {
		t.Error("?cat=retries does not show only that category, highlighted")
	}
	if b = servewebGet(t, f, cookie, "/settings?cat=nonsense"); webSettingsRowOf(b, "web.palette") == "" {
		t.Error("an unknown ?cat= does not fall back to the first category")
	}
}

// web.palette and web.theme only change the viewer's display: no confirm page.
func TestServewebSettingsPaletteAppliesAtOnce(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	r := f.post("/settings/display", cookie, tok, url.Values{"key": {"web.palette"}, "value": {config.WebPalettes[1]}})
	if r.StatusCode != http.StatusSeeOther || strings.Contains(r.body, "Confirm before it happens") {
		t.Fatalf("display change = %d %q, want a redirect with no confirm", r.StatusCode, r.body)
	}
	if b := servewebGet(t, f, cookie, "/settings"); !strings.Contains(b, `data-palette="`+config.WebPalettes[1]+`"`) {
		t.Error("the palette was not applied")
	}
	r = f.post("/settings/display", cookie, tok, url.Values{"key": {"agent.push"}, "value": {"true"}})
	if b := servewebGet(t, f, cookie, "/settings?cat=agent-permissions"); r.StatusCode != http.StatusSeeOther || strings.Contains(webSettingsRowOf(b, "agent.push"), `aria-checked="true"`) {
		t.Error("a non-display key was applied at once")
	}
}

func TestServewebSettingsInlineConfirm(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	tok := f.csrf(cookie)
	back := "/settings?cat=tasks"
	r := f.post("/w/settings/set", cookie, tok, url.Values{"key": {"tasks.agent_filed.level"}, "value": {"ready"}, "inline": {"1"}, "back": {back}})
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != back {
		t.Fatalf("inline set = %d to %q", r.StatusCode, r.Header.Get("Location"))
	}
	b := servewebGet(t, f, cookie, back)
	if !strings.Contains(b, "from backlog to ready") || !strings.Contains(b, `action="/w/cancel"`) {
		t.Fatalf("no inline confirm on the page: %q", b)
	}
	id := heldID.FindStringSubmatch(b)
	if id == nil {
		t.Fatal("no held id on the page")
	}
	if c := f.post("/w/cancel", cookie, tok, url.Values{"id": {id[1]}}); c.StatusCode != http.StatusSeeOther {
		t.Fatalf("cancel = %d", c.StatusCode)
	}
	if b = servewebGet(t, f, cookie, back); strings.Contains(b, "from backlog to ready") {
		t.Error("the held change is still shown after Cancel")
	}
}
