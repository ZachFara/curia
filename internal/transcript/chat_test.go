package transcript_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/transcript"
)

const chatFixture = `{"type":"user","message":{"content":"fix the build"}}
{"type":"user","isMeta":true,"message":{"content":"meta noise"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"On it.\n` + "```" + `\nx := 1\n` + "```" + `"},{"type":"thinking","thinking":"secret"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./...\nsecond line"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"FAIL"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Edit","input":{"file_path":"/r/a.go"}},{"type":"tool_use","id":"t3","name":"AskUserQuestion","input":{"questions":[{"question":"Which one?"}]}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"ok result text"},{"type":"tool_result","tool_use_id":"t3","content":"A: first"}]}}
not json at all
{"type":"assistant","message":{"content":"<escape>\u202e<b>"}}
`

func TestChatEntries(t *testing.T) {
	c, err := transcript.Chat(tempFile(t, []byte(chatFixture)), 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range c.Entries {
		got = append(got, fmt.Sprintf("%s|%s|%s|%v|%s", e.Kind, e.Tool, e.Text, e.Error, e.Answer))
	}
	want := []string{
		"user||fix the build|false|",
		"assistant||On it.\n```\nx := 1\n```|false|",
		"tool|Bash|go test ./...|false|",
		"error||tool error|true|",
		"tool|Edit|/r/a.go|false|",
		"ask|AskUserQuestion|Which one?|false|A: first",
		"assistant||<escape><b>|false|",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("entries:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestChatToolInputAndResult(t *testing.T) {
	c, err := transcript.Chat(tempFile(t, []byte(chatFixture)), 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	var edit transcript.Entry
	for _, e := range c.Entries {
		if e.Tool == "Edit" {
			edit = e
		}
	}
	if edit.ID != "t2" || edit.Result != "ok result text" || !strings.Contains(edit.Input, "\"file_path\": \"/r/a.go\"") {
		t.Errorf("edit = %+v", edit)
	}
}

func TestChatWindowAndBefore(t *testing.T) {
	var b strings.Builder
	for i := range 10 {
		fmt.Fprintf(&b, `{"type":"user","message":{"content":"m%d"}}`+"\n", i)
	}
	p := tempFile(t, []byte(b.String()))
	c, err := transcript.Chat(p, 0, 4)
	if err != nil || len(c.Entries) != 4 || c.Entries[0].Text != "m6" || c.Entries[3].Text != "m9" || c.Earlier == 0 {
		t.Fatalf("last window = %+v, %v", c, err)
	}
	c, err = transcript.Chat(p, c.Earlier, 4)
	if err != nil || len(c.Entries) != 4 || c.Entries[0].Text != "m2" || c.Entries[3].Text != "m5" {
		t.Fatalf("before window = %+v, %v", c, err)
	}
	c, _ = transcript.Chat(p, c.Earlier, 4)
	if len(c.Entries) != 2 || c.Entries[0].Text != "m0" || c.Earlier != 0 {
		t.Errorf("first window = %+v", c)
	}
}

func TestChatCommandTagsAndTimestamp(t *testing.T) {
	fx := `{"type":"user","timestamp":"2026-12-01T01:25:00.123Z","message":{"content":"<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args>haiku</command-args>"}}
{"type":"user","message":{"content":"<local-command-stdout>Set model to haiku</local-command-stdout>"}}
`
	c, err := transcript.Chat(tempFile(t, []byte(fx)), 0, 10)
	if err != nil || len(c.Entries) != 2 {
		t.Fatalf("entries %+v, %v", c.Entries, err)
	}
	if e := c.Entries[0]; e.Kind != "user" || e.Text != "/model haiku" || e.At.IsZero() {
		t.Errorf("command entry = %+v", e)
	}
	if e := c.Entries[1]; e.Kind != "note" || e.Text != "Set model to haiku" {
		t.Errorf("stdout entry = %+v", e)
	}
}

func TestChatMissingFile(t *testing.T) {
	if c, err := transcript.Chat("/no/such/file.jsonl", 0, 10); err != nil || len(c.Entries) != 0 {
		t.Errorf("= %+v, %v", c, err)
	}
}

func TestChatKeepsIndentation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	line := `{"type":"assistant","message":{"content":[{"type":"text","text":"- a\n  - b\n` + "```" + `\nif x {\n\treturn\u001b[31m\n}\n` + "```" + `"}]}}` + "\n"
	if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := transcript.Chat(p, 0, 10)
	if err != nil || len(w.Entries) != 1 {
		t.Fatalf("Chat = %+v, %v", w, err)
	}
	if want := "- a\n  - b\n```\nif x {\n    return\n}\n```"; w.Entries[0].Text != want {
		t.Errorf("text = %q, want %q", w.Entries[0].Text, want)
	}
}

func TestChatNoteIsOneLine(t *testing.T) {
	src := `{"type":"user","message":{"content":"<task-notification>\n<task-id>x</task-id>\n<summary>Background command \"make &amp; test\" completed (exit code 0)</summary>\n</task-notification>"}}
{"type":"user","message":{"content":"<task-notification>no summary"}}
`
	c, err := transcript.Chat(tempFile(t, []byte(src)), 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range c.Entries {
		got = append(got, e.Kind+"|"+e.Text)
	}
	want := []string{`note|Background command "make & test" completed (exit code 0)`, "note|A background task finished"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("notes = %q", got)
	}
}

// A sub-agent's own file has isSidechain:true on every line; it must render.
func TestChatSubagentFile(t *testing.T) {
	path := filepath.Join("testdata", "subagent_sidechain.jsonl")
	want := "user|assistant|tool|assistant"
	kinds := func(es []transcript.Entry) string {
		var k []string
		for _, e := range es {
			k = append(k, e.Kind)
		}
		return strings.Join(k, "|")
	}
	c, err := transcript.Chat(path, 0, 200)
	if err != nil || kinds(c.Entries) != want {
		t.Errorf("Chat = %q, %v; want %q", kinds(c.Entries), err, want)
	}
	blob, err := transcript.ChatTail(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(transcript.ChatBlob(string(blob), 0, 200).Entries); got != want {
		t.Errorf("ChatBlob = %q; want %q", got, want)
	}
}

// In a main transcript, sidechain lines stay hidden.
func TestChatMainHidesSidechain(t *testing.T) {
	src := `{"type":"user","isSidechain":false,"message":{"content":"hi"}}` + "\n" +
		`{"type":"assistant","isSidechain":true,"message":{"content":"inner"}}` + "\n"
	c, err := transcript.Chat(tempFile(t, []byte(src)), 0, 200)
	if err != nil || len(c.Entries) != 1 {
		t.Errorf("entries = %+v, %v; want only the main line", c.Entries, err)
	}
}
