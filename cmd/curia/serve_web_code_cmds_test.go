package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCodeCommandsPlugins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CODE_PLUGIN_DIRS", "")
	on, off, dev := filepath.Join(home, "on"), filepath.Join(home, "off"), filepath.Join(home, "dev")
	writeFile(t, filepath.Join(on, "skills", "plan", "SKILL.md"), "---\ndescription: make a plan\n---\n")
	writeFile(t, filepath.Join(on, "commands", "go.md"), "description: go now\n")
	writeFile(t, filepath.Join(off, "commands", "nope.md"), "")
	writeFile(t, filepath.Join(dev, "commands", "report.md"), "description: a report\n")
	writeFile(t, filepath.Join(dev, ".claude-plugin", "plugin.json"), `{"name":"cost-lens"}`)
	writeFile(t, filepath.Join(home, ".claude", "plugins", "installed_plugins.json"),
		`{"plugins":{"sp@m":[{"installPath":"`+on+`"}],"x@m":[{"installPath":"`+off+`"}]}}`)
	writeFile(t, filepath.Join(home, ".claude", "settings.json"),
		`{"enabledPlugins":{"sp@m":true,"x@m":false},"env":{"CLAUDE_CODE_PLUGIN_DIRS":"~/dev"}}`)

	got := map[string]string{}
	for _, c := range codeCommands(model.Session{}) {
		got[c.Name] = c.Desc
	}
	for name, desc := range map[string]string{"sp:plan": "make a plan", "sp:go": "go now", "cost-lens:report": "a report"} {
		if got[name] != desc {
			t.Errorf("%s = %q, want %q", name, got[name], desc)
		}
	}
	if _, ok := got["x:nope"]; ok {
		t.Error("disabled plugin listed")
	}
}

func TestCodeCommandsHookRegistrations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "plugin")
	t.Setenv("CLAUDE_CODE_PLUGIN_DIRS", dir)
	writeFile(t, filepath.Join(dir, "hooks", "register.tsx"), `
    await $.command.register({
      name: 'cost-lens',
      description: 'Show where Claude Code tokens and dollars go',
      argumentHint: '[band]',
    })
    await $.command.register({ name: "two", description: "double quoted" })
`)
	writeFile(t, filepath.Join(dir, "hooks", "notes.txt"), `command.register({ name: 'skip', description: 'not a hook file' })`)

	got := map[string]string{}
	for _, c := range codeCommands(model.Session{}) {
		got[c.Name] = c.Desc
	}
	want := map[string]string{"cost-lens": "Show where Claude Code tokens and dollars go", "two": "double quoted"}
	for name, desc := range want {
		if got[name] != desc {
			t.Errorf("%s = %q, want %q", name, got[name], desc)
		}
	}
	if _, ok := got["skip"]; ok {
		t.Error("non-hook file scanned")
	}
}
