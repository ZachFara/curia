package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/usage"
)

// MIT-548: a sub-agent with no linked row is named by Claude Code's meta file, not its raw id.
func TestTlSubLaneOldAgentUsesMetaTitle(t *testing.T) {
	d := t.TempDir()
	sub := filepath.Join(d, "s1", "subagents")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{"agent-a7434d29ff.jsonl": "{}\n", "agent-a7434d29ff.meta.json": `{"description":"Web B: sessions table"}`} {
		if err := os.WriteFile(filepath.Join(sub, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := model.Session{ID: "s1", TranscriptPath: filepath.Join(d, "s1.jsonl")}
	if got := tlSubLane(s, "a7434d29ff", usage.ActivityTime{}, nil).Label; got != "Web B: sessions table" {
		t.Errorf("label = %q", got)
	}
	if got := tlSubLane(s, "a0000000ff", usage.ActivityTime{}, nil).Label; got != "a0000000" {
		t.Errorf("no meta: label = %q, want the short id", got)
	}
}
