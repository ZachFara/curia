package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSkillTypedChecksTheSkillAndTheSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	skillWrite(t, filepath.Join(home, ".claude", "skills"), "review", "---\ndescription: Review.\n---\n")
	st := openTestStore(t, filepath.Join(t.TempDir(), "c.db"))
	ctx := context.Background()

	text, ids, err := skillTyped(ctx, st, "review", "the PR\x1b", []string{"s2", "s1", "s2"})
	if err != nil || text != "/review the PR" || !slices.Equal(ids, []string{"s1", "s2"}) {
		t.Errorf("got %q %v %v", text, ids, err)
	}
	if _, _, err = skillTyped(ctx, st, "nope", "", []string{"s1"}); err == nil || !strings.Contains(err.Error(), "no such skill") {
		t.Errorf("unknown skill: %v", err)
	}
	if _, _, err = skillTyped(ctx, st, "review", "", nil); err == nil || !strings.Contains(err.Error(), "choose 1 to 20") {
		t.Errorf("no sessions: %v", err)
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = "s" + string(rune('a'+i))
	}
	if _, _, err = skillTyped(ctx, st, "review", "", many); err == nil {
		t.Error("21 sessions accepted")
	}
}

func TestSkillLinesSayWhatEachSessionDid(t *testing.T) {
	got := skillLines([]skillResult{{Label: "s1 a@b"}, {Label: "s2 c@d", Why: "ended"}})
	if !slices.Equal(got, []string{"s1 a@b: sent", "s2 c@d: not sent (ended)"}) {
		t.Errorf("lines = %q", got)
	}
}
