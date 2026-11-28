package config

import (
	"fmt"
	"time"
)

// AgentRetry configures A1: Curia types "continue" into an agent whose turn
// ended on a retryable API error (default off).
type AgentRetry struct {
	Enabled       bool          `toml:"enabled"`
	MaxPerSession int           `toml:"max_per_session"` // retries per session, ever (default 3)
	Backoff       time.Duration `toml:"backoff"`         // wait after the error before the retry (default 60s)
}

func defaultAgentRetry() AgentRetry {
	return AgentRetry{MaxPerSession: 3, Backoff: time.Minute}
}

func (a AgentRetry) validate() error {
	switch {
	case a.MaxPerSession < 0 || a.MaxPerSession > 100:
		return fmt.Errorf("agent_retry.max_per_session must be between 0 and 100, got %d", a.MaxPerSession)
	case a.Backoff < 10*time.Second || a.Backoff > time.Hour:
		return fmt.Errorf("agent_retry.backoff must be between 10s and 1h, got %v", a.Backoff)
	}
	return nil
}
