package main

import (
	"os"
	"path/filepath"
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
	codeMaxCmds  = 200  // custom commands and skills listed
	codeCmdBytes = 2048 // read per file
)

// codeCommands is the built-ins plus the commands and skills this session can
// see: ~/.claude and the repository's .claude, `commands/*.md` and
// `skills/*/SKILL.md`. Only the name and the description line are read.
func codeCommands(s model.Session) []webCodeCmd {
	out := slices.Clone(codeBuiltins)
	home, _ := os.UserHomeDir()
	var roots []string
	if home != "" {
		roots = append(roots, filepath.Join(home, ".claude"))
	}
	if s.Repo != "" {
		roots = append(roots, filepath.Join(s.Repo, ".claude"))
	}
	n := 0
	add := func(root, rel, name string) {
		if n++; n > codeMaxCmds || !codeCmdName(name) || slices.ContainsFunc(out, func(c webCodeCmd) bool { return c.Name == name }) {
			return
		}
		out = append(out, webCodeCmd{servewebText(name, 60), servewebText(codeDescription(root, rel), 100)})
	}
	for _, r := range roots {
		files, _ := filepath.Glob(filepath.Join(r, "commands", "*.md"))
		for _, f := range files {
			add(r, filepath.Join("commands", filepath.Base(f)), strings.TrimSuffix(filepath.Base(f), ".md"))
		}
		skills, _ := filepath.Glob(filepath.Join(r, "skills", "*", "SKILL.md"))
		for _, f := range skills {
			name := filepath.Base(filepath.Dir(f))
			add(r, filepath.Join("skills", name, "SKILL.md"), name)
		}
	}
	return out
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
