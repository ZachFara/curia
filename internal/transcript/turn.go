package transcript

import (
	"bytes"
	"encoding/json"
)

// CalledThisTurn reports whether the assistant called the tool named tool
// since the user's last prompt, reading the same bounded window Chat does. A
// prompt is a user line that is not meta, not a sub-agent's and not only
// tool results. It errs towards true: a missing file, an unreadable one, or
// a window that cut the turn's start report only what they can see.
func CalledThisTurn(path, tool string) bool {
	data, _, err := chatRead(path, 0)
	if err != nil {
		return true
	}
	called := false
	for _, l := range bytes.Split(data, []byte("\n")) {
		var e struct {
			Type        string `json:"type"`
			IsMeta      bool   `json:"isMeta"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(l, &e) != nil || e.IsMeta || e.IsSidechain {
			continue
		}
		var blocks []chatBlock
		if json.Unmarshal(e.Message.Content, &blocks) != nil { // string content: a typed prompt
			blocks = []chatBlock{{Type: "text"}}
		}
		for _, b := range blocks {
			switch {
			case e.Type == "user" && b.Type != "tool_result":
				called = false
			case e.Type == "assistant" && b.Type == "tool_use" && b.Name == tool:
				called = true
			}
		}
	}
	return called
}
