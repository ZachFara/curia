package main

import (
	"slices"
	"strings"
	"testing"
)

func TestTaskNeedsAddEditLsAndRefusals(t *testing.T) {
	db := taskHome(t)
	repo := taskRepo(t, "main")
	taskMust(t, "task", "add", "First", "--repo", repo)
	taskMust(t, "task", "add", "Second", "--repo", repo, "--needs", "T-1")
	taskMust(t, "task", "add", "Third", "--repo", repo)
	if got := taskGet(t, db, "T-2").Needs; !slices.Equal(got, []string{"T-1"}) {
		t.Fatalf("needs = %v", got)
	}
	// ls shows the blocker in the table and both lists in JSON
	if out := taskMust(t, "task", "ls"); !strings.Contains(out, "blocked by T-1") {
		t.Errorf("table lacks the blocker:\n%s", out)
	}
	out := taskMust(t, "task", "ls", "--json")
	if !strings.Contains(out, `"needs": [`) || !strings.Contains(out, `"waiting_on": [`) || !strings.Contains(out, `"T-1"`) {
		t.Errorf("json lacks needs: %s", out)
	}
	// edit replaces the list; --needs '' clears it
	taskMust(t, "task", "edit", "T-2", "--needs", "t-3", "--needs", "T-1")
	if got := taskGet(t, db, "T-2").Needs; !slices.Equal(got, []string{"T-1", "T-3"}) {
		t.Fatalf("after replace: %v", got)
	}
	// cycles, self and unknown ids are refused and change nothing
	for _, c := range []struct {
		args []string
		part string
	}{
		{[]string{"task", "edit", "T-1", "--needs", "T-2"}, "cycle"},
		{[]string{"task", "edit", "T-1", "--needs", "T-1"}, "cannot need itself"},
		{[]string{"task", "edit", "T-1", "--needs", "T-99"}, "T-99 does not exist"},
		{[]string{"task", "edit", "T-1", "--needs", "bogus"}, "not a task id"},
		{[]string{"task", "add", "Bad", "--repo", repo, "--needs", "T-99"}, "T-99 does not exist"},
	} {
		if o, err := taskRun(t, nil, c.args...); err == nil || !strings.Contains(err.Error()+o, c.part) {
			t.Errorf("%v: err=%v out=%q, want %q", c.args, err, o, c.part)
		}
	}
	if got := taskGet(t, db, "T-1").Needs; len(got) != 0 {
		t.Errorf("a refused edit stored %v", got)
	}
	taskMust(t, "task", "edit", "T-2", "--needs", "")
	if got := taskGet(t, db, "T-2").Needs; len(got) != 0 {
		t.Errorf("cleared needs = %v", got)
	}
}
