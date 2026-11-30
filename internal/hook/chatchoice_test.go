package hook_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/hook"
	"github.com/ZachFara/curia/internal/model"
)

const menu = "Approving this loosens a check.\n\nA) Allow it for hand-started sessions\nB) Keep the check and spawn through Curia\nC) Skip it\n\nYour call: which do you want?"

func chatTranscript(t *testing.T, calledTicket bool) string {
	t.Helper()
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"Relay the report"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`,
	}
	if calledTicket {
		lines = append(lines, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t2","name":"mcp__curia__request_decision","input":{}}]}}`)
	}
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func chatStop(t *testing.T, text, path string, active bool, cfg config.Config) hook.Result {
	t.Helper()
	st, env := workingSession(t)
	msg, _ := json.Marshal(text)
	extra := `,"last_assistant_message":` + string(msg)
	if active {
		extra += `,"stop_hook_active":true`
	}
	res, err := hook.Run(context.Background(), model.Stop, payload("A", path, extra), env, st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestStopBlocksChoiceAskedInChat(t *testing.T) {
	res := chatStop(t, menu, chatTranscript(t, false), false, config.Default())
	if r := blockReason(t, res.Stdout); !strings.Contains(r, "request_decision") {
		t.Errorf("reason %q", r)
	}
	if res.Session.State != model.StateWorking {
		t.Errorf("state %s, want working", res.Session.State)
	}
}

func TestStopChoiceNotBlocked(t *testing.T) {
	off := config.Default()
	off.CatchChatChoices = false
	numbered := "Done. What changed:\n1. Added the hook\n2. Added tests\n\nAll green."
	for name, res := range map[string]hook.Result{
		"ticket raised this turn": chatStop(t, menu, chatTranscript(t, true), false, config.Default()),
		"numbered summary":        chatStop(t, numbered, chatTranscript(t, false), false, config.Default()),
		"stop_hook_active":        chatStop(t, menu, chatTranscript(t, false), true, config.Default()),
		"switch off":              chatStop(t, menu, chatTranscript(t, false), false, off),
	} {
		if res.Stdout != nil {
			t.Errorf("%s: blocked with %q", name, res.Stdout)
		}
	}
}

func TestStopBlocksNumberedChoiceUnderQuestion(t *testing.T) {
	text := "Which way should we go?\n1. Ship now\n2. Wait a day"
	if res := chatStop(t, text, chatTranscript(t, false), false, config.Default()); res.Stdout == nil {
		t.Error("numbered options under a question were not blocked")
	}
}
