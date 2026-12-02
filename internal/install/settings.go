// Package install registers Curia's hooks (and, on request, its MCP tool
// rules) in the user's Claude Code settings, adds the tmux snippet to the
// user's tmux configuration, writes the decisions skill and registers the
// curia MCP server through the claude CLI. These files are owned by the user,
// so every edit preserves what Curia did not add, and Claude Code's own
// config JSON is only ever read.
package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/config"
)

// hookEvents are the Claude Code hook names Curia registers for.
var hookEvents = []string{
	"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse",
	"Notification", "Stop", "SubagentStop", "SessionEnd", "PostToolUseFailure", "StopFailure",
	"PermissionRequest",
}

// Hooks adds Curia's hook entry for each event to the settings file at
// settingsPath, creating the file if it is missing. Entries already there are
// kept and a second call changes nothing. Before rewriting an existing file it
// copies the file to settingsPath+".bak.<unix seconds of now>". A file that is
// not valid JSON, or whose hooks have an unexpected shape, is left untouched
// and an error is returned.
func Hooks(settingsPath, bin string, now time.Time) error {
	settingsPath = filepath.Clean(settingsPath)
	raw, settings, err := loadSettings(settingsPath)
	if err != nil {
		return err
	}
	hooks, err := hooksMap(settings)
	if err != nil {
		return fmt.Errorf("%s: %w", settingsPath, err)
	}
	if hooks == nil {
		hooks = map[string]any{}
	}
	changed := false
	for _, ev := range hookEvents {
		entries, err := eventList(hooks, ev)
		if err != nil {
			return fmt.Errorf("%s: %w", settingsPath, err)
		}
		updated, did := withCurrent(entries, bin, ev)
		if !did {
			continue
		}
		hooks[ev] = updated
		changed = true
	}
	if !changed {
		return nil
	}
	settings["hooks"] = hooks
	return saveSettings(settingsPath, raw, settings, now)
}

// withCurrent returns entries with exactly Curia's current hook for event ev
// and none that name another path for this binary, and reports whether that
// changed anything.
func withCurrent(entries []any, bin, ev string) ([]any, bool) {
	current, stale := false, false
	for _, h := range ourHooks(entries, bin) {
		if isCurrent(h, bin) {
			current = true
		} else {
			stale = true
		}
	}
	if current && !stale {
		return entries, false
	}
	if stale {
		entries, _ = withoutMatching(entries, func(h any) bool { return isOurs(h, bin) && !isCurrent(h, bin) })
	}
	if !current {
		entries = append(entries, ourEntry(bin, ev))
	}
	return entries, true
}

// toolRules are the permission rules that let the curia MCP tools run
// without a prompt: the seven, then the eight action tools, which refuse
// unless the user switched their action on (decision 0046).
var toolRules = []string{
	"mcp__curia__search_decisions", "mcp__curia__request_decision",
	"mcp__curia__check_decision", "mcp__curia__withdraw_decision",
	"mcp__curia__check_messages", "mcp__curia__complete_task", "mcp__curia__file_task", "mcp__curia__submit_review", "mcp__curia__update_task", "mcp__curia__file_tasks", "mcp__curia__save_project_description", "mcp__curia__review_checklist",
	"mcp__curia__mark_ready", "mcp__curia__spawn_task", "mcp__curia__pause_task", "mcp__curia__resume_task",
	"mcp__curia__clean_task", "mcp__curia__approve_review", "mcp__curia__push_branch", "mcp__curia__answer_decision",
}

// AllowTools adds each of the curia MCP tool rules that is not already
// in permissions.allow of the settings file at settingsPath, creating the
// file, permissions and allow as needed, in one write with the usual backup.
// When all of them are there it writes nothing. A permissions or allow value of
// an unexpected type is an error and nothing is written.
func AllowTools(settingsPath string, now time.Time) error {
	return addRules(settingsPath, "allow", toolRules, now)
}

// ownFileDenyRules are the permission deny rules for Curia's own files (spec
// F28): Claude Code enforces them itself, so they hold when the hook
// crashes or times out (a hook fails open). An Edit rule covers every file
// edit tool; Bash is not covered by it.
var ownFileDenyRules = []string{
	"Edit(~/.config/curia/**)", "Edit(~/.local/share/curia/**)", "Edit(~/.local/state/curia/**)",
}

