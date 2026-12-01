package hook

import (
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// A tool event that carries agent_id was made by a sub-agent.
func TestParseMarksSubagentToolCalls(t *testing.T) {
	for payload, want := range map[string]bool{
		`{"session_id":"s","tool_name":"Bash","agent_id":"a1"}`: true,
		`{"session_id":"s","tool_name":"Bash"}`:                 false,
	} {
		ev, err := Parse(model.PreToolUse, []byte(payload), "%1", time.Unix(0, 0))
		if err != nil || ev.FromSubagent != want {
			t.Errorf("%s: FromSubagent %v err %v, want %v", payload, ev.FromSubagent, err, want)
		}
	}
}
