package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFourSkillsWriteAndRemove(t *testing.T) {
	skills := filepath.Join(t.TempDir(), ".claude", "skills")
	words := map[string][]string{
		"curia-decisions": {"irreversible", "decision ticket"},
		"curia-tasks":     {"file_task", "update_task", "more than one step", "follow-up"},
		"curia-review":    {"submit_review", "complete_task", "pull request"},
		"curia-tmux":      {"tmux", "curia-term-"},
		"curia-plan":      {"file_tasks", "save_project_description", "one question at a time"},
	}
	for _, name := range SkillNames {
		if err := WriteNamedSkill(skills, name); err != nil {
			t.Fatal(err)
		}
		b := readFile(t, NamedSkillPath(skills, name))
		desc := strings.SplitN(b, "\n", 4)[2]
		if !strings.Contains(b, "\n"+skillMarker+"\n") || !strings.HasPrefix(desc, "description: ") || !strings.Contains(b, "name: "+name+"\n") {
			t.Errorf("%s: marker, name or description missing", name)
		}
		for _, w := range words[name] {
			if !strings.Contains(desc, w) && !strings.Contains(b, w) {
				t.Errorf("%s lacks %q", name, w)
			}
		}
		if n := strings.Count(b, "\n"); n > 40 && name != skillName {
			t.Errorf("%s is %d lines, want under 40", name, n)
		}
	}
	for _, name := range SkillNames {
		if err := RemoveNamedSkill(skills, name); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Dir(NamedSkillPath(skills, name))); !os.IsNotExist(err) {
			t.Errorf("%s dir still there: %v", name, err)
		}
	}
}

func TestLegacyCuriaSkillRemovedOnlyWhenOurs(t *testing.T) {
	skills := filepath.Join(t.TempDir(), "skills")
	path := NamedSkillPath(skills, legacySkillName)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "mine\n")
	if err := RemoveLegacySkill(skills); !errors.Is(err, ErrForeignSkill) {
		t.Errorf("RemoveLegacySkill foreign = %v, want ErrForeignSkill", err)
	}
	if got := readFile(t, path); got != "mine\n" {
		t.Errorf("foreign file changed: %q", got)
	}
	writeFile(t, path, "---\nname: curia\n---\n"+skillMarker+"\n")
	if err := RemoveLegacySkill(skills); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("managed old skill still there: %v", err)
	}
}
