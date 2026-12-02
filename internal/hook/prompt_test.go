package hook_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/hook"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// A PermissionRequest is read like a tool event, but has no tool_use_id; the call's PostToolUse names the same
// summary and carries the id (MIT-627).
func TestParsePermissionRequestAndItsCall(t *testing.T) {
	ask, err := hook.Parse(model.PermissionRequest, []byte(`{"session_id":"s","hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"rm -rf node_modules","description":"x"},"permission_suggestions":[{"type":"addRules"}]}`), "", t0)
	if err != nil || ask.ToolName != "Bash" || ask.ToolSummary != "rm -rf node_modules" || ask.ToolUseID != "" {
		t.Errorf("Parse(PermissionRequest) = %+v, %v; want Bash, the command as summary, no tool_use_id", ask, err)
	}
	done, err := hook.Parse(model.PostToolUse, []byte(`{"session_id":"s","tool_name":"Bash","tool_use_id":"toolu_1","tool_input":{"command":"rm -rf node_modules"},"tool_response":{}}`), "", t0)
	if err != nil || done.ToolSummary != ask.ToolSummary || done.ToolUseID != "toolu_1" {
		t.Errorf("Parse(PostToolUse) = %+v, %v; want the same summary and tool_use_id toolu_1", done, err)
	}
	bare, err := hook.Parse(model.PermissionRequest, []byte(`{"session_id":"s","tool_name":"mcp__x__y","tool_input":"nope"}`), "", t0)
	if err != nil || bare.ToolSummary != "mcp__x__y" {
		t.Errorf("Parse(PermissionRequest, no command or path) = %+v, %v; want the tool name as summary", bare, err)
	}
}

func prompts(t *testing.T, st *store.Store) map[string]store.PermissionPrompt {
	t.Helper()
	ps, err := st.PermissionPrompts(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]store.PermissionPrompt{}
	for _, p := range ps {
		out[p.SessionID+" "+p.Summary] = p
	}
	return out
}

func call(session, tool, input string) []byte {
	return payload(session, "", `,"tool_name":"`+tool+`","tool_input":`+input)
}

// The hook records each prompt and says nothing back; the outcome comes from what the session does next.
func TestPermissionPromptOutcomeIsInferred(t *testing.T) {
	st := openStore(t)
	env := (&fakeEnv{}).env("%3")
	run(t, st, env, model.SessionStart, payload("A", "", ""))
	run(t, st, env, model.SessionStart, payload("B", "", ""))
	for _, c := range [][]byte{
		call("A", "Bash", `{"command":"npm test"}`), call("A", "Bash", `{"command":"rm -rf dist"}`),
		call("A", "Edit", `{"file_path":"/src/a.go"}`), call("B", "Bash", `{"command":"npm test"}`),
	} {
		res, err := hook.Run(context.Background(), model.PermissionRequest, c, env, st, config.Default())
		if err != nil || len(res.Stdout) != 0 {
			t.Fatalf("Run(PermissionRequest) = %q, %v; want no output", res.Stdout, err)
		}
	}
	for k, p := range prompts(t, st) {
		if p.Outcome != "" || p.Tool == "" {
			t.Errorf("%s: %+v, want an open prompt of a tool", k, p)
		}
	}

	// A call that ran: allowed, with its tool_use_id. A failed one ran too. Another call finishing changes nothing.
	run(t, st, env, model.PostToolUse, payload("A", "", `,"tool_name":"Bash","tool_use_id":"toolu_9","tool_input":{"command":"npm test"}`))
	run(t, st, env, model.PostToolUseFailure, payload("A", "", `,"tool_name":"Edit","tool_use_id":"toolu_10","tool_input":{"file_path":"/src/a.go"},"error":"boom"`))
	run(t, st, env, model.PostToolUse, payload("A", "", `,"tool_name":"Bash","tool_use_id":"toolu_11","tool_input":{"command":"ls"}`))
	wantPrompt(t, st, "A npm test", store.PromptAllowed, "toolu_9")
	wantPrompt(t, st, "A /src/a.go", store.PromptAllowed, "toolu_10")
	wantPrompt(t, st, "A rm -rf dist", "", "")

	// The turn ends with the call never run: denied. Session B, still waiting, is untouched.
	run(t, st, env, model.Stop, payload("A", "", ""))
	wantPrompt(t, st, "A rm -rf dist", store.PromptDenied, "")
	wantPrompt(t, st, "B npm test", "", "")
	run(t, st, env, model.UserPromptSubmit, payload("B", "", `,"prompt":"go on"`))
	wantPrompt(t, st, "B npm test", store.PromptDenied, "")
}

// wantPrompt checks the prompt keyed "<session> <summary>": its outcome, its tool_use_id and that a settled one has a time.
func wantPrompt(t *testing.T, st *store.Store, key, outcome, toolUseID string) {
	t.Helper()
	p := prompts(t, st)[key]
	if p.Outcome != outcome || p.ToolUseID != toolUseID || p.OutcomeAt.IsZero() != (outcome == "") {
		t.Errorf("prompt %q = %+v, want outcome %q, tool_use_id %q", key, p, outcome, toolUseID)
	}
}

// What the payload names is untrusted: the stored summary is one clean line of at most 150 runes.
func TestPermissionPromptSummaryIsBounded(t *testing.T) {
	st := openStore(t)
	env := (&fakeEnv{}).env("%3")
	run(t, st, env, model.PermissionRequest, call("A", "Bash", `{"command":"echo \u001b[31mred\n`+strings.Repeat("x", 500)+`"}`))
	ps := prompts(t, st)
	if len(ps) != 1 {
		t.Fatalf("prompts = %+v, want one", ps)
	}
	for _, p := range ps {
		if strings.ContainsAny(p.Summary, "\x1b\n") || len([]rune(p.Summary)) > 150 || !strings.HasPrefix(p.Summary, "echo ") {
			t.Errorf("summary = %q, want one clean line of at most 150 runes", p.Summary)
		}
	}
}
