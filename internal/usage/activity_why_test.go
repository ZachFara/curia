package usage

import (
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// A waiting-on-a-task span says what it waits on (MIT-540): a sub-agent, or a
// background command by its class.
func TestActivityWaitingSpansSayWhy(t *testing.T) {
	why := func(a ActivityTime) map[string]time.Duration {
		out := map[string]time.Duration{}
		for _, s := range a.Spans {
			if s.Class == ClassWaitingTask {
				out[s.Why] += s.End.Sub(s.Start)
			}
		}
		return out
	}
	call := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		ev(model.PreToolUse, 5, "Agent", ""), ev(model.PostToolUse, 50, "Agent", ""),
		ev(model.SessionEnd, 60, "", ""),
	}, ActivityOpts{})
	if got := why(call); len(got) != 1 || got[WaitAgents] != 45*time.Second {
		t.Errorf("Agent call waits = %v, want 45s on %q", got, WaitAgents)
	}
	subs := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""), stopListing(10),
		ev(model.UserPromptSubmit, 100, "", ""), ev(model.SessionEnd, 100, "", ""),
	}, ActivityOpts{Tasks: []Span{subagent(70)}})
	if got := why(subs); got[WaitAgents] != 58*time.Second {
		t.Errorf("sub-agent wait = %v", got)
	}
	cmd := classifyFull(t, []ActivityEvent{
		ev(model.UserPromptSubmit, 0, "", ""),
		bgPre(10, "make test", "tu1"), bgPost(10, "tu1", "b1"), stopListing(15, "b1"), notice(75, "b1"), stopListing(80),
		ev(model.UserPromptSubmit, 380, "", ""), ev(model.SessionEnd, 380, "", ""),
	}, ActivityOpts{})
	if got := why(cmd); len(got) != 1 || got[WaitCommand+ClassTesting] != 60*time.Second {
		t.Errorf("background tests wait = %v, want 60s on %q", got, WaitCommand+ClassTesting)
	}
}
