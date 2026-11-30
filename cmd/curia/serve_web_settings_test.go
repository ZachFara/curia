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

var webSettingsSelect = regexp.MustCompile(`<select name="value">`)

func TestServewebSettingsBoolRowHasToggle(t *testing.T) {
	f := servewebWFix(t)
	cookie := f.login(f.device("phone"))
	b := servewebGet(t, f, cookie, "/settings")
	row := regexp.MustCompile(`(?s)<b>Show cost and tokens on board cards</b>.*?</tr>`).FindString(b)
	if row == "" || webSettingsSelect.MatchString(row) || !strings.Contains(row, `<input type="checkbox" name="value"`) {
		t.Errorf("web.board.cost row lacks a checkbox toggle: %q", row)
	}
	num := regexp.MustCompile(`(?s)<small>agent_retry\.backoff</small>.*?</tr>`).FindString(b)
	if !strings.Contains(num, `<input type="text" name="value"`) {
		t.Errorf("a duration row has no input: %q", num)
	}
	if !strings.Contains(b, "<h3>Web board</h3>") {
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
	b := servewebGet(t, f, cookie, "/settings")
	if !strings.Contains(b, "<b>Agents may answer decision tickets</b>") || !strings.Contains(b, "Off by default.") {
		t.Error("agent.answer_ticket shows no plain label and help")
	}
	if !strings.Contains(b, "<h3>Retries</h3>") || !strings.Contains(b, "<h3>Agent permissions</h3>") {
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
