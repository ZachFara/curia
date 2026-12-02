package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// prompt records one permission prompt of session sid at at, settled as outcome ("" leaves it open).
func prompt(t *testing.T, s *store.Store, sid, tool, summary, outcome string, at time.Time) {
	t.Helper()
	err := s.UpdateSessionTx(context.Background(), sid, func(tx *store.Tx, _ model.Session, _ bool) (model.Session, error) {
		ctx := context.Background()
		err := tx.AddPermissionPrompt(ctx, sid, tool, summary, at)
		switch {
		case err != nil:
		case outcome == store.PromptAllowed:
			err = tx.AllowPermissionPrompt(ctx, sid, tool, summary, "toolu_"+sid, at.Add(time.Second))
		case outcome == store.PromptDenied:
			err = tx.DenyOpenPermissionPrompts(ctx, sid, at.Add(time.Second))
		}
		return model.Session{ID: sid}, err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Prompts group by tool and pattern, most frequent first, with their sessions, outcomes and newest example.
func TestPermissionPromptGroups(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	prompt(t, s, "old", "Bash", "git status", "", autoT.Add(-48*time.Hour)) // before since
	prompt(t, s, "a", "Bash", "git status", store.PromptAllowed, autoT.Add(-5*time.Minute))
	prompt(t, s, "a", "Bash", "git status -sb", store.PromptDenied, autoT.Add(-4*time.Minute))
	prompt(t, s, "b", "Bash", "git status --short", "", autoT.Add(-3*time.Minute))
	prompt(t, s, "a", "Bash", "ls -la", "", autoT.Add(-2*time.Minute))
	prompt(t, s, "b", "Edit", "/x/y/z.go", "", autoT.Add(-time.Minute))
	prompt(t, s, "b", "Edit", "/x/y/w.go", "", autoT)
	prompt(t, s, "b", "WebFetch", "https://example.com/a?b=1", "", autoT)

	gs, err := s.PermissionPromptGroups(ctx, autoT.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, g := range gs {
		got = append(got, g.Tool+" "+g.Pattern)
	}
	want := "Bash git status|Edit /x/y|WebFetch example.com|Bash ls" // 3, 2, then the two singles newest first
	if strings.Join(got, "|") != want {
		t.Fatalf("groups = %q, want %q", strings.Join(got, "|"), want)
	}
	g := gs[0]
	if g.Count != 3 || g.Sessions != 2 || g.Allowed != 1 || g.Denied != 1 || g.Example != "git status --short" || !g.Last.Equal(autoT.Add(-3*time.Minute)) {
		t.Errorf("first group = %+v, want 3 prompts of 2 sessions, 1 allowed, 1 denied, newest example", g)
	}
}

// PermissionPrompts reads newest first, with the outcome, its time and the tool_use_id that settled a prompt.
func TestPermissionPromptsReadBack(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	prompt(t, s, "a", "Bash", "git status", store.PromptAllowed, autoT.Add(-time.Minute))
	prompt(t, s, "b", "Edit", "/x/y.go", "", autoT)
	ps, err := s.PermissionPrompts(context.Background(), time.Time{})
	if err != nil || len(ps) != 2 {
		t.Fatalf("PermissionPrompts(all) = %+v, %v; want 2 rows", ps, err)
	}
	newest, older := ps[0], ps[1]
	if newest.SessionID != "b" || newest.Tool != "Edit" || newest.Summary != "/x/y.go" || newest.Outcome != "" || !newest.OutcomeAt.IsZero() {
		t.Errorf("newest = %+v, want the open Edit prompt of b", newest)
	}
	if older.Outcome != store.PromptAllowed || older.ToolUseID != "toolu_a" || !older.OutcomeAt.Equal(older.At.Add(time.Second)) {
		t.Errorf("older = %+v, want allowed by toolu_a one second after it was asked", older)
	}
}

// A prompt's text is cleaned and cut, and a session cannot hold more than 200 open ones.
func TestPermissionPromptBounds(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	prompt(t, s, "a", "Bash", "echo \x1b[31m"+strings.Repeat("x", 400), "", autoT)
	for i := 0; i < 205; i++ {
		prompt(t, s, "b", "Bash", "cmd", "", autoT)
	}
	ps, err := s.PermissionPrompts(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var a, b int
	for _, p := range ps {
		switch p.SessionID {
		case "a":
			a++
			if strings.ContainsRune(p.Summary, '\x1b') || len([]rune(p.Summary)) > 150 {
				t.Errorf("summary %q, want clean and at most 150 runes", p.Summary)
			}
		case "b":
			b++
		}
	}
	if a != 1 || b != 200 {
		t.Errorf("rows a = %d, b = %d, want 1 and the cap of 200", a, b)
	}
}

// Prompts past 90 days go; recent ones stay.
func TestPrunePermissionPromptsByAge(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	prompt(t, s, "a", "Bash", "old", "", autoT.Add(-store.HistoryKeep-time.Hour))
	prompt(t, s, "a", "Bash", "new", "", autoT)
	if err := s.PruneHistory(context.Background(), autoT); err != nil {
		t.Fatal(err)
	}
	if ps, _ := s.PermissionPrompts(context.Background(), time.Time{}); len(ps) != 1 || ps[0].Summary != "new" {
		t.Fatalf("prompts after prune = %+v, want only the new one", ps)
	}
}

// A Bash prompt groups by the command that needs the allow, not by a leading cd, export or VAR=value (MIT-636).
func TestPromptPatternSkipsLeadingSetup(t *testing.T) {
	for _, c := range []struct{ summary, want string }{
		{"git status", "git status"},
		{"cd /repo && git status", "git status"},
		{"cd /repo && export A=1 && go test ./x", "go test"},
		{"FOO=bar make check", "make check"},
		{"export PATH=/x:$PATH; ls -la", "ls"},
		{"for k in a b; do taskapp issue get $k; done", "taskapp issue"},
		{"cd /repo\nexport A=1\ngo test ./x", "go test"},
	} {
		gs := store.GroupPermissionPrompts([]store.PermissionPrompt{{Tool: "Bash", Summary: c.summary}})
		if len(gs) != 1 || gs[0].Pattern != c.want {
			t.Errorf("pattern of %q = %+v, want %q", c.summary, gs, c.want)
		}
	}
}
