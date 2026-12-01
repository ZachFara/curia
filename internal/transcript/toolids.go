package transcript

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// toolIDBytes is how much of a sub-agent transcript's end ToolUseIDs reads.
const toolIDBytes = 4 << 20

type toolIDCached struct {
	key liveKey
	ids []string
}

var (
	toolIDMu    sync.Mutex
	toolIDCache = map[string]toolIDCached{} // shortcut: never evicted, like liveCache; bound it if a server runs for months
)

// ToolUseIDs is the id of every tool call in the last toolIDBytes of the
// transcript at path: the ids a hook event of that agent carries as
// tool_use_id. It rereads only when the file's size or modification time
// changed. A missing or irregular file gives none and no error.
func ToolUseIDs(path string) ([]string, error) {
	path = filepath.Clean(path)
	f, err := os.Open(path)
	if err != nil {
		return nil, nil // a transcript that is not there yet is not an error
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil
	}
	key := liveKey{info.Size(), info.ModTime()}
	toolIDMu.Lock()
	c, ok := toolIDCache[path]
	toolIDMu.Unlock()
	if ok && c.key == key {
		return c.ids, nil
	}
	start := max(info.Size()-toolIDBytes, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return nil, wrap("read transcript", err)
	}
	if start > 0 { // the first line is cut: drop it
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	var ids []string
	for _, line := range bytes.Split(data, []byte("\n")) {
		var l struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		var blocks []chatBlock
		if json.Unmarshal(line, &l) != nil || l.Type != "assistant" || json.Unmarshal(l.Message.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			if b.Type == "tool_use" && b.ID != "" {
				ids = append(ids, b.ID)
			}
		}
	}
	toolIDMu.Lock()
	toolIDCache[path] = toolIDCached{key, ids}
	toolIDMu.Unlock()
	return ids, nil
}
