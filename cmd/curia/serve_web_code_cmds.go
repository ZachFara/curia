package main

import (
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ZachFara/curia/internal/model"
)

type webCodeCmd struct{ Name, Desc string }

// codeBuiltins are Claude Code's own slash commands, as its documentation lists them.
var codeBuiltins = []webCodeCmd{
	{"add-dir", "add a working directory"},
	{"agents", "manage subagents"},
	{"clear", "start a new conversation"},
	{"compact", "summarize the conversation to free context"},
	{"config", "open settings"},
	{"context", "show context usage"},
	{"cost", "show token usage"},
	{"doctor", "check the installation"},
	{"effort", "set the thinking effort"},
	{"export", "export the conversation"},
	{"help", "show help"},
	{"hooks", "manage hooks"},
	{"init", "create a CLAUDE.md"},
	{"mcp", "manage MCP servers"},
	{"memory", "edit memory files"},
	{"model", "choose the model"},
	{"permissions", "manage permission rules"},
	{"pr-comments", "show a pull request's comments"},
	{"resume", "resume a conversation"},
	{"review", "review a pull request"},
	{"rewind", "go back to an earlier point"},
	{"status", "show status"},
	{"terminal-setup", "set up terminal keys"},
	{"vim", "toggle vim mode"},
}

const (
	codeMaxCmds   = 200      // custom commands and skills listed
	codeCmdBytes  = 2048     // read per file
	codeHookBytes = 64 << 10 // read per hook file
)

// codeRegisterRE matches a hook's `command.register({ name: '…', description: '…'`.
// shortcut: a description containing the other quote kind is cut at it, upgrade if a plugin needs it.
var codeRegisterRE = regexp.MustCompile(`command\.register\(\s*\{\s*name:\s*['"]([^'"\n]+)['"]\s*,\s*description:\s*['"]([^'"\n]*)['"]`)

// codeCommands is the built-ins plus the commands and skills this session can
// see: ~/.claude, the repository's .claude and enabled plugins (named
// plugin:name), `commands/*.md` and `skills/*/SKILL.md`. Only the name and the
// description line are read.
func codeCommands(s model.Session) []webCodeCmd {
	out := slices.Clone(codeBuiltins)
	home, _ := os.UserHomeDir()
	n := 0
	scan := func(root, prefix string) {
		add := func(rel, name string) {
			name = prefix + name
			if n++; n > codeMaxCmds || !codeCmdName(name) || slices.ContainsFunc(out, func(c webCodeCmd) bool { return c.Name == name }) {
				return
			}
			out = append(out, webCodeCmd{servewebText(name, 60), servewebText(codeDescription(root, rel), 100)})
		}
		files, _ := filepath.Glob(filepath.Join(root, "commands", "*.md"))
		for _, f := range files {
			add(filepath.Join("commands", filepath.Base(f)), strings.TrimSuffix(filepath.Base(f), ".md"))
		}
		skills, _ := filepath.Glob(filepath.Join(root, "skills", "*", "SKILL.md"))
		for _, f := range skills {
			name := filepath.Base(filepath.Dir(f))
			add(filepath.Join("skills", name, "SKILL.md"), name)
		}
	}
	if home != "" {
		scan(filepath.Join(home, ".claude"), "")
	}
	if s.Repo != "" {
		scan(filepath.Join(s.Repo, ".claude"), "")
	}
	plugins := codePlugins(home, s.Repo)
	for _, name := range slices.Sorted(maps.Keys(plugins)) {
		scan(plugins[name], name+":")
		for _, c := range codeHookCommands(plugins[name]) {
			if !slices.ContainsFunc(out, func(o webCodeCmd) bool { return o.Name == c.Name }) {
				out = append(out, c)
			}
		}
	}
	return out
}

