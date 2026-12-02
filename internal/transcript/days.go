package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// maxDaysBytes is the largest transcript Days reads; a larger one gets no days (shortcut: no tail-only
// totals, raise it if real transcripts pass 256 MiB).
const maxDaysBytes = 256 << 20

// Day is what one UTC day of a transcript says, in counts and durations only (decision 0045).
type Day struct {
	// Working is the time before assistant lines and tool results; WaitingMe the time before the owner's
	// prompts. Each gap is capped at the idle cap and counted on the day of its later line.
	Working, WaitingMe time.Duration
	// Weight is input plus cache-creation plus output tokens, each assistant message once: what the day's
	// share of the session's cost is judged by (cache reads are left out, they cost a tenth).
	Weight       int64
	ToolCalls    int
	OwnerPrompts int
}

type dayLine struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	IsMeta    bool      `json:"isMeta"`
	Message   struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Usage   *summaryUsage   `json:"usage"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// Days reads the transcript at path once and totals it by UTC day. A missing file or one over
// maxDaysBytes yields no days and no error; an unreadable line is skipped.
func Days(path string, idleCap time.Duration) (map[time.Time]*Day, error) {
	f, info, err := openTranscript(path)
	if f == nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if info.Size() > maxDaysBytes {
		return nil, nil
	}
	r := bufio.NewReaderSize(bounded(f, info.Size()), 64<<10)
	acc := dayAcc{days: map[time.Time]*Day{}, idleCap: idleCap}
	var buf []byte
	for {
		data, _, complete, rerr := readLine(r, &buf)
		if rerr != nil {
			return acc.days, fmt.Errorf("read transcript: %w", rerr)
		}
		if !complete {
			break
		}
		if data != nil {
			acc.add(data)
		}
	}
	acc.commit()
	return acc.days, nil
}

type dayAcc struct {
	days    map[time.Time]*Day
	idleCap time.Duration
	prev    time.Time
	// msg is the assistant message being read: its lines repeat its usage and the last one counts.
	msg struct {
		id     string
		day    time.Time
		weight int64
	}
}

func (a *dayAcc) day(t time.Time) *Day {
	d := t.UTC().Truncate(24 * time.Hour)
	if a.days[d] == nil {
		a.days[d] = &Day{}
	}
	return a.days[d]
}

func (a *dayAcc) commit() {
	if a.msg.id != "" {
		a.day(a.msg.day).Weight += a.msg.weight
	}
	a.msg.id = ""
}

func (a *dayAcc) add(data []byte) {
	if !bytes.Contains(data, []byte(`"timestamp"`)) {
		return
	}
	var l dayLine
	if json.Unmarshal(data, &l) != nil || l.Timestamp.IsZero() || l.IsMeta || (l.Type != "user" && l.Type != "assistant") {
		return
	}
	owner := l.Type == "user" && !bytes.Contains(l.Message.Content, []byte(`"tool_result"`))
	d := a.day(l.Timestamp)
	if l.Timestamp.After(a.prev) && !a.prev.IsZero() {
		gap := min(l.Timestamp.Sub(a.prev), a.idleCap)
		if owner {
			d.WaitingMe += gap
		} else {
			d.Working += gap
		}
	}
	a.prev = l.Timestamp
	switch {
	case owner:
		d.OwnerPrompts++
	case l.Type == "assistant":
		a.assistant(l, d)
	}
}

func (a *dayAcc) assistant(l dayLine, d *Day) {
	u := l.Message.Usage
	if u == nil || l.Message.Model == syntheticModel {
		return
	}
	if l.Message.ID == "" || l.Message.ID != a.msg.id {
		a.commit()
		a.msg.id = l.Message.ID
		if a.msg.id == "" {
			a.msg.id = "-" // no id: every line counts
		}
	}
	a.msg.day, a.msg.weight = l.Timestamp.UTC().Truncate(24*time.Hour), clamp(clamp(u.Input)+clamp(u.CacheCreation))+clamp(u.Output)
	var blocks []block
	_ = json.Unmarshal(l.Message.Content, &blocks) // a plain-string content has no blocks
	for _, b := range blocks {
		d.ToolCalls += b2i(b.Type == "tool_use")
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
