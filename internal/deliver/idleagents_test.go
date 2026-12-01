package deliver

import "testing"

// The owner's messages M-9 and M-10 (2026-11-30) stayed queued while the agent
// had ended its turn and waited on one background agent: the real screen says
// "↓ to manage" under the box, which read as promptManage and was refused.
// The fixtures are the real captures from live check 3.
func TestIdleWithAgentsTakesAUserLine(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"lc3-agents-listed-main-stopped.txt", true},    // main stopped, agent listed, empty box
		{"lc3-dialog-subagent-main-stopped.txt", false}, // a sub-agent's permission dialog is open
		{"lc3-dialog-subagent-main-writing.txt", false}, // the same while main writes
		{"mit547-idle-agents-listed-draft.txt", false},  // the owner is drafting in the box
		{"lc3-idle-auto-200col.txt", false},             // plain idle: not this rule (promptEmpty types anyway)
		{"lc3-dialog-permission-waiting.txt", false},    // main's own permission dialog
		{"lc4-team-lead-agents-listed.txt", false},      // teammates alpha and beta, not this session's sub-agents
	}
	own := map[string]bool{"general-purpose": true}
	for _, c := range cases {
		screen := promptFixture(t, c.name)
		if got := idleWithAgentsOK(readPrompt(screen), screen, own); got != c.want {
			t.Errorf("%s: idleWithAgentsOK = %v, want %v (state %v)", c.name, got, c.want, readPrompt(screen))
		}
	}
}

// A listed agent the session never started (unknown type) is treated as a teammate.
func TestIdleWithAgentsUnknownTypeQueues(t *testing.T) {
	screen := promptFixture(t, "lc3-agents-listed-main-stopped.txt")
	if idleWithAgentsOK(readPrompt(screen), screen, nil) {
		t.Error("typed with no known sub-agent types")
	}
}

// With agents listed, the box's own text decides what the refusal says.
func TestBoxInputUnderListedAgents(t *testing.T) {
	for name, want := range map[string]promptState{
		"lc3-agents-listed-main-stopped.txt":  promptEmpty,
		"mit547-idle-agents-listed-draft.txt": promptDraft,
	} {
		if got := boxInput(promptFixture(t, name)); got != want {
			t.Errorf("%s: boxInput = %v, want %v", name, got, want)
		}
	}
}

// M-14 (2026-12-01): working, agents listed, and the feedback survey over the
// box: typing is refused (digits would answer the survey) and the reason says
// survey, not "agents listed". Real capture.
func TestSurveyOverListedAgents(t *testing.T) {
	screen := promptFixture(t, "working-agents-survey.txt")
	if midTurnOK(screen) {
		t.Error("midTurnOK typed under the survey")
	}
	if !surveyOverBox(screen) {
		t.Error("survey not seen above the box")
	}
	if surveyOverBox(promptFixture(t, "lc3-agents-listed-main-stopped.txt")) {
		t.Error("survey seen where there is none")
	}
}