// codeHookCommands are the commands a plugin's hooks register at runtime, listed
// by name without a plugin prefix as Claude Code shows them.
func codeHookCommands(dir string) []webCodeCmd {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	entries, _ := fs.ReadDir(root.FS(), "hooks")
	var out []webCodeCmd
	for _, e := range entries {
		if e.IsDir() || !slices.Contains([]string{".ts", ".tsx", ".js"}, filepath.Ext(e.Name())) {
			continue
		}
		f, err := root.Open(filepath.Join("hooks", e.Name()))
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(f, codeHookBytes))
		_ = f.Close()
		for _, m := range codeRegisterRE.FindAllSubmatch(b, -1) {
			if name := string(m[1]); codeCmdName(name) {
				out = append(out, webCodeCmd{servewebText(name, 60), servewebText(string(m[2]), 100)})
			}
		}
	}
	return out
}

// codePlugins maps plugin name to directory: plugins enabled in the user,
// project and local settings (a later file overrides an earlier one; false
// leaves a plugin out) plus the CLAUDE_CODE_PLUGIN_DIRS directories.
func codePlugins(home, repo string) map[string]string {
	out := map[string]string{}
	if home == "" {
		return out
	}
	enabled := map[string]bool{}
	dirs := os.Getenv("CLAUDE_CODE_PLUGIN_DIRS")
	files := []string{filepath.Join(home, ".claude", "settings.json")}
	if repo != "" {
		files = append(files, filepath.Join(repo, ".claude", "settings.json"), filepath.Join(repo, ".claude", "settings.local.json"))
	}
	for _, f := range files {
		var cfg struct {
			EnabledPlugins map[string]bool   `json:"enabledPlugins"`
			Env            map[string]string `json:"env"`
		}
		if codeReadJSON(filepath.Dir(f), filepath.Base(f), &cfg) {
			maps.Copy(enabled, cfg.EnabledPlugins)
			if dirs == "" {
				dirs = cfg.Env["CLAUDE_CODE_PLUGIN_DIRS"]
			}
		}
	}
	var inst struct {
		Plugins map[string][]struct {
			InstallPath string `json:"installPath"`
		} `json:"plugins"`
	}
	codeReadJSON(filepath.Join(home, ".claude", "plugins"), "installed_plugins.json", &inst)
	for key, on := range enabled {
		if v := inst.Plugins[key]; on && len(v) > 0 {
			name, _, _ := strings.Cut(key, "@")
			out[name] = v[0].InstallPath
		}
	}
	for _, d := range filepath.SplitList(dirs) {
		if rest, ok := strings.CutPrefix(d, "~"); ok {
			d = home + rest
		}
		if filepath.IsAbs(d) {
			out[codePluginName(d)] = d
		}
	}
	return out
}

// codeReadJSON decodes dir/rel into v; a symlink or .. cannot lead out of dir.
func codeReadJSON(dir, rel string, v any) bool {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	b, err := root.ReadFile(rel)
	return err == nil && json.Unmarshal(b, v) == nil
}

// codePluginName is the name in the plugin's manifest, else its directory name.
func codePluginName(dir string) string {
	var m struct {
		Name string `json:"name"`
	}
	if codeReadJSON(dir, filepath.Join(".claude-plugin", "plugin.json"), &m) && m.Name != "" {
		return m.Name
	}
	return filepath.Base(dir)
}

func codeCmdName(n string) bool {
	return n != "" && len(n) <= 60 && strings.Trim(n, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_:.") == ""
}

// codeDescription is the `description:` line of a file's front matter.
func codeDescription(dir, rel string) string {
	root, err := os.OpenRoot(dir) // a symlink or .. cannot lead out of dir
	if err != nil {
		return ""
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(rel)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, codeCmdBytes)
	k, _ := f.Read(buf)
	for _, l := range strings.Split(string(buf[:k]), "\n") {
		if d, ok := strings.CutPrefix(strings.TrimSpace(l), "description:"); ok {
			return strings.Trim(strings.TrimSpace(d), `"'`)
		}
	}
	return ""
}
