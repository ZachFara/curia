package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/ui"
	"github.com/ZachFara/curia/internal/usage"
)

// servewebSubDetail is the one line of facts under a sub-agent row (MIT-433):
// model, tokens, tool calls, start time and outcome. Counts and names only,
// each cleaned; a running row has no stats yet (they come from its transcript
// when it stops).
func servewebSubDetail(sub model.Subagent) string {
	var parts []string
	if sub.Model != "" {
		parts = append(parts, servewebText(sub.Model, 40))
	}
	if sub.TokensIn+sub.TokensOut > 0 {
		parts = append(parts, usage.TokensCell(int(min(sub.TokensIn, 1<<31-1)), true)+" in, "+usage.TokensCell(int(min(sub.TokensOut, 1<<31-1)), true)+" out")
	}
	if sub.ToolCalls > 0 {
		parts = append(parts, fmt.Sprintf("%d tool calls, last %s", sub.ToolCalls, servewebText(sub.LastTool, 40)))
	}
	parts = append(parts, "started "+sub.StartedAt.Local().Format(time.TimeOnly))
	switch sub.Outcome {
	case "done":
		parts = append(parts, "done")
	case "failed":
		parts = append(parts, "failed: last tool call errored")
	case "ended":
		parts = append(parts, "ended without a stop signal")
	}
	return strings.Join(parts, " · ")
}

// servewebSubAge is how long a sub-agent ran, or has run so far.
func servewebSubAge(sub model.Subagent, now time.Time) string {
	if sub.Running {
		return ui.Age(sub.StartedAt, now)
	}
	return ui.Age(sub.StartedAt, sub.EndedAt)
}