// ownFileRules are ownFileDenyRules plus the directories in use: the XDG
// ones (config.XDGDir, as the hook's protected roots resolve them) and each
// of files (a relocated database or log, with its -wal and -shm) that is not
// inside them. A path under home is written "~/...", any other "//abs" (Claude
// Code's absolute form).
func ownFileRules(files []string) []string {
	rules := slices.Clone(ownFileDenyRules)
	home, _ := os.UserHomeDir()
	rule := func(p string) string {
		if rest, ok := strings.CutPrefix(p, home+"/"); ok && home != "" {
			return "Edit(~/" + rest + ")"
		}
		return "Edit(/" + p + ")"
	}
	add := func(r string) {
		if !slices.Contains(rules, r) {
			rules = append(rules, r)
		}
	}
	var dirs []string
	if home != "" {
		for _, x := range [][2]string{{"XDG_CONFIG_HOME", ".config"}, {"XDG_DATA_HOME", ".local/share"}, {"XDG_STATE_HOME", ".local/state"}} {
			d := config.XDGDir(x[0], home, x[1])
			dirs = append(dirs, d+"/")
			add(rule(d + "/**"))
		}
	}
	for _, f := range files {
		f = filepath.Clean(f)
		if !filepath.IsAbs(f) || slices.ContainsFunc(dirs, func(d string) bool { return strings.HasPrefix(f, d) }) {
			continue
		}
		for _, p := range []string{f, f + "-wal", f + "-shm"} {
			add(rule(p))
		}
	}
	return rules
}

// DenyOwnFiles adds the deny rules for Curia's files (ownFileRules: the
// home defaults, the XDG directories in use, and files, a relocated database
// or log path) to permissions.deny of the settings file as AllowTools adds
// its rules: additive, one write with a backup, nothing written when they
// are all there.
func DenyOwnFiles(settingsPath string, now time.Time, files ...string) error {
	return addRules(settingsPath, "deny", ownFileRules(files), now)
}

// addRules adds each of rules missing from permissions[key] of the settings
// file, in one write.
func addRules(settingsPath, key string, rules []string, now time.Time) error {
	settingsPath = filepath.Clean(settingsPath)
	raw, settings, err := loadSettings(settingsPath)
	if err != nil {
		return err
	}
	perms, list, err := ruleList(settings, key)
	if err != nil {
		return fmt.Errorf("%s: %w", settingsPath, err)
	}
	changed := false
	for _, rule := range rules {
		if !slices.Contains(list, any(rule)) {
			list = append(list, rule)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	perms[key] = list
	settings["permissions"] = perms
	return saveSettings(settingsPath, raw, settings, now)
}

// ToolsAllowed reports whether all curia MCP tool rules are already in
// permissions.allow of the settings file at settingsPath. A file that is
// missing, unreadable or of an unexpected shape reports false.
func ToolsAllowed(settingsPath string) bool {
	_, settings, err := loadSettings(filepath.Clean(settingsPath))
	if err != nil {
		return false
	}
	_, allow, err := ruleList(settings, "allow")
	if err != nil {
		return false
	}
	for _, rule := range toolRules {
		if !slices.Contains(allow, any(rule)) {
			return false
		}
	}
	return true
}

// ruleList returns settings["permissions"] and its list under key ("allow"
// or "deny"); an absent one is returned empty and not yet stored in settings.
func ruleList(settings map[string]any, key string) (map[string]any, []any, error) {
	v, present := settings["permissions"]
	if !present {
		return map[string]any{}, nil, nil
	}
	perms, ok := v.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf(`"permissions" must be an object, found %T`, v)
	}
	a, present := perms[key]
	if !present {
		return perms, nil, nil
	}
	list, ok := a.([]any)
	if !ok {
		return nil, nil, fmt.Errorf(`permissions.%s must be an array, found %T`, key, a)
	}
	return perms, list, nil
}

// Unhooks removes the hook commands Curia added, and the curia MCP tool
// rules and the deny rules of ownFileDenyRules whoever added them, from the settings file at settingsPath, in one
// write. Hook entries that became empty are dropped; the allow list is kept
// even when empty, and everything else is kept as it is. A missing file, or
// one with nothing of ours in it, is left alone. Before rewriting it copies
// the file to settingsPath+".bak.<unix seconds>".
func Unhooks(settingsPath, bin string, files ...string) error {
	settingsPath = filepath.Clean(settingsPath)
	raw, settings, err := loadSettings(settingsPath)
	if err != nil {
		return err
	}
	if raw == nil {
		return nil
	}
	hooksChanged, err := removeOurHooks(settings, bin)
	if err != nil {
		return fmt.Errorf("%s: %w", settingsPath, err)
	}
	rulesChanged, err := removeRules(settings, "allow", toolRules)
	if err != nil {
		return fmt.Errorf("%s: %w", settingsPath, err)
	}
	deniesChanged, err := removeRules(settings, "deny", ownFileRules(files))
	if err != nil {
		return fmt.Errorf("%s: %w", settingsPath, err)
	}
	rulesChanged = rulesChanged || deniesChanged
	if !hooksChanged && !rulesChanged {
		return nil
	}
	return saveSettings(settingsPath, raw, settings, time.Now())
}

// removeOurHooks drops Curia's hook commands for bin from settings, and the
// hooks object if that empties it, and reports whether it changed anything.
func removeOurHooks(settings map[string]any, bin string) (bool, error) {
	hooks, err := hooksMap(settings)
	if err != nil {
		return false, err
	}
	changed := false
	for _, ev := range hookEvents {
		entries, err := eventList(hooks, ev)
		if err != nil {
			return false, err
		}
		kept, removed := withoutOurs(entries, bin)
		if !removed {
			continue
		}
		changed = true
		if len(kept) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = kept
		}
	}
	if changed && len(hooks) == 0 {
		delete(settings, "hooks")
	}
	return changed, nil
}

