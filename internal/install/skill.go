package install

import (
	"bytes"
	_ "embed"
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

// curiaSkillMD is the agent-facing skill that says when to use Curia's tools.
//
//go:embed skill/curia/SKILL.md
var curiaSkillMD []byte

// curiaSkillName is its directory under the skills directory.
const curiaSkillName = "curia"

// skillMarker is the line that marks a SKILL.md as Curia's own.
const skillMarker = "<!-- curia:managed -->"

// skillName is the skill's directory under the skills directory.
const skillName = "curia-decisions"

// ErrForeignSkill is WriteSkill's and RemoveSkill's error when SKILL.md
// exists without the marker line, so it is not Curia's and is left alone.
var ErrForeignSkill = errors.New("SKILL.md exists and is not Curia's (no " + skillMarker + " line); left alone")

// SkillPath is where WriteSkill puts the skill under skillsDir.
func SkillPath(skillsDir string) string { return skillPath(skillsDir, skillName) }

// CuriaSkillPath is where WriteCuriaSkill puts the curia skill under skillsDir.
func CuriaSkillPath(skillsDir string) string { return skillPath(skillsDir, curiaSkillName) }

func skillPath(skillsDir, name string) string {
	return filepath.Join(skillsDir, name, "SKILL.md")
}

// WriteSkill writes the embedded skill to skillsDir/curia-decisions/SKILL.md,
// atomically, creating the directories if needed. A file already there is
// replaced only if it holds the marker line; otherwise it is left alone and
// the error wraps ErrForeignSkill.
func WriteSkill(skillsDir string) error { return writeSkill(skillsDir, skillName, skillMD) }

// WriteCuriaSkill is WriteSkill for the curia skill (skillsDir/curia/SKILL.md).
func WriteCuriaSkill(skillsDir string) error {
	return writeSkill(skillsDir, curiaSkillName, curiaSkillMD)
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

// RemoveCuriaSkill is RemoveSkill for the curia skill.
func RemoveCuriaSkill(skillsDir string) error { return removeSkill(skillsDir, curiaSkillName) }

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
