package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
)

// maxSummaryBytes is the largest sub-agent transcript Summarize reads; a
// larger one gets no summary (shortcut: no tail-only totals, add them if
// real sub-agent transcripts pass 16 MiB).
const maxSummaryBytes = 16 << 20

// Summary is what a sub-agent's whole transcript says, in counts and names
// only (decision 0045: no transcript text).
type Summary struct {
	Model     string
	TokensIn  int64 // input plus cache-creation tokens, each assistant message once
	TokensOut int64
	ToolCalls int
	LastTool  string
	Found     bool // any assistant line was counted
	ToolError bool // the last tool result was an error
}

type summaryLine struct {
	Type    string `json:"type"`
	Message struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Usage   *summaryUsage   `json:"usage"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type summaryUsage struct {
	usage
	Output int64 `json:"output_tokens"`
}

type block struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	IsError bool   `json:"is_error"`
}

// Summarize reads the transcript at path once and totals it. A missing file
// or one over maxSummaryBytes yields an empty Summary and no error.
func Summarize(path string) (Summary, error) {
	f, info, err := openTranscript(path)
	if f == nil {
		return Summary{}, err
	}
	defer func() { _ = f.Close() }()
	if info.Size() > maxSummaryBytes {
		return Summary{}, nil
	}
	r := bufio.NewReaderSize(bounded(f, info.Size()), 64<<10)
	var sum Summary
	perMessage := map[string]summaryUsage{} // a message is one line per content block, each repeating its usage
	var buf []byte
	for {
		data, _, complete, rerr := readLine(r, &buf)
		if rerr != nil {
			return sum, fmt.Errorf("read transcript: %w", rerr)
		}
		if !complete {
			break
		}
		if data != nil {
			sum.add(data, perMessage)
		}
	}
	for _, u := range perMessage {
		sum.TokensIn += clamp(clamp(u.Input) + clamp(u.CacheCreation))
		sum.TokensOut += clamp(u.Output)
	}
	return sum, nil
}

func (s *Summary) add(data []byte, perMessage map[string]summaryUsage) {
	if !bytes.Contains(data, []byte(`"assistant"`)) && !bytes.Contains(data, []byte(`"tool_result"`)) {
		return
	}
	var l summaryLine
	if json.Unmarshal(data, &l) != nil {
		return
	}
	var blocks []block
	_ = json.Unmarshal(l.Message.Content, &blocks) // a plain-string content has no blocks
	if l.Type == "user" {
		for _, b := range blocks {
			if b.Type == "tool_result" {
				s.ToolError = b.IsError
			}
		}
		return
	}
	if l.Type != "assistant" || l.Message.Usage == nil || l.Message.Model == syntheticModel {
		return
	}
	s.Found, s.Model = true, l.Message.Model
	key := l.Message.ID
	if key == "" {
		key = fmt.Sprint(len(perMessage)) // no id: every line counts
	}
	perMessage[key] = *l.Message.Usage
	for _, b := range blocks {
		if b.Type == "tool_use" {
			s.ToolCalls++
			s.LastTool = b.Name
		}
	}
}
