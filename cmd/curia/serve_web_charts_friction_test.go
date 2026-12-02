package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/usage"
)

func TestPermissionRule(t *testing.T) {
	for _, c := range []struct{ tool, pattern, want string }{
		{"Bash", "git status", "Bash(git status:*)"},
		{"WebFetch", "example.com", "WebFetch(domain:example.com)"},
		{"Edit", "/r/api/src", "Edit(/r/api/src/**)"},
		{"mcp__x__y", "whatever", "mcp__x__y"},
	} {
		if got := permissionRule(c.tool, c.pattern); got != c.want {
			t.Errorf("permissionRule(%q, %q) = %q; want %q", c.tool, c.pattern, got, c.want)
		}
	}
}

// A failed test run is counted under tests with its error text; a benign grep exit is dropped (MIT-636).
func TestFrictionFailuresByKind(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	pre := func(id, cmd string) usage.ActivityEvent {
		return usage.ActivityEvent{Kind: model.PreToolUse, Tool: "Bash", Command: cmd, ToolUseID: id, At: at}
	}
	failed := func(id, reason string) usage.ActivityEvent {
		return usage.ActivityEvent{Kind: model.PostToolUseFailure, ToolUseID: id, Note: reason, At: at.Add(time.Minute)}
	}
	evs := map[string][]usage.ActivityEvent{"s1": {
		pre("a", "go test ./x"), failed("a", "Exit code 1"),
		pre("b", "grep -rn foo ."), failed("b", "Exit code 1"),
	}}
	got := frictionFailures([]activityItem{{s: model.Session{ID: "s1"}}}, evs)
	if len(got) != 1 || got[0].Key != "tests" || got[0].Count != 1 || got[0].Error != "Exit code" || got[0].Sessions != 1 {
		t.Errorf("frictionFailures = %+v, want one tests failure with error text Exit code", got)
	}
	evs["s1"] = []usage.ActivityEvent{pre("c", "go test ./x"), failed("c", worktreeBlock+" /r/.claude/worktrees/a…")}
	got = frictionFailures([]activityItem{{s: model.Session{ID: "s1"}}}, evs)
	if len(got) != 1 || got[0].Key != "left its worktree" || !strings.Contains(got[0].Error, "outside the agent's worktree") {
		t.Errorf("a worktree block = %+v, want its own kind with a plain error", got)
	}
}

// A row whose cells would all read 0m is hidden, and such a cell is not shaded (MIT-636).
func TestFrictionRowIgnoresSubMinuteCells(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	b := newFrictionBoard(chartFilter{Window: 24 * time.Hour, Since: now.Add(-24 * time.Hour), Now: now})
	b.add(rowCI, now, "s1", 10*time.Second, "/code/s1")
	if row := b.row(b.rows[rowCI]); !row.Empty || row.Total != "–" {
		t.Errorf("row = %+v, want empty", row)
	}
	b.add(rowCI, now, "s2", 5*time.Minute, "/code/s2")
	if row := b.row(b.rows[rowCI]); row.Empty {
		t.Errorf("row = %+v, want shaded", row)
	}
}

func TestFrictionErrorKeyDropsDigits(t *testing.T) {
	if got := frictionErrorKey("Exit code 2"); got != "Exit code" {
		t.Errorf("frictionErrorKey = %q, want Exit code", got)
	}
	if got := frictionErrorKey("Exit code 1\n╭──────╮\n│ 🥊 lefthook │\nhook: pre-commit failed"); got != "Exit code lefthook hook: pre-commit failed" {
		t.Errorf("frictionErrorKey of a hook banner = %q", got)
	}
	if got := frictionErrorKey(""); got != "no error text" {
		t.Errorf("frictionErrorKey of nothing = %q", got)
	}
}

func TestChartsFrictionTab(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	_, sid := chartsSeed(t, f.st)
	if _, err := f.st.AddAppPermission(context.Background(), store.AppPermission{SessionID: sid, ToolName: "Bash", Input: `{"command":"git status -s"}`}, serveT0.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	b := webGetReady(t, f, f.login(f.device("phone")), "/charts?tab=friction&window=24h")
	for _, want := range []string{"Where the fleet loses time", "Cause", "Bash(git status:*)", "Allow this", "Failures that keep coming back", "Commands an agent kept repeating"} {
		if !strings.Contains(b, want) {
			t.Errorf("friction tab lacks %q", want)
		}
	}
}
