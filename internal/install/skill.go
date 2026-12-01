package install

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// skillMD is the agent-facing skill that explains Curia's decision tickets.
//
//go:embed skill/SKILL.md
var skillMD []byte

// taskSkills holds the other agent skills, by directory name.
//
//go:embed skill/curia-tasks/SKILL.md skill/curia-review/SKILL.md skill/curia-tmux/SKILL.md skill/curia-plan/SKILL.md
var taskSkills embed.FS

// SkillNames are the skills curia install writes, by directory name.
var SkillNames = []string{"curia-decisions", "curia-tasks", "curia-review", "curia-tmux", "curia-plan"}

// legacySkillName is the combined skill the four replaced.
const legacySkillName = "curia"

// skillMarker is the line that marks a SKILL.md as Curia's own.
const skillMarker = "<!-- curia:managed -->"

// skillName is the skill's directory under the skills directory.
const skillName = "curia-decisions"

// ErrForeignSkill is WriteSkill's and RemoveSkill's error when SKILL.md
// exists without the marker line, so it is not Curia's and is left alone.
var ErrForeignSkill = errors.New("SKILL.md exists and is not Curia's (no " + skillMarker + " line); left alone")

// SkillPath is where WriteSkill puts the curia-decisions skill under skillsDir.
func SkillPath(skillsDir string) string { return skillPath(skillsDir, skillName) }

// NamedSkillPath is where WriteNamedSkill puts the skill name under skillsDir.
func NamedSkillPath(skillsDir, name string) string { return skillPath(skillsDir, name) }

func skillPath(skillsDir, name string) string {
	return filepath.Join(skillsDir, name, "SKILL.md")
}

// WriteSkill writes the embedded skill to skillsDir/curia-decisions/SKILL.md,
// atomically, creating the directories if needed. A file already there is
// replaced only if it holds the marker line; otherwise it is left alone and
// the error wraps ErrForeignSkill.
func WriteSkill(skillsDir string) error { return writeSkill(skillsDir, skillName, skillMD) }

// WriteNamedSkill is WriteSkill for any of SkillNames.
func WriteNamedSkill(skillsDir, name string) error {
	body := skillMD
	if name != skillName {
		var err error
		if body, err = taskSkills.ReadFile("skill/" + name + "/SKILL.md"); err != nil {
			return err
		}
	}
	return writeSkill(skillsDir, name, body)
}

func writeSkill(skillsDir, name string, body []byte) error {
	path := filepath.Clean(skillPath(skillsDir, name))
	ours, err := skillIsOurs(path)
	if errors.Is(err, fs.ErrNotExist) {
		return writeAtomic(path, body)
	}
	if err != nil {
		return err
	}
	if !ours {
		return fmt.Errorf("%s: %w", path, ErrForeignSkill)
	}
	return writeAtomic(path, body)
}

// RemoveSkill removes skillsDir/curia-decisions/SKILL.md if it holds the
// marker line, then the directory if that left it empty. A missing file is
// not an error; one without the marker is left alone and the error wraps
// ErrForeignSkill.
//
// Symlinks are removed, never followed to delete what they point to: a
// SKILL.md that is a symlink loses the link and its target keeps its bytes.
// When the curia-decisions directory itself is a symlink, the SKILL.md inside
// its target is removed and then, if that target is left empty, the link is
// removed and the empty target directory stays.
func RemoveSkill(skillsDir string) error { return removeSkill(skillsDir, skillName) }

// RemoveNamedSkill is RemoveSkill for any of SkillNames.
func RemoveNamedSkill(skillsDir, name string) error { return removeSkill(skillsDir, name) }

// RemoveLegacySkill is RemoveSkill for the old combined curia skill.
func RemoveLegacySkill(skillsDir string) error { return removeSkill(skillsDir, legacySkillName) }

func removeSkill(skillsDir, name string) error {
	path := filepath.Clean(skillPath(skillsDir, name))
	ours, err := skillIsOurs(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !ours {
		return fmt.Errorf("%s: %w", path, ErrForeignSkill)
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 0 {
		return err
	}
	return os.Remove(dir)
}

// skillIsOurs reports whether the file at path has the marker line.
func skillIsOurs(path string) (bool, error) {
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return false, err
	}
	for _, line := range bytes.Split(b, []byte("\n")) {
		if string(bytes.TrimRight(line, "\r")) == skillMarker {
			return true, nil
		}
	}
	return false, nil
}
