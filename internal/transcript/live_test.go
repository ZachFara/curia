package transcript_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/transcript"
)

const (
	liveText = `{"type":"assistant","message":{"usage":{"input_tokens":100,"cache_read_input_tokens":58000,"cache_creation_input_tokens":300,"output_tokens":100},"content":[{"type":"text","text":"first\nWaiting for the profile"}]}}` + "\n"
	liveTool = `{"type":"assistant","message":{"usage":{"input_tokens":1,"output_tokens":9},"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./... -run X -count=1 -v -timeout 10m -race -cover -shuffle=on"}}]}}` + "\n"
)

func TestLive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent-a.jsonl")
	write := func(s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(strings.Repeat("x", 100<<10) + "\n" + liveText + `{"type":"user"}` + "\n" + `{"type":"assistant","mess`)
	st, err := transcript.Live(p)
	if err != nil || st.Line != "Waiting for the profile" || st.Tokens != 58500 {
		t.Fatalf("text tail = %+v, %v", st, err)
	}
	write(strings.Repeat("x", 100<<10) + "\n" + liveText + liveTool)
	st, _ = transcript.Live(p)
	if st.Line != "Bash: go test ./... -run X -count=1 -v -timeout 10m -race -cover -" || st.Tokens != 10 {
		t.Fatalf("tool tail = %+v", st)
	}
	if st, err = transcript.Live(p + ".none"); err != nil || st.Line != "" {
		t.Fatalf("missing file = %+v, %v", st, err)
	}
}
