package config

import (
	"testing"
	"time"
)

func TestAgentRetryDefaultsAndValidation(t *testing.T) {
	d := Default().AgentRetry
	if d.Enabled || d.MaxPerSession != 3 || d.Backoff != time.Minute {
		t.Fatalf("defaults = %+v, want off, 3, 1m", d)
	}
	c, _, err := Resolve(layerRepo(t, "[agent_retry]\nenabled = true\nmax_per_session = 5\nbackoff = \"2m\"\n", ""))
	if err != nil || !c.AgentRetry.Enabled || c.AgentRetry.MaxPerSession != 5 || c.AgentRetry.Backoff != 2*time.Minute {
		t.Fatalf("user file: %+v, %v", c.AgentRetry, err)
	}
	for _, bad := range []string{"max_per_session = -1", "max_per_session = 101", `backoff = "1s"`, `backoff = "2h"`} {
		if _, _, berr := Resolve(layerRepo(t, "[agent_retry]\n"+bad+"\n", "")); berr == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	r, rr, err := Resolve(layerRepo(t, "", "[agent_retry]\nenabled = true\nmax_per_session = 9\n"))
	if err != nil || r.AgentRetry.Enabled || r.AgentRetry.MaxPerSession != 3 || !refused(rr, "agent_retry.enabled") {
		t.Errorf("a repository file loosened it: %+v, %v", r.AgentRetry, err)
	}
}
