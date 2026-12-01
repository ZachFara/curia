package transcript

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/sanitize"
)

const (
	liveBytes     = 64 << 10 // how much of the file's end Live reads
	liveStatusMax = 120
	liveToolArg   = 60
)

// LiveStatus is what the end of a running sub-agent's transcript says now.
type LiveStatus struct {
	Line   string    // last assistant text line, else "Tool: argument"; "" when neither is in the tail
	Tokens int64     // the latest usage entry's input, cache and output tokens (the context so far, not a run total)
	Tool   string    // name of the last tool call in the tail ("" when none)
	Mod    time.Time // when the file last grew
}

type liveKey struct {
	size int64
	mod  time.Time
}

type liveCached struct {
	key liveKey
	st  LiveStatus
}

var (
	liveMu    sync.Mutex
	liveCache = map[string]liveCached{} // shortcut: never evicted, one small entry per sub-agent file seen; add a bound if a server runs for months
)

// Live reads at most the last liveBytes of the transcript at path (no full
// parse) and returns its latest activity. It rereads only when the file's size
// or modification time changed. A missing or irregular file yields the zero
// LiveStatus and no error.
func Live(path string) (LiveStatus, error) {
	path = filepath.Clean(path)
	f, err := os.Open(path)
	if err != nil {
		return LiveStatus{}, nil // a transcript that is not there yet is not an error
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return LiveStatus{}, nil
	}
	key := liveKey{info.Size(), info.ModTime()}
	liveMu.Lock()
	c, ok := liveCache[path]
	liveMu.Unlock()
	if ok && c.key == key {
		return c.st, nil
	}
	start := max(info.Size()-liveBytes, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return LiveStatus{}, wrap("read transcript", err)
	}
	if start > 0 { // the first line is cut: drop it
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	st := liveParse(data)
	st.Mod = info.ModTime()
	liveMu.Lock()
	liveCache[path] = liveCached{key, st}
	liveMu.Unlock()
	return st, nil
}

func liveParse(data []byte) LiveStatus {
	var st LiveStatus
	for _, line := range bytes.Split(data, []byte("\n")) {
		var l struct {
			Type    string `json:"type"`
			Message struct {
				Usage *struct {
					usage
					Output int64 `json:"output_tokens"`
				} `json:"usage"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &l) != nil || l.Type != "assistant" {
			continue // also skips a last line still being written
		}
		if u := l.Message.Usage; u != nil {
			st.Tokens = clamp(u.Input) + clamp(u.CacheRead) + clamp(u.CacheCreation) + clamp(u.Output)
		}
		var blocks []chatBlock
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if t := lastTextLine(b.Text); t != "" {
					st.Line = t
				}
			case "tool_use":
				e := chatTool(b)
				st.Tool = b.Name
				st.Line = sanitize.Line(e.Tool+": "+firstRunes(e.Text, liveToolArg), liveStatusMax)
			}
		}
	}
	return st
}

// lastTextLine is the last non-blank line of s, cleaned and bounded.
func lastTextLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := sanitize.Line(lines[i], liveStatusMax); t != "" {
			return t
		}
	}
	return ""
}

func firstRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// SubagentDescription is the description Claude Code recorded when it started
// sub-agent key, from the meta.json beside its transcript; "" when there is
// none (the lane then falls back to the id).
func SubagentDescription(sessionTranscript, key string) string {
	return sanitize.Line(subagentMeta(sessionTranscript, key).Description, liveStatusMax)
}

// SubagentToolUse is the tool_use id of the Agent call that started
// sub-agent agentID (the key of its row), from the same meta.json; "" if unknown.
func SubagentToolUse(sessionTranscript, agentID string) string {
	return sanitize.Line(subagentMeta(sessionTranscript, agentID).ToolUseID, 64)
}

type agentMeta struct {
	Description string
	ToolUseID   string `json:"toolUseId"`
}

func subagentMeta(sessionTranscript, key string) (m agentMeta) {
	p := SubagentPath(sessionTranscript, key)
	if p == "" {
		return m
	}
	f, err := os.Open(strings.TrimSuffix(p, ".jsonl") + ".meta.json")
	if err != nil {
		return m
	}
	defer func() { _ = f.Close() }()
	_ = json.NewDecoder(io.LimitReader(f, liveBytes)).Decode(&m) // a bad file is no meta
	return m
}

var agentKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// SubagentPath is where Claude Code keeps sub-agent key's transcript: a
// "subagents" directory beside the session's transcript file (the layout of
// the hook fixtures) or inside the directory named for the session. The first
// that exists wins; "" when the key is not a plain id or neither exists.
func SubagentPath(sessionTranscript, key string) string {
	if !agentKey.MatchString(key) || sessionTranscript == "" {
		return ""
	}
	dir := filepath.Dir(sessionTranscript)
	for _, d := range []string{filepath.Join(dir, strings.TrimSuffix(filepath.Base(sessionTranscript), ".jsonl"), "subagents"), filepath.Join(dir, "subagents")} {
		root, err := os.OpenRoot(d) // the file name cannot leave d
		if err != nil {
			continue
		}
		st, err := root.Stat("agent-" + key + ".jsonl")
		_ = root.Close()
		if err == nil && st.Mode().IsRegular() {
			return filepath.Join(d, "agent-"+key+".jsonl")
		}
	}
	return ""
}
