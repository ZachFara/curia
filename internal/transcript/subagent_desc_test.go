package transcript_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ZachFara/curia/internal/transcript"
)

func TestSubagentDescription(t *testing.T) {
	d := t.TempDir()
	tp := filepath.Join(d, "s1.jsonl")
	sub := filepath.Join(d, "s1", "subagents")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{
		"agent-a1.jsonl":     "{}\n",
		"agent-a1.meta.json": `{"agentType":"general-purpose","description":"MIT-510 review runner"}`,
		"agent-a2.jsonl":     "{}\n",
	} {
		if err := os.WriteFile(filepath.Join(sub, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for key, want := range map[string]string{"a1": "MIT-510 review runner", "a2": "", "a/x": ""} {
		if got := transcript.SubagentDescription(tp, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}
