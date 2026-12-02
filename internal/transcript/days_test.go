package transcript_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/transcript"
)

func TestDays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	body := `{"type":"user","timestamp":"2026-11-20T10:00:00Z","message":{"content":"do it"}}
{"type":"assistant","timestamp":"2026-11-20T10:00:10Z","message":{"id":"m1","model":"x","usage":{"input_tokens":1,"cache_creation_input_tokens":10,"cache_read_input_tokens":9999,"output_tokens":2},"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}
{"type":"assistant","timestamp":"2026-11-20T10:00:12Z","message":{"id":"m1","model":"x","usage":{"input_tokens":1,"cache_creation_input_tokens":10,"cache_read_input_tokens":9999,"output_tokens":5},"content":[{"type":"text","text":"ok"}]}}
{"type":"user","timestamp":"2026-11-20T10:50:00Z","message":{"content":"next"}}
{"type":"assistant","timestamp":"2026-11-21T09:00:00Z","message":{"id":"m2","model":"x","usage":{"input_tokens":4,"output_tokens":6},"content":[]}}
not json
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := transcript.Days(path, 30*time.Minute)
	if err != nil || len(got) != 2 {
		t.Fatalf("Days = %+v, %v; want 2 days", got, err)
	}
	d20, d21 := got[time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)], got[time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)]
	// 12 s of work; the gap before the owner's second prompt is capped at 30 min of waiting on the owner.
	if d20.Working != 12*time.Second || d20.WaitingMe != 30*time.Minute || d20.Weight != 16 || d20.ToolCalls != 1 || d20.OwnerPrompts != 2 {
		t.Errorf("20 Nov = %+v", d20)
	}
	if d21.Working != 30*time.Minute || d21.Weight != 10 || d21.OwnerPrompts != 0 {
		t.Errorf("21 Nov = %+v", d21)
	}
	if none, err := transcript.Days(filepath.Join(t.TempDir(), "none"), time.Hour); err != nil || len(none) != 0 {
		t.Errorf("missing file: %v, %v; want none", none, err)
	}
}
