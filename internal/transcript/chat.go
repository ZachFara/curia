package transcript

import (
	"bytes"
	"encoding/json"
	"errors"
	"html"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/sanitize"
)

const (
	chatWindowBytes = 2 << 20 // how much of the file one Chat call reads
	chatTextRunes   = 8000    // one entry's text
	chatArgRunes    = 120
	chatMoreRunes   = 4096 // how much of a tool's input or result shows before "show all"
)

var agentIDRe = regexp.MustCompile(`agentId: ([A-Za-z0-9_-]{1,64})`)

// Entry is one displayed item of a conversation. Kind is user, assistant,
// tool (one line: Tool and Text, a short argument), error (a failed tool
// call) or ask (an AskUserQuestion: Text is the question, Answer the reply).
//
// A tool entry also carries what the call did, for the page to open up: ID (the
// tool_use id), Input (the input as indented JSON) and Result, each cut at
// chatMoreRunes with the rest in InputMore and ResultMore, and Agent (the
// sub-agent id an Agent call's result names, "" if none).
type Entry struct {
	Kind, Tool, Text, Answer string
	Error                    bool
	ID, Input, InputMore     string
	Result, ResultMore       string
	Agent                    string
	At                       time.Time // the line's timestamp; zero when it has none
}

// Window is a window of a conversation: Entries oldest first, and Earlier, the
// byte offset to pass as before for the entries above them (0: none).
type Window struct {
	Entries []Entry
	Earlier int64
}

type chatBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Name      string          `json:"name"`
	ID        string          `json:"id"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Input     json.RawMessage `json:"input"`
	Content   json.RawMessage `json:"content"`
}

// Chat reads up to n entries that end before byte offset before (0: the end
// of the file) from the transcript at path, reading at most chatWindowBytes.
// Text is cleaned and bounded; tool results are not shown except an error
// marker and the answer to an AskUserQuestion. A missing or irregular file
// yields an empty Chat.
func Chat(path string, before int64, n int) (Window, error) {
	data, start, err := chatRead(path, before)
	if err != nil || data == nil {
		return Window{}, err
	}
	return chatWindow(data, start, n), nil
}

// ChatTail is the last chatWindowBytes of the transcript at path, from a
// line start: what a finished sub-agent keeps (nil for a missing file).
func ChatTail(path string) ([]byte, error) {
	data, _, err := chatRead(path, 0)
	return data, err
}

// ChatBlob is Chat over a kept ChatTail instead of a file.
func ChatBlob(blob string, before int64, n int) Window {
	if before > 0 && before < int64(len(blob)) {
		blob = blob[:before]
	}
	return chatWindow([]byte(blob), 0, n)
}

// chatWindow is the last n entries of data, whose first byte is at offset start.
func chatWindow(data []byte, start int64, n int) Window {
	var out Window
	type group struct {
		off int64
		es  []Entry
	}
	var groups []group
	calls := map[string][2]int{} // tool_use_id -> group, entry (asks and tool calls)
	off := start
	// shortcut: a window with no explicit isSidechain:false line is taken to be a
	// sub-agent's own file (every line sidechain); upgrade if main files ever omit it.
	hideSide := bytes.Contains(data, []byte(`"isSidechain":false`))
	for _, l := range bytes.SplitAfter(data, []byte("\n")) {
		es := chatLine(l, hideSide, func(id, result string) {
			if a, ok := calls[id]; ok {
				groups[a[0]].es[a[1]].setResult(result)
			}
		}, func(id string, i int) { calls[id] = [2]int{len(groups), i} })
		if len(es) > 0 {
			groups = append(groups, group{off, es})
		}
		off += int64(len(l))
	}
	count, first := 0, len(groups)
	for first > 0 && count < n {
		first--
		count += len(groups[first].es)
	}
	for _, g := range groups[first:] {
		out.Entries = append(out.Entries, g.es...)
	}
	if first < len(groups) && groups[first].off > 0 {
		out.Earlier = groups[first].off
	}
	return out
}

// chatRead is the bytes of the window ending before byte offset before (0: the
// end), starting at a line, and the offset of the first byte; nil for a
// missing or irregular file.
func chatRead(path string, before int64) ([]byte, int64, error) {
	f, err := os.Open(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, wrap("open transcript", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, wrap("stat transcript", err)
	}
	end := info.Size()
	if before > 0 && before < end {
		end = before
	}
	start := max(end-chatWindowBytes, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, start, end-start))
	if err != nil {
		return nil, 0, wrap("read transcript", err)
	}
	if start > 0 { // the first line is cut: drop it
		cut := bytes.IndexByte(data, '\n') + 1
		if cut == 0 {
			cut = len(data)
		}
		data, start = data[cut:], start+int64(cut)
	}
	if data == nil {
		data = []byte{}
	}
	return data, start, nil
}

// chatLine is the entries of one transcript line. ask registers an ask entry
// (by tool_use_id and its index in the result); answer is called with a tool
// result's text for a tool_use_id.
func chatLine(data []byte, hideSide bool, answer func(id, text string), ask func(id string, i int)) []Entry {
	var l struct {
		Type        string `json:"type"`
		IsMeta      bool   `json:"isMeta"`
		IsSidechain bool   `json:"isSidechain"`
		Timestamp   string `json:"timestamp"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(data, &l) != nil || l.IsMeta || (l.IsSidechain && hideSide) || (l.Type != "user" && l.Type != "assistant") {
		return nil
	}
	var blocks []chatBlock
	var s string
	if json.Unmarshal(l.Message.Content, &s) == nil {
		blocks = []chatBlock{{Type: "text", Text: s}}
	} else if json.Unmarshal(l.Message.Content, &blocks) != nil {
		return nil
	}
	var out []Entry
	for _, b := range blocks {
		if e, ok := chatBlockEntry(b, l.Type, answer); ok {
			if e.Kind == "ask" || e.Kind == "tool" {
				ask(b.ID, len(out))
			}
			e.At, _ = time.Parse(time.RFC3339Nano, l.Timestamp) // a bad stamp leaves At zero
			out = append(out, e)
		}
	}
	return out
}

