package review_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/store"
)

func TestSkillRuns(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "curia.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	t0 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	add := func(sid string, k model.EventKind, at time.Time, raw string) {
		t.Helper()
		if aerr := st.AppendEvent(ctx, model.Event{Kind: k, SessionID: sid, At: at}, []byte(raw)); aerr != nil {
			t.Fatal(aerr)
		}
	}
	commit := t0.Add(time.Hour)
	add("s", model.PreToolUse, t0, `{"tool_name":"Skill","tool_input":{"skill":"code-review"}}`) // before the commit
	add("s", model.PreToolUse, commit.Add(time.Minute), `{"tool_name":"Skill","tool_input":{"skill":"security-review"}}`)
	add("s", model.UserPromptSubmit, commit.Add(2*time.Minute), `{"prompt":"/simplify now"}`) // typed
	add("s", model.PreToolUse, commit.Add(3*time.Minute), `{"tool_name":"Bash","tool_input":{"skill":"zzz"}}`)
	add("other", model.PreToolUse, commit.Add(time.Minute), `{"tool_name":"Skill","tool_input":{"skill":"code-review"}}`)
	r := model.Review{SessionID: "s", Head: "abcdef1234567890"}
	got, err := review.SkillRuns(ctx, st, r, commit, []string{"code-review", "security-review", "simplify", "zzz"})
	if err != nil {
		t.Fatal(err)
	}
	want := []review.SkillRun{
		{Name: "code-review", State: review.SkillRanOlder},
		{Name: "security-review", State: review.SkillRan, At: commit.Add(time.Minute), Sha: "abcdef1"},
		{Name: "simplify", State: review.SkillRan, At: commit.Add(2 * time.Minute), Sha: "abcdef1"},
		{Name: "zzz", State: review.SkillNotRun},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d runs, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("run %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
