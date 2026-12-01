package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/deliver"
	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
	"github.com/ZachFara/curia/internal/ui"
)

// skillResult is one session's outcome; Why is "" when the skill was typed, and Task is then the session's task.
type skillResult struct{ Session, Label, Why, Task string }

// skillChoices is the skills to offer: the user's, the plugins' and those of
// the repositories of the live sessions.
func skillChoices(ctx context.Context, st *store.Store) []webSkill {
	home, _ := os.UserHomeDir()
	var repos []string
	if ss, err := st.ListSessions(ctx, store.ListFilter{}); err == nil {
		for _, s := range ss {
			if s.Repo != "" && !slices.Contains(repos, s.Repo) {
				repos = append(repos, s.Repo)
			}
		}
	}
	return skillList(home, repos)
}

// skillSend types text into each session and returns one result per id, in order.
func skillSend(ctx context.Context, st *store.Store, tm tmux.Client, log *slog.Logger, text string, ids []string, now time.Time) []skillResult {
	out := make([]skillResult, len(ids))
	for i, id := range ids {
		out[i] = skillResult{Session: id, Label: id}
		s, found, err := st.GetSession(ctx, id)
		switch {
		case err != nil || !found:
			out[i].Why = "no such session"
			continue
		case !codeLive(s):
			out[i].Why = "ended"
		case s.State == model.StateWaiting || s.State == model.StateNeedsDecision:
			out[i].Why = "waiting on a permission prompt"
		}
		out[i].Label = id + " " + codeLabel(s)
		if out[i].Why == "" {
			if why := deliver.Raw(ctx, st, tm, log, id, text, now); why != "" {
				out[i].Why = servewebText(why, 100)
			}
		}
		if out[i].Why == "" {
			out[i].Task = s.TaskID
		}
	}
	return out
}

// skillRunInfo is one pinned skill's run state, in words; AutoOn is whether agents
// of the task's repo run it before submitting (MIT-511).
type skillRunInfo struct {
	Name, Skill, Text string
	AutoOn            bool
}

// skillRunsOf says for each pinned skill whether the review's session ran it
// after the commit head was made; a git or store failure leaves it empty.
func skillRunsOf(ctx context.Context, st *store.Store, t model.Task, r model.Review, head string, now time.Time) []skillRunInfo {
	cfg, err := loadConfig()
	if err != nil || head == "" || r.SessionID == "" || len(cfg.Review.PinnedSkills) == 0 {
		return nil
	}
	at, err := gitops.CommitTime(ctx, t, head)
	if err != nil {
		return nil
	}
	r.Head = head
	runs, err := review.SkillRuns(ctx, st, r, at, cfg.Review.PinnedSkills)
	if err != nil {
		return nil
	}
	out := make([]skillRunInfo, len(runs))
	for i, run := range runs {
		out[i] = skillRunInfo{Name: servewebText(run.Name, 60), Skill: run.Name, AutoOn: slices.Contains(cfg.Review.AutoSkillsFor(t.Repo), run.Name)}
		switch run.State {
		case review.SkillRan:
			out[i].Text = "ran " + ui.Age(run.At, now) + " ago on " + run.Sha
		case review.SkillRanOlder:
			out[i].Text = "ran on older commit"
		default:
			out[i].Text = "not run"
		}
	}
	return out
}

// webSkill is one skill Claude Code can see: the name typed after "/", the
// first sentence of its description, and where it came from.
type webSkill struct{ Name, Desc, Source string }

const (
	skillMaxListed = 200  // skills listed
	skillFileBytes = 4096 // read per SKILL.md
)

// skillList reads the skills at request time: the user's ~/.claude/skills,
// each repo's .claude/skills, and the skills of the plugins the user's
// settings enable (installed_plugins.json gives the install path; a plugin's
// skills are named plugin:skill). shortcut: plugins enabled only by a
// project's settings are not found, upgrade if that matters. The first of a
// name wins; a SKILL.md is read for its front matter only.
func skillList(home string, repos []string) []webSkill {
	var out []webSkill
	add := func(source, dir, prefix string) {
		files, _ := filepath.Glob(filepath.Join(dir, "*", "SKILL.md"))
		for _, f := range files {
			name, desc := skillMeta(f)
			name = prefix + name
			if codeCmdName(name) && len(out) < skillMaxListed && !slices.ContainsFunc(out, func(s webSkill) bool { return s.Name == name }) {
				out = append(out, webSkill{servewebText(name, 60), servewebText(desc, 160), servewebText(source, 60)})
			}
		}
	}
	add("user", filepath.Join(home, ".claude", "skills"), "")
	for _, r := range repos {
		add("project "+filepath.Base(r), filepath.Join(r, ".claude", "skills"), "")
	}
	for plugin, dir := range skillPlugins(home) {
		add("plugin "+plugin, filepath.Join(dir, "skills"), plugin+":")
	}
	slices.SortFunc(out, func(a, b webSkill) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// skillPlugins maps each enabled plugin's name to its install path.
func skillPlugins(home string) map[string]string {
	var inst struct {
		Plugins map[string][]struct{ InstallPath string }
	}
	var set struct{ EnabledPlugins map[string]bool }
	skillJSON(filepath.Join(home, ".claude"), filepath.Join("plugins", "installed_plugins.json"), &inst)
	skillJSON(filepath.Join(home, ".claude"), "settings.json", &set)
	out := map[string]string{}
	for key, on := range set.EnabledPlugins {
		if v := inst.Plugins[key]; on && len(v) > 0 {
			name, _, _ := strings.Cut(key, "@")
			out[name] = v[0].InstallPath
		}
	}
	return out
}

// skillJSON decodes dir/rel into v; a missing or broken file leaves v empty.
func skillJSON(dir, rel string, v any) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	if f, err := root.Open(rel); err == nil {
		defer func() { _ = f.Close() }()
		_ = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(v)
	}
}

// skillMeta is the name and description's first sentence from a SKILL.md's
// front matter; the name falls back to the directory's.
func skillMeta(path string) (name, desc string) {
	name = filepath.Base(filepath.Dir(path))
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return name, ""
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open("SKILL.md")
	if err != nil {
		return name, ""
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return name, ""
	}
	buf, _ := io.ReadAll(io.LimitReader(f, skillFileBytes))
	lines := strings.Split(string(buf), "\n")
	if strings.TrimSpace(lines[0]) != "---" {
		return name, ""
	}
	for i := 1; i < len(lines) && strings.TrimSpace(lines[i]) != "---"; i++ {
		key, val, _ := strings.Cut(lines[i], ":")
		switch key {
		case "name":
			if v := strings.Trim(strings.TrimSpace(val), `"'`); v != "" {
				name = v
			}
		case "description": // a plain, quoted or folded value, continued on indented lines
			for _, l := range lines[i+1:] {
				if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
					break
				}
				val += " " + l
			}
			desc = skillSentence(strings.TrimLeft(strings.TrimSpace(val), ">|-+ "))
		}
	}
	return name, desc
}

// skillSentence is s up to its first full stop followed by a space (or the end).
func skillSentence(s string) string {
	s = strings.Trim(strings.Join(strings.Fields(s), " "), `"'`)
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}
