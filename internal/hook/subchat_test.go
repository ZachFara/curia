package hook_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

// MIT-567: a running sub-agent's first tool event (it carries agent_id) links its row through the
// meta.json Claude Code writes beside its transcript, and its SubagentStop keeps the transcript in the store.
func TestSubagentLinkedWhileRunningAndChatKept(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	env := (&fakeEnv{}).env("%3")
	dir := t.TempDir()
	tp := filepath.Join(dir, "A.jsonl")
	sd := filepath.Join(dir, "A", "subagents")
	if err := os.MkdirAll(sd, 0o750); err != nil {
		t.Fatal(err)
	}
	chat := `{"type":"assistant","message":{"content":[{"type":"text","text":"sub says hi"}]}}` + "\n"
	for name, body := range map[string]string{
		"agent-ag7.jsonl":     chat,
		"agent-ag7.meta.json": `{"agentType":"Explore","description":"d","toolUseId":"toolu_7"}`,
	} {
		if err := os.WriteFile(filepath.Join(sd, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(t, st, env, model.SessionStart, payload("A", tp, ""))
	run(t, st, env, model.PreToolUse, payload("A", tp, `,"tool_name":"Agent","tool_use_id":"toolu_7","tool_input":{"subagent_type":"Explore","description":"d"}`))
	run(t, st, env, model.PreToolUse, payload("A", tp, `,"tool_name":"Read","agent_id":"ag7","agent_type":"Explore"`))
	subs, _ := st.ListSubagents(ctx)
	if got := subs["A"][0]; got.AgentID != "ag7" || got.HasChat {
		t.Fatalf("running row = agent %q, kept %v; want ag7, not kept", got.AgentID, got.HasChat)
	}
	run(t, st, env, model.SubagentStop, payload("A", tp, `,"agent_id":"ag7","agent_type":"Explore","agent_transcript_path":"`+filepath.Join(sd, "agent-ag7.jsonl")+`"`))
	subs, _ = st.ListSubagents(ctx)
	kept, _ := st.SubagentChat(ctx, "A", subs["A"][0].Key)
	if !subs["A"][0].HasChat || !strings.Contains(kept, "sub says hi") {
		t.Errorf("finished row kept %v, chat %q", subs["A"][0].HasChat, kept)
	}
}

// MIT-577: a sub-agent resumed after its SubagentStop makes tool calls again (its payload carries agent_id);
// its finished row reopens as running instead of staying finished.
func TestResumedSubagentRowReopens(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	env := (&fakeEnv{}).env("%3")
	tp := filepath.Join(t.TempDir(), "A.jsonl")
	run(t, st, env, model.SessionStart, payload("A", tp, ""))
	run(t, st, env, model.PreToolUse, payload("A", tp, `,"tool_name":"Agent","tool_use_id":"toolu_8","tool_input":{"subagent_type":"Explore","description":"d"}`))
	run(t, st, env, model.PreToolUse, payload("A", tp, `,"tool_name":"Read","agent_id":"ag8","agent_type":"Explore"`))
	run(t, st, env, model.SubagentStop, payload("A", tp, `,"agent_id":"ag8","agent_type":"Explore"`))
	run(t, st, env, model.PreToolUse, payload("A", tp, `,"tool_name":"Read","agent_id":"ag8","agent_type":"Explore"`))
	subs, _ := st.ListSubagents(ctx)
	if got := subs["A"][0]; !got.Running || got.AgentID != "ag8" {
		t.Errorf("resumed row running %v, agent %q; want running, ag8", got.Running, got.AgentID)
	}
	if sess, _, _ := st.GetSession(ctx, "A"); sess.SubagentsActive != 1 {
		t.Errorf("active sub-agents after the resume = %d, want 1", sess.SubagentsActive)
	}
}
