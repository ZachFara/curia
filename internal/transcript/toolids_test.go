package transcript

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestToolUseIDs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent-a1.jsonl")
	lines := `{"type":"user","message":{"content":"brief"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"x"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}]}}
not json
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"Read","input":{}}]}}
`
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ToolUseIDs(p)
	if err != nil || !slices.Equal(got, []string{"toolu_1", "toolu_2"}) {
		t.Errorf("ToolUseIDs = %v, %v, want toolu_1 toolu_2", got, err)
	}
	if got, err = ToolUseIDs(p + ".none"); got != nil || err != nil {
		t.Errorf("missing file = %v, %v, want none", got, err)
	}
}