// removeRules drops rules from permissions[key] and reports whether it
// removed any.
func removeRules(settings map[string]any, key string, rules []string) (bool, error) {
	perms, list, err := ruleList(settings, key)
	if err != nil {
		return false, err
	}
	kept := make([]any, 0, len(list))
	for _, rule := range list {
		if s, ok := rule.(string); !ok || !slices.Contains(rules, s) {
			kept = append(kept, rule)
		}
	}
	if len(kept) == len(list) {
		return false, nil
	}
	perms[key] = kept
	return true, nil
}

// loadSettings reads and decodes the settings file. A missing file yields nil
// raw bytes and an empty settings map. Numbers decode as json.Number so large
// integers survive the round trip.
func loadSettings(path string) ([]byte, map[string]any, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, map[string]any{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var settings map[string]any
	if err := dec.Decode(&settings); err != nil {
		return nil, nil, fmt.Errorf("%s: invalid settings JSON: %w", path, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("%s: invalid settings JSON: unexpected content after the object", path)
	}
	if settings == nil {
		return nil, nil, fmt.Errorf("%s: settings must be a JSON object", path)
	}
	return raw, settings, nil
}

// hooksMap returns settings["hooks"], or nil when absent.
func hooksMap(settings map[string]any) (map[string]any, error) {
	v, present := settings["hooks"]
	if !present {
		return nil, nil
	}
	hooks, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf(`"hooks" must be an object, found %T`, v)
	}
	return hooks, nil
}

// eventList returns hooks[event], or nil when absent.
func eventList(hooks map[string]any, event string) ([]any, error) {
	v, present := hooks[event]
	if !present {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("hooks.%s must be an array, found %T", event, v)
	}
	return list, nil
}

// hookPrefix is how every hook command of ours for bin starts.
func hookPrefix(bin string) string {
	return shellQuote(bin) + " hook "
}

// shellQuote returns s as one POSIX shell word: unchanged when it holds only
// [A-Za-z0-9_./-], else single-quoted with each ' written as '\”.
func shellQuote(s string) string {
	const safe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_./-"
	if s != "" && strings.Trim(s, safe) == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func ourEntry(bin, event string) map[string]any {
	entry := map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": hookPrefix(bin) + event}},
	}
	if event == "PreToolUse" || event == "PostToolUse" {
		entry["matcher"] = "*"
	}
	return entry
}

// isCurrent reports whether a hook command starts the way ourEntry writes it
// for bin.
func isCurrent(hook any, bin string) bool {
	h, ok := hook.(map[string]any)
	if !ok {
		return false
	}
	cmd, _ := h["command"].(string)
	return strings.HasPrefix(cmd, hookPrefix(bin))
}

// isOurs reports whether a hook command was added by Curia for this binary,
// in the form ourEntry writes it. The command's program is bin, or (Ruling
// 104, extending Ruling 13's "only the current binary path") a path that
// ourBinary accepts, so an upgrade repairs and uninstall removes entries
// written before the binary moved. The command must then be exactly
// "<program> hook <event>" for one of Curia's events.
func isOurs(hook any, bin string) bool {
	if isCurrent(hook, bin) {
		return true
	}
	h, ok := hook.(map[string]any)
	if !ok {
		return false
	}
	cmd, _ := h["command"].(string)
	word, rest, ok := splitCommandWord(cmd)
	event, found := strings.CutPrefix(rest, " hook ")
	return ok && found && slices.Contains(hookEvents, event) && ourBinary(word, bin)
}

// splitCommandWord splits the first shell word off cmd, as shellQuote writes
// it: bare, or single-quoted as shellQuote does. ok is false when
// cmd does not start with such a word.
func splitCommandWord(cmd string) (word, rest string, ok bool) {
	if !strings.HasPrefix(cmd, "'") {
		i := strings.IndexByte(cmd, ' ')
		if i <= 0 {
			return "", "", false
		}
		return cmd[:i], cmd[i:], true
	}
	var b strings.Builder
	i := 1
	for i < len(cmd) {
		switch {
		case strings.HasPrefix(cmd[i:], `'\''`):
			b.WriteByte('\'')
			i += 4
		case cmd[i] == '\'':
			return b.String(), cmd[i+1:], true
		default:
			b.WriteByte(cmd[i])
			i++
		}
	}
	return "", "", false
}

// ourBinary reports whether program, found in an entry an earlier install
// wrote, was Curia's binary: an absolute path that now resolves to the same
// file as bin, or one that no longer exists and is the versioned path of a
// package manager's install (versionedCuria), which an upgrade has since
// replaced. Any other path is not ours, whatever it contains, so an entry
// for /usr/local/bin/curia that does not exist stays the user's.
func ourBinary(program, bin string) bool {
	if !filepath.IsAbs(program) {
		return false
	}
	a, err := os.Stat(filepath.Clean(program))
	if err != nil {
		return errors.Is(err, fs.ErrNotExist) && versionedCuria(program)
	}
	b, err := os.Stat(filepath.Clean(bin))
	return err == nil && os.SameFile(a, b)
}

// versionedVersion matches a directory name that is a version: Homebrew's
// "0.1.0" or "1", or a version manager's "v0.1.0".
var versionedVersion = regexp.MustCompile(`^v?[0-9]`)

// versionedCuria reports whether path is named curia and lies under a
// directory named curia that is followed directly by a version directory,
// as in .../Cellar/curia/0.1.0/bin/curia.
func versionedCuria(path string) bool {
	if filepath.Base(path) != "curia" {
		return false
	}
	parts := strings.Split(filepath.Dir(path), string(filepath.Separator))
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "curia" && versionedVersion.MatchString(parts[i+1]) {
			return true
		}
	}
	return false
}