func chatBlockEntry(b chatBlock, lineType string, answer func(id, text string)) (Entry, bool) {
	switch {
	case b.Type == "text" && lineType == "user" && strings.HasPrefix(b.Text, "<task-notification>"):
		return Entry{Kind: "note", Text: chatNote(b.Text)}, true
	case b.Type == "text" && lineType == "user" && strings.HasPrefix(b.Text, "<command-name>"), b.Type == "text" && lineType == "user" && strings.HasPrefix(b.Text, "<local-command-stdout>"):
		return chatTagged(b.Text)
	case b.Type == "text":
		t := chatText(b.Text)
		return Entry{Kind: lineType, Text: t}, t != ""
	case b.Type == "tool_use" && lineType == "assistant":
		return chatTool(b), true
	case b.Type == "tool_result" && b.IsError:
		return Entry{Kind: "error", Text: "tool error", Error: true}, true
	case b.Type == "tool_result":
		answer(b.ToolUseID, resultText(b.Content))
	}
	return Entry{}, false
}

// chatTagged is a user line Claude Code wrote around a slash command: the command as typed, or its output as a note.
func chatTagged(s string) (Entry, bool) {
	if strings.HasPrefix(s, "<command-name>") {
		t := chatCommand(s)
		return Entry{Kind: "user", Text: t}, t != ""
	}
	t := sanitize.Line(html.UnescapeString(tagBody(s, "local-command-stdout")), chatArgRunes)
	return Entry{Kind: "note", Text: t}, t != ""
}

// tagBody is the text between <tag> and </tag> in s ("" if absent).
func tagBody(s, tag string) string {
	_, rest, _ := strings.Cut(s, "<"+tag+">")
	body, _, _ := strings.Cut(rest, "</"+tag+">")
	return strings.TrimSpace(body)
}

// chatCommand is a slash command as the owner typed it: Claude Code stores it as
// <command-name>/model</command-name> ... <command-args>haiku</command-args>.
func chatCommand(s string) string {
	name := tagBody(s, "command-name")
	if name == "" {
		return ""
	}
	return sanitize.Line(html.UnescapeString(strings.TrimSpace(name+" "+tagBody(s, "command-args"))), chatArgRunes)
}

