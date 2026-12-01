package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
)

// MIT-567: a sub-agent row keyed by its Agent call opens once linked to its agent id, and a finished
// one still opens from the copy kept at stop after Claude Code removed the file.
func TestCodeSubAgentLinkedAndKept(t *testing.T) {
	f, cookie, _ := codeFix(t, true, "")
	s, _, _ := f.st.GetSession(context.Background(), "s1")
	sd := filepath.Join(filepath.Dir(s.TranscriptPath), "subagents")
	if err := os.MkdirAll(sd, 0o750); err != nil {
		t.Fatal(err)
	}
	line := func(text string) string {
		return `{"type":"assistant","message":{"content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	}
	if err := os.WriteFile(filepath.Join(sd, "agent-ag9.jsonl"), []byte(line("running words")), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := f.st.UpdateSessionTx(ctx, "s1", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
		for _, k := range []string{"toolu_a", "toolu_b"} {
			if err := tx.OpenSubagent(ctx, "s1", k, "Explore", "d "+k, serveT0); err != nil {
				return cur, err
			}
		}
		if err := tx.LinkSubagent(ctx, "s1", "toolu_a", "ag9"); err != nil {
			return cur, err
		}
		return cur, tx.CloseSubagent(ctx, "s1", "toolu_b", "Explore", model.SubagentStats{Chat: line("kept words")}, serveT0)
	}); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"toolu_a": "running words", "toolu_b": "kept words"} {
		if body := f.do(http.MethodGet, "/code/s1?agent="+key, cookie, nil).body; !strings.Contains(body, want) {
			t.Errorf("sub-agent %s view lacks %q", key, want)
		}
	}
	if main := f.do(http.MethodGet, "/code/s1", cookie, nil).body; !strings.Contains(main, `agent=toolu_a`) || !strings.Contains(main, `agent=toolu_b`) {
		t.Error("sidebar lacks links to both sub-agents")
	}
}
