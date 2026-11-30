package hook

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/transcript"
)

const chatChoiceReason = "Curia: your last message offers the user a choice in chat. Do not ask it in chat. " +
	"Raise it as a Curia decision ticket with request_decision (2 to 4 options, your recommendation, a short rationale), " +
	"in the mode the curia-decisions skill's rules give: blocking when it is costly or impossible to undo, otherwise assume and keep working. " +
	"If it was not a real judgment call, say so in one line and stop."

var (
	letterOption = regexp.MustCompile(`(?m)^\s*(?:[-*]\s+)?(?:\*\*)?(?:Option\s+([A-D])\b|([A-D])(?:[).:]|\*\*))`)
	numberOption = regexp.MustCompile(`(?m)^\s*([1-9])[.)]\s`)
	askPhrases   = []string{"your call", "decision for you", "which do you want", "which would you", "should i", "do you want me to", "which option"}
)

// offersChoice reports whether text lays out options as labeled choices
// and asks the user to pick. It errs towards false: letters need A and B, a
// numbered list needs 1 and 2 under a line with a question mark.
func offersChoice(text string) bool {
	lower := strings.ToLower(text)
	asks := strings.Contains(text, "?")
	for _, p := range askPhrases {
		asks = asks || strings.Contains(lower, p)
	}
	if !asks {
		return false
	}
	letters := map[string]bool{}
	for _, m := range letterOption.FindAllStringSubmatch(text, -1) {
		letters[m[1]+m[2]] = true
	}
	if letters["A"] && letters["B"] {
		return true
	}
	nums := numberOption.FindAllStringSubmatchIndex(text, -1)
	if len(nums) < 2 || text[nums[0][2]:nums[0][3]] != "1" || text[nums[1][2]:nums[1][3]] != "2" {
		return false
	}
	return strings.Contains(text[:nums[0][0]], "?")
}

// stopHookActive is a Stop payload's stop_hook_active: true on the re-run
// after a block.
func stopHookActive(payload []byte) bool {
	var p struct {
		Active bool `json:"stop_hook_active"`
	}
	_ = json.Unmarshal(payload, &p)
	return p.Active
}

// chatChoiceBlock is the Stop reason that tells the agent to raise a ticket,
// or "" when the turn did not end by offering a choice in chat. The cheap
// text test runs first, so the transcript is read only for a likely menu.
func chatChoiceBlock(ev model.Event, payload []byte, cfg config.Config) string {
	if !cfg.CatchChatChoices || ev.Agent == model.AgentCodex || stopHookActive(payload) || !offersChoice(ev.LastAssistantMessage) {
		return ""
	}
	if transcript.CalledThisTurn(ev.TranscriptPath, "mcp__curia__request_decision") {
		return ""
	}
	return chatChoiceReason
}
