package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCuriaSkillWriteAndRemove(t *testing.T) {
	skills := filepath.Join(t.TempDir(), ".claude", "skills")
	if err := WriteCuriaSkill(skills); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, CuriaSkillPath(skills)); got != string(curiaSkillMD) {
		t.Errorf("curia SKILL.md = %q, want the embedded bytes", got)
	}
	if !bytes.Contains(curiaSkillMD, []byte("\n"+skillMarker+"\n")) || !bytes.Contains(curiaSkillMD, []byte("submit_review")) {
		t.Errorf("embedded curia skill lacks the marker line or the submit_review reference")
	}
	if err := RemoveCuriaSkill(skills); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(CuriaSkillPath(skills))); !os.IsNotExist(err) {
		t.Errorf("curia skill dir still there: %v", err)
	}
}

func TestCuriaSkillLeavesForeignFile(t *testing.T) {
	skills := filepath.Join(t.TempDir(), "skills")
	path := CuriaSkillPath(skills)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "mine\n")
	if err := WriteCuriaSkill(skills); !errors.Is(err, ErrForeignSkill) {
		t.Errorf("WriteCuriaSkill = %v, want ErrForeignSkill", err)
	}
	if err := RemoveCuriaSkill(skills); !errors.Is(err, ErrForeignSkill) {
		t.Errorf("RemoveCuriaSkill = %v, want ErrForeignSkill", err)
	}
	if got := readFile(t, path); got != "mine\n" {
		t.Errorf("foreign file changed: %q", got)
	}
}