// chatNote is a background-task notification as one line: its <summary>, or a
// generic line when it has none. Claude Code sends these as user messages.
func chatNote(s string) string {
	_, rest, ok := strings.Cut(s, "<summary>")
	sum, _, _ := strings.Cut(rest, "</summary>")
	if !ok || strings.TrimSpace(sum) == "" {
		return "A background task finished"
	}
	return sanitize.Line(html.UnescapeString(sum), chatArgRunes)
}

// chatText is sanitize.Text that keeps each line's indentation (a tab is four
// spaces, at most 32 kept), which code and nested lists need; the rest of every
// line is cleaned by sanitize.Line, which also collapses runs of spaces inside it.
func chatText(s string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), "\n")
	out, blanks := lines[:0], 0
	for _, l := range lines {
		body := strings.TrimLeft(l, " \t")
		indent := strings.NewReplacer("\t", "    ").Replace(l[:len(l)-len(body)])
		if body = sanitize.Line(body, chatTextRunes); body == "" {
			if blanks++; blanks > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blanks = 0
		out = append(out, indent[:min(len(indent), 32)]+body)
	}
	res := []rune(strings.Trim(strings.Join(out, "\n"), "\n"))
	if len(res) > chatTextRunes {
		res = append(res[:chatTextRunes-1], '…')
	}
	return string(res)
}

// chatTool is a tool call as one line: the name and a short argument.
func chatTool(b chatBlock) Entry {
	var in struct {
		Command, Pattern, Description, URL string
		FilePath                           string `json:"file_path"`
		NotebookPath                       string `json:"notebook_path"`
		Questions                          []struct{ Question string }
	}
	_ = json.Unmarshal(b.Input, &in)
	in.FilePath = strings.Join([]string{in.FilePath, in.NotebookPath}, "")
	if b.Name == "AskUserQuestion" && len(in.Questions) > 0 {
		return Entry{Kind: "ask", Tool: b.Name, Text: chatText(in.Questions[0].Question)}
	}
	arg := ""
	for _, c := range []string{in.Command, in.FilePath, in.Pattern, in.Description, in.URL} {
		if c != "" {
			arg = c
			break
		}
	}
	e := Entry{Kind: "tool", Tool: sanitize.Line(b.Name, 40), Text: sanitize.Line(FirstLine(arg), chatArgRunes), ID: sanitize.Line(b.ID, 80)}
	var pretty bytes.Buffer
	if json.Indent(&pretty, b.Input, "", "  ") == nil {
		e.Input, e.InputMore = cutMore(chatText(pretty.String()))
	}
	return e
}

// setResult records a tool result: an ask's one-line answer, a call's text and
// the sub-agent an Agent call started.
func (e *Entry) setResult(result string) {
	if e.Kind == "ask" {
		e.Answer = sanitize.Line(FirstLine(result), chatArgRunes)
	}
	e.Result, e.ResultMore = cutMore(chatText(result))
	e.Agent = AgentID(result)
}

// AgentID is the sub-agent id an Agent call's result text names ("agentId: x"), "" if none.
func AgentID(result string) string {
	if m := agentIDRe.FindStringSubmatch(result); m != nil {
		return m[1]
	}
	return ""
}

// AgentLinks maps the tool_use id of each Agent call in the recent end of the
// transcript to the sub-agent id its result named.
func AgentLinks(path string) map[string]string {
	w, _ := Chat(path, 0, 400) // an unreadable transcript links nothing
	out := map[string]string{}
	for _, e := range w.Entries {
		if e.ID != "" && e.Agent != "" {
			out[e.ID] = e.Agent
		}
	}
	return out
}

// cutMore splits s at chatMoreRunes: what shows at once, and the rest.
func cutMore(s string) (head, more string) {
	r := []rune(s)
	if len(r) <= chatMoreRunes {
		return s, ""
	}
	return string(r[:chatMoreRunes]), string(r[chatMoreRunes:])
}
