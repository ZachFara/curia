package gitops

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestMainLogAndRework(t *testing.T) {
	repo := worktreeRepo(t, "r")
	worktreeWrite(t, filepath.Join(repo, "a.go"), "1\n")
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "feat: a")
	worktreeWrite(t, filepath.Join(repo, "a.go"), "2\n")
	gitRun(t, repo, "commit", "-q", "-am", "fix: a again")
	worktreeWrite(t, filepath.Join(repo, "b.go"), "1\n")
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "fix: b, nothing before")
	cs, err := MainLog(context.Background(), repo, time.Now().Add(-time.Hour))
	if err != nil || len(cs) != 4 {
		t.Fatalf("MainLog = %d commits, %v; want 4", len(cs), err)
	}
	if cs[0].Subject != "fix: b, nothing before" || len(cs[1].Files) != 1 || cs[1].Files[0] != "a.go" {
		t.Errorf("unexpected log: %+v", cs[:2])
	}
	if n := Rework(cs); n != 1 {
		t.Errorf("Rework = %d, want 1 (only the fix of a.go)", n)
	}
	old := []Commit{{At: time.Now(), Subject: "fix: x", Files: []string{"a"}}, {At: time.Now().Add(-ReworkWindow - time.Hour), Files: []string{"a"}}}
	if n := Rework(old); n != 0 {
		t.Errorf("a change older than the window counted: %d", n)
	}
}
