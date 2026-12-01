package main

import (
	"context"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/mcp"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/testkit"
)

// The gate reads the user file's list for the caller's repository and counts a Skill call recorded
// in the session after the head commit, however deep the sub-agent that made it.
func TestMcpSkillGate(t *testing.T) {
	db := testkit.HookHome(t)
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, rerr := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); rerr != nil {
			t.Fatalf("git %v: %v\n%s", args, rerr, out)
		}
	}
	autoUserFile(t, "[review]\nauto_skills = [\"code-review\", \"simplify\"]\n[review.auto_repos]\n\"/elsewhere\" = []\n")
	gate := mcpSkillGate(st)
	c := mcp.Caller{SessionID: "s1", Repo: repo, Cwd: repo}
	ran := func(at time.Time, skill string) {
		t.Helper()
		raw := `{"tool_name":"Skill","tool_input":{"skill":"` + skill + `"}}`
		if aerr := st.AppendEvent(context.Background(), model.Event{Kind: model.PreToolUse, SessionID: "s1", At: at}, []byte(raw)); aerr != nil {
			t.Fatal(aerr)
		}
	}
	check := func(want ...string) {
		t.Helper()
		req, missing, gerr := gate(context.Background(), c)
		if gerr != nil || len(req) != 2 || !slices.Equal(missing, want) {
			t.Fatalf("required %v missing %v err %v, want 2 required, missing %v", req, missing, gerr, want)
		}
	}
	check("code-review", "simplify")
	ran(time.Now().Add(-time.Hour), "code-review") // before the commit
	check("code-review", "simplify")
	ran(time.Now().Add(time.Hour), "code-review")
	check("simplify")
	ran(time.Now().Add(time.Hour), "simplify")
	check()
	c.Repo = "/elsewhere" // its own empty list replaces the global one
	if req, _, _ := gate(context.Background(), c); len(req) != 0 {
		t.Errorf("required for /elsewhere = %v, want none", req)
	}
}
