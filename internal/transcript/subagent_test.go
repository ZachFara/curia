package transcript_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ZachFara/curia/internal/transcript"
)

func TestSummarizeSubagent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.jsonl")
	body := `{"type":"user","message":{"content":"secret prompt"}}
{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":10,"cache_creation_input_tokens":100,"cache_read_input_tokens":9999,"output_tokens":5},"content":[{"type":"text","text":"hi"}]}}
{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":10,"cache_creation_input_tokens":100,"cache_read_input_tokens":9999,"output_tokens":7},"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"boom","is_error":true}]}}
{"type":"assistant","message":{"id":"m2","model":"claude-opus-5-5","usage":{"input_tokens":1,"output_tokens":3},"content":[{"type":"tool_use","id":"t2","name":"Read","input":{}}]}}
not json
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := transcript.Summarize(path)
	want := transcript.Summary{Model: "claude-opus-5-5", TokensIn: 111, TokensOut: 10, ToolCalls: 2, LastTool: "Read", Found: true, ToolError: true}
	if err != nil || got != want {
		t.Errorf("Summarize = %+v, %v; want %+v", got, err, want)
	}
	if s, err := transcript.Summarize(filepath.Join(t.TempDir(), "none")); err != nil || s.Found {
		t.Errorf("missing file: %+v, %v; want empty", s, err)
	}
}
