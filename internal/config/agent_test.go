package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentDefaults(t *testing.T) {
	a := Default().Agent
	if !a.CreateTask || !a.EditTask {
		t.Error("create_task and edit_task default on")
	}
	if a.MarkReady || a.Spawn || a.Pause || a.Resume || a.Clean || a.ApproveMerge || a.Push || a.AnswerTicket {
		t.Errorf("everything else defaults off: %+v", a)
	}
}

// projectOpts is a repository whose user file turns spawn and push on for it.
func projectOpts(t *testing.T) Options {
	t.Helper()
	o := layerRepo(t, "[agent]\nspawn = false\n", "")
	writeUser(t, o.UserPath, "[agent]\nspawn = false\n[agent.repos."+quote(o.RepoRoot)+"]\nspawn = true\npush = true\n")
	return o
}

func TestAgentProjectOverride(t *testing.T) {
	c, rep, err := Resolve(projectOpts(t))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Agent.Spawn || !c.Agent.Push || c.Agent.Clean {
		t.Errorf("project override not applied: %+v", c.Agent)
	}
	if rep.Sources["agent.spawn"] != SourceProject || rep.Sources["agent.push"] != SourceProject || rep.Sources["agent.clean"] != SourceDefault {
		t.Errorf("sources: %v", rep.Sources)
	}
}

func TestAgentRepoFileOnlyTightens(t *testing.T) {
	o := projectOpts(t)
	root := o.RepoRoot
	writeRepo(t, root, "[agent]\npush = false\nclean = true\n[agent.repos]\nx = 1\n")
	c, rep, _ := Resolve(o)
	if c.Agent.Push || c.Agent.Clean || !c.Agent.Spawn {
		t.Errorf("repo file: %+v", c.Agent)
	}
	if rep.Sources["agent.push"] != SourceRepo || !refused(rep, "agent.clean") {
		t.Errorf("want push from repo and clean refused: %v %v", rep.Sources["agent.push"], rep.Refused)
	}
	if refused(rep, "agent.repos") == false {
		t.Error("repo file must not touch agent.repos")
	}

	// another repository gets the global values
	o.RepoRoot = t.TempDir()
	if c, _, _ = Resolve(o); c.Agent.Spawn || c.Agent.Push {
		t.Errorf("override leaked to another repository: %+v", c.Agent)
	}
}

func TestAgentReposValidation(t *testing.T) {
	for _, bad := range []string{
		"[agent.repos.\"relative/path\"]\nspawn = true\n",
		"[agent.repos.\"/a\"]\nlaunch = true\n",
	} {
		if err := ValidateUser([]byte(bad)); err == nil || !strings.Contains(err.Error(), "agent.repos") {
			t.Errorf("%q: want an agent.repos error, got %v", bad, err)
		}
	}
	if err := ValidateUser([]byte("[agent.repos.\"/a\"]\nspawn = true\n")); err != nil {
		t.Error(err)
	}
}

func quote(s string) string { return `"` + s + `"` }

func writeUser(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeRepo(t *testing.T, root, s string) {
	t.Helper()
	writeUser(t, filepath.Join(root, ".curia", "config.toml"), s)
}
