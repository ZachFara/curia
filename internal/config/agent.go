package config

import (
	"fmt"
	"path/filepath"
	"sort"
)

// Agent says which actions an agent may take (decision 0046). Each key is
// one action; the dangerous ones default off. The MCP tools and the CLI
// guards read them per repository (Config.Agent after Resolve).
type Agent struct {
	CreateTask   bool `toml:"create_task"`
	EditTask     bool `toml:"edit_task"`
	Plan         bool `toml:"plan"`
	SubmitReview bool `toml:"submit_review"`
	MarkReady    bool `toml:"mark_ready"`
	Spawn        bool `toml:"spawn"`
	Pause        bool `toml:"pause"`
	Resume       bool `toml:"resume"`
	Clean        bool `toml:"clean"`
	ApproveMerge bool `toml:"approve_merge"`
	Push         bool `toml:"push"`
	AnswerTicket bool `toml:"answer_ticket"`

	// Repos overrides the actions above for one repository, keyed by its
	// absolute root. Only the user file can hold it: a repository file
	// cannot loosen (decision 0039).
	Repos map[string]map[string]bool `toml:"repos"`
}

func defaultAgent() Agent {
	return Agent{CreateTask: true, EditTask: true, Plan: true, SubmitReview: true, Repos: map[string]map[string]bool{}}
}

// field returns the action's switch, or nil for an unknown name.
func (a *Agent) field(action string) *bool {
	return map[string]*bool{
		"create_task": &a.CreateTask, "edit_task": &a.EditTask, "plan": &a.Plan, "submit_review": &a.SubmitReview, "mark_ready": &a.MarkReady,
		"spawn": &a.Spawn, "pause": &a.Pause, "resume": &a.Resume, "clean": &a.Clean,
		"approve_merge": &a.ApproveMerge, "push": &a.Push, "answer_ticket": &a.AnswerTicket,
	}[action]
}

// Allows reports whether the action's switch is on; an unknown action is off.
func (a Agent) Allows(action string) bool {
	p := a.field(action)
	return p != nil && *p
}

func (a Agent) validate() error {
	paths := make([]string, 0, len(a.Repos))
	for p := range a.Repos {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return fmt.Errorf("agent.repos key %q must be a clean absolute repository path", p)
		}
		for act := range a.Repos[p] {
			if a.field(act) == nil {
				return fmt.Errorf("agent.repos.%q: unknown action %q", p, act)
			}
		}
	}
	return nil
}

// applyProject lays the user's override for the repository at root over the
// global switches and marks each one changed. The repository file is applied
// after this, so it can still only tighten.
// shortcut: root is matched as written, with no symlink resolution; upgrade
// if a repository is reached by two paths.
func (c *Config) applyProject(root string, rep *Report) {
	for act, v := range c.Agent.Repos[root] {
		*c.Agent.field(act) = v
		rep.Sources["agent."+act] = SourceProject
	}
}

// AgentFor is the switches that hold for the repository at repo (decision
// 0046): the user file, its table for the repository's root, then the
// repository's own file, which can only turn one off. A config that cannot
// be read turns every switch off.
func AgentFor(userPath, repo string) Agent {
	c, _, err := Resolve(Options{UserPath: userPath, RepoRoot: FindRepoRoot(repo)})
	if err != nil {
		return Agent{}
	}
	return c.Agent
}
