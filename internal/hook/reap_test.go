package hook_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/hook"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// MIT-523: a running sub-agent whose transcript ends in SubagentHandback, or
// has not grown for 10 minutes while the parent moved on, is finished and stays so.
func TestReapSubagents(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	handback := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"h","name":"SubagentHandback","input":{}}]}}` + "\n"
	work := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"r","name":"Read","input":{"file_path":"/a"}}]}}` + "\n"
	for _, c := range []struct {
		name, body string
		age        time.Duration // how long ago the transcript last grew
		parentAge  time.Duration // how long ago the parent session last moved
		want       bool          // reaped
	}{
		{"handback", handback, time.Second, 0, true},
		{"working", work, time.Second, 0, false},
		{"stale while the parent moved on", work, 11 * time.Minute, 0, true},
		{"stale but the parent is as quiet", work, 11 * time.Minute, 12 * time.Minute, false},
		{"quiet under ten minutes", work, 9 * time.Minute, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			st := reapFixture(t, now, c.body, c.age, c.parentAge)
			if err := hook.ReapSubagents(ctx, st, now); err != nil {
				t.Fatal(err)
			}
			subs, _ := st.ListSubagents(ctx)
			s, _, _ := st.GetSession(ctx, "s1")
			want := 1
			if c.want {
				want = 0
			}
			if got := !subs["s1"][0].Running; got != c.want || s.SubagentsActive != want {
				t.Fatalf("finished = %v, active = %d; want %v, %d", got, s.SubagentsActive, c.want, want)
			}
		})
	}
}

// reapFixture is a store with session s1 and one running sub-agent a1 whose transcript holds body.
func reapFixture(t *testing.T, now time.Time, body string, age, parentAge time.Duration) *store.Store {
	t.Helper()
	ctx := context.Background()
	st := openStore(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "subagents"), 0o750); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "subagents", "agent-a1.jsonl")
	if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(f, now.Add(-age), now.Add(-age)); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertSession(ctx, model.Session{ID: "s1", State: model.StateWorking, TranscriptPath: filepath.Join(dir, "s1.jsonl"), SubagentsActive: 1, StartedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-parentAge), SeenAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateSessionTx(ctx, "s1", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
		return cur, tx.OpenSubagent(ctx, "s1", "a1", "Explore", "d", now.Add(-time.Hour))
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

// MIT-524: an Agent PostToolUse whose result names "agentId: ag1" links the row
// opened by its tool_use id; a Stop backfills a row the PostToolUse missed from the transcript.
func TestAgentPostToolUseLinksRow(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	env := (&fakeEnv{}).env("%3")
	tp := filepath.Join(t.TempDir(), "a.jsonl")
	tr := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"Agent","input":{"description":"second"}}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_2","content":"done\nagentId: ag2"}]}}` + "\n"
	if err := os.WriteFile(tp, []byte(tr), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, st, env, model.SessionStart, payload("A", tp, ""))
	for _, id := range []string{"toolu_1", "toolu_2"} {
		run(t, st, env, model.PreToolUse, payload("A", tp, `,"tool_name":"Agent","tool_use_id":"`+id+`","tool_input":{"subagent_type":"Explore","description":"d"}`))
	}
	run(t, st, env, model.PostToolUse, payload("A", tp, `,"tool_name":"Agent","tool_use_id":"toolu_1","tool_response":{"content":[{"type":"text","text":"done\nagentId: ag1"}]}`))
	subs, _ := st.ListSubagents(ctx)
	if got := subs["A"][0].AgentID; got != "ag1" || subs["A"][1].AgentID != "" {
		t.Fatalf("agent ids after PostToolUse = %q, %q; want ag1 and empty", got, subs["A"][1].AgentID)
	}
	run(t, st, env, model.Stop, payload("A", tp, ""))
	subs, _ = st.ListSubagents(ctx)
	if got := subs["A"][1].AgentID; got != "ag2" {
		t.Errorf("agent id after Stop backfill = %q, want ag2", got)
	}
}
