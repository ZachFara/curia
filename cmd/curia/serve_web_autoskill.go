package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/store"
)

// MIT-511: the per-project switch under each pinned skill, "Agents run this before
// submitting". It writes review.auto_repos for that repository in the user file, as the
// Settings screen's other writes do (held, one revision per change). The Review page and
// the Settings page both post to /w/settings/autoskill.

// webAutoRepo is one project with its pinned skills' switches.
type webAutoRepo struct {
	Repo   string
	Skills []webAutoSwitch
}

// autoRepos lists the projects Curia knows (task repositories and repositories already
// in review.auto_repos) with each pinned skill's switch; a config or store failure lists none.
// The web page and the dashboard's settings view both read it.
func autoRepos(ctx context.Context, st *store.Store) []webAutoRepo {
	cfg, err := loadConfig()
	if err != nil || len(cfg.Review.PinnedSkills) == 0 {
		return nil
	}
	repos := make([]string, 0, len(cfg.Review.AutoRepos))
	for r := range cfg.Review.AutoRepos {
		repos = append(repos, r)
	}
	if ts, terr := st.ListTasks(ctx, store.TaskFilter{}); terr == nil {
		for _, t := range ts {
			if t.Repo != "" {
				repos = append(repos, t.Repo)
			}
		}
	}
	slices.Sort(repos)
	var out []webAutoRepo
	for _, r := range slices.Compact(repos) {
		row := webAutoRepo{Repo: servewebText(r, 200)}
		for _, s := range cfg.Review.PinnedSkills {
			row.Skills = append(row.Skills, webAutoSwitch{Repo: r, Skill: s, On: slices.Contains(cfg.Review.AutoSkillsFor(r), s)})
		}
		out = append(out, row)
	}
	return out
}

// webAutoRepos is autoRepos with each switch's CSRF token when the page can write.
func webAutoRepos(c *webCtx, w *serveWeb) []webAutoRepo {
	out := autoRepos(c.Ctx, w.Store)
	if !c.Write {
		return out
	}
	for i := range out {
		for j := range out[i].Skills {
			out[i].Skills[j].CSRF = c.CSRF
		}
	}
	return out
}

// webAutoSkillForm checks the form: a pinned skill, a repository path and on or off.
func webAutoSkillForm(f url.Values) (repo, skill string, on bool, err error) {
	repo, skill = f.Get("repo"), f.Get("skill")
	if on, err = strconv.ParseBool(f.Get("on")); err != nil {
		return "", "", false, fmt.Errorf("on must be true or false")
	}
	cfg, err := loadConfig()
	if err != nil {
		return "", "", false, err
	}
	if !slices.Contains(cfg.Review.PinnedSkills, skill) {
		return "", "", false, fmt.Errorf("%s is not a pinned skill", servewebText(skill, 60))
	}
	return repo, skill, on, nil
}

func webAutoSkillPrepare(_ *serveWeb, _ *webCtx, f url.Values) (string, error) {
	repo, skill, on, err := webAutoSkillForm(f)
	if err != nil {
		return "", err
	}
	path, err := configUserPath()
	if err != nil {
		return "", err
	}
	cur, err := configReadUser(path)
	if err != nil {
		return "", err
	}
	if _, err = config.SetAutoSkill(cur, repo, skill, on); err != nil { // the check the write makes, before anything is held
		return "", err
	}
	state := map[bool]string{true: "must run", false: "no longer has to run"}[on]
	return fmt.Sprintf("In %s, agents %s %s in their own sub-agent before submitting a review", servewebText(repo, 200), state, servewebText(skill, 60)), nil
}

func webAutoSkillRun(w *serveWeb, c *webCtx, f url.Values) (string, error) {
	repo, skill, on, err := webAutoSkillForm(f)
	if err != nil {
		return "", err
	}
	return autoSkillWrite(c.Ctx, w.Store, repo, skill, on, "dashboard")
}

// autoSkillWrite sets one switch in the user file (held and revisioned like the Settings
// screen's other writes) and returns the line to show; the skill must be pinned.
func autoSkillWrite(ctx context.Context, st *store.Store, repo, skill string, on bool, actor string) (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	if !slices.Contains(cfg.Review.PinnedSkills, skill) {
		return "", fmt.Errorf("%s is not a pinned skill", servewebText(skill, 60))
	}
	path, err := configUserPath()
	if err != nil {
		return "", err
	}
	if err = configSync(ctx, st, path); err != nil {
		return "", err
	}
	cur, err := configReadUser(path)
	if err != nil {
		return "", err
	}
	data, err := config.SetAutoSkill(cur, repo, skill, on)
	if err != nil {
		return "", err
	}
	n, err := configWrite(ctx, st, path, data, store.ConfigRevision{Actor: actor, Key: "review.auto_repos", New: repo + " " + skill + " " + strconv.FormatBool(on)})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s for %s (revision %d)", skill, map[bool]string{true: "on", false: "off"}[on], servewebText(repo, 200), n), nil
}
