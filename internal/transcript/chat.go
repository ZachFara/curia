package transcript

import (
	"bytes"
	"encoding/json"
	"errors"
	"html"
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
	lines, err := chatRead(path, before)
	if err != nil || lines == nil {
		return Window{}, err
	}
	return chatWindow(lines, n), nil
}

// ChatTail is the recent end of the transcript at path, from a line start
// (image lines reduced): what a finished sub-agent keeps (nil for a missing file).
func ChatTail(path string) ([]byte, error) {
	lines, err := chatRead(path, 0)
	if err != nil || lines == nil {
		return nil, err
	}
	out := []byte{}
	for _, l := range lines {
		out = append(out, l.b...)
	}
	return out, nil
}

// ChatBlob is Chat over a kept ChatTail instead of a file.
func ChatBlob(blob string, before int64, n int) Window {
	if before > 0 && before < int64(len(blob)) {
		blob = blob[:before]
	}
	var lines []rawLine
	off := int64(0)
	for _, l := range bytes.SplitAfter([]byte(blob), []byte("\n")) {
		lines = append(lines, rawLine{off, l})
		off += int64(len(l))
	}
	return chatWindow(lines, n)
}

// rawLine is one transcript line (with its newline) and its byte offset in the file.
type rawLine struct {
	off int64
	b   []byte
}

// chatWindow is the last n entries of lines.
func chatWindow(lines []rawLine, n int) Window {
	var out Window
	type group struct {
		off int64
		es  []Entry
	}
	var groups []group
	calls := map[string][2]int{} // tool_use_id -> group, entry (asks and tool calls)
	// shortcut: a window with no explicit isSidechain:false line is taken to be a
	// sub-agent's own file (every line sidechain); upgrade if main files ever omit it.
	hideSide := false
	for _, l := range lines {
		if hideSide = bytes.Contains(l.b, []byte(`"isSidechain":false`)); hideSide {
			break
		}
	}
	for _, l := range lines {
		es := chatLine(l.b, hideSide, func(id, result string) {
			if a, ok := calls[id]; ok {
				groups[a[0]].es[a[1]].setResult(result)
			}
		}, func(id string, i int) { calls[id] = [2]int{len(groups), i} })
		if len(es) > 0 {
			groups = append(groups, group{l.off, es})
		}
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

const (
	chatBlockBytes = 1 << 20  // one backward read
	chatScanBytes  = 64 << 20 // most a Chat call scans, image lines included
	chatBigLine    = 64 << 10 // a line this long with an image is not decoded
	chatMaxCarry   = 8 << 20  // a longer line is dropped unread
)

var toolUseIDKey = []byte(`"tool_use_id":"`)

// chatRead is the lines of the window ending before byte offset before (0: the
// end), oldest first, each whole; nil for a missing or irregular file. It reads
// backwards until chatWindowBytes of lines are kept or chatScanBytes scanned. A
// long line holding an image becomes a short tool result "[image]" without being
// decoded, so screenshots do not crowd out the conversation.
func chatRead(path string, before int64) ([]rawLine, error) {
	f, err := os.Open(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap("open transcript", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, wrap("stat transcript", err)
	}
	pos := info.Size()
	if before > 0 && before < pos {
		pos = before
	}
	var sc chatScan
	for pos > 0 && sc.kept < chatWindowBytes && sc.scanned < chatScanBytes {
		start := max(pos-chatBlockBytes, 0)
		buf := make([]byte, int(pos-start)+len(sc.carry))
		if _, err := f.ReadAt(buf[:pos-start], start); err != nil {
			return nil, wrap("read transcript", err)
		}
		copy(buf[pos-start:], sc.carry)
		sc.scanned += int(pos - start)
		pos = start
		sc.block(buf, start)
	}
	lines := sc.lines
	if lines == nil {
		lines = []rawLine{}
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines, nil
}

// chatScan is the state of reading a file backwards: lines newest first.
type chatScan struct {
	lines         []rawLine
	kept, scanned int
	carry         []byte // the cut start of a line whose beginning is still to read
	skipping      bool   // carry grew too long: drop that line
}

// block takes the lines of buf (whose first byte is at offset start) from the end.
func (sc *chatScan) block(buf []byte, start int64) {
	sc.carry = nil
	e := len(buf)
	for e > 0 && sc.kept < chatWindowBytes {
		i := bytes.LastIndexByte(buf[:e-1], '\n')
		if i < 0 && start > 0 {
			break // the line starts in an earlier block
		}
		if !sc.skipping {
			if l, ok := chatReduce(buf[i+1 : e]); ok {
				sc.lines, sc.kept = append(sc.lines, rawLine{start + int64(i+1), l}), sc.kept+len(l)
			}
		}
		sc.skipping, e = false, i+1
	}
	if e > 0 && start > 0 && sc.kept < chatWindowBytes {
		if sc.carry = buf[:e]; len(sc.carry) > chatMaxCarry {
			sc.carry, sc.skipping = nil, true
		}
	}
}

// chatReduce is l, or for a long image line a stub tool result (false: drop it).
func chatReduce(l []byte) ([]byte, bool) {
	if len(l) < chatBigLine || !bytes.Contains(l, []byte(`"type":"image"`)) {
		return l, true
	}
	_, rest, ok := bytes.Cut(l, toolUseIDKey)
	id, _, _ := bytes.Cut(rest, []byte(`"`))
	if !ok || len(id) > 80 || bytes.ContainsAny(id, "\\") {
		return nil, false
	}
	return []byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + string(id) + `","content":"[image]"}]}}` + "\n"), true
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
		Attachment struct {
			Type        string `json:"type"`
			Prompt      string `json:"prompt"`
			CommandMode string `json:"commandMode"`
		} `json:"attachment"`
	}
	if json.Unmarshal(data, &l) != nil || l.IsMeta || (l.IsSidechain && hideSide) {
		return nil
	}
	if l.Type == "attachment" { // a message typed mid-turn: Claude Code records it as a queued_command attachment
		return chatQueued(l.Attachment.Type, l.Attachment.CommandMode, l.Attachment.Prompt, l.Timestamp)
	}
	if l.Type != "user" && l.Type != "assistant" {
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

// chatQueued is the user entry for a prompt the owner typed while the agent worked.
func chatQueued(typ, mode, prompt, stamp string) []Entry {
	t := chatText(prompt)
	if typ != "queued_command" || mode != "prompt" || t == "" {
		return nil
	}
	at, _ := time.Parse(time.RFC3339Nano, stamp) // a bad stamp leaves At zero
	return []Entry{{Kind: "user", Text: t, At: at}}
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