// ourHooks returns the hook commands in entries that are Curia's for bin.
func ourHooks(entries []any, bin string) []any {
	var found []any
	for _, e := range entries {
		entry, _ := e.(map[string]any)
		inner, _ := entry["hooks"].([]any)
		for _, h := range inner {
			if isOurs(h, bin) {
				found = append(found, h)
			}
		}
	}
	return found
}

// withoutOurs drops Curia's commands from entries, and any entry that held
// nothing else, and reports whether it removed anything.
func withoutOurs(entries []any, bin string) (kept []any, removed bool) {
	return withoutMatching(entries, func(h any) bool { return isOurs(h, bin) })
}

// withoutMatching drops the hook commands for which drop is true, and any
// entry that held nothing else, and reports whether it removed anything.
func withoutMatching(entries []any, drop func(any) bool) (kept []any, removed bool) {
	for _, e := range entries {
		entry, ok := e.(map[string]any)
		inner, isList := entry["hooks"].([]any)
		if !ok || !isList {
			kept = append(kept, e)
			continue
		}
		var rest []any
		for _, h := range inner {
			if drop(h) {
				removed = true
			} else {
				rest = append(rest, h)
			}
		}
		if len(rest) == len(inner) {
			kept = append(kept, e)
		} else if len(rest) > 0 {
			entry["hooks"] = rest
			kept = append(kept, entry)
		}
	}
	return kept, removed
}

// saveSettings backs up the original bytes (when the file existed) and then
// replaces the file through a temporary file in the same directory.
func saveSettings(path string, original []byte, settings map[string]any, now time.Time) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return err
	}
	if original != nil {
		if err := writeBackup(path, original, now); err != nil {
			return fmt.Errorf("back up settings: %w", err)
		}
	}
	return writeAtomic(path, buf.Bytes())
}

// writeBackup stores original beside path as path+".bak.<unix seconds>",
// adding ".1", ".2" and so on when that name is taken. It never overwrites an
// existing backup.
func writeBackup(path string, original []byte, now time.Time) error {
	base := path + ".bak." + strconv.FormatInt(now.Unix(), 10)
	for i := 0; ; i++ {
		name := base
		if i > 0 {
			name += "." + strconv.Itoa(i)
		}
		f, err := os.OpenFile(filepath.Clean(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := f.Write(original); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	}
}

// WriteAtomic is writeAtomic for other packages (the user's config file).
func WriteAtomic(path string, data []byte) error { return writeAtomic(path, data) }

// writeAtomic writes data to path via a temporary file and a rename, creating
// the parent directory if needed. If path is a symlink the write lands on the
// file it points to, so the link survives. A file that exists keeps its
// permission bits; a new one is 0600. The data is synced before the rename.
func writeAtomic(path string, data []byte) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".curia-*") // created 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
