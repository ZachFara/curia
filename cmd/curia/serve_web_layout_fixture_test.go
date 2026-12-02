package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/tmux"
)

// layoutAgents gives s1 three running agents (with a live transcript tail) and twelve finished ones.
func layoutAgents(t *testing.T, f *servewebFix) {
	t.Helper()
	ctx := context.Background()
	err := f.st.UpdateSessionTx(ctx, "s1", func(tx *store.Tx, cur model.Session, _ bool) (model.Session, error) {
		for i := range 15 {
			if err := tx.OpenSubagent(ctx, "s1", fmt.Sprintf("a%d", i), fmt.Sprintf("Agent-%d", i), fmt.Sprintf("Check the store layer, part %d, and report what is slow", i), serveT0); err != nil {
				return cur, err
			}
			if i >= 3 {
				stats := model.SubagentStats{TokensIn: int64(40000 + i*1000), TokensOut: 2500, LastTool: "Grep", Failed: i == 5}
				if err := tx.CloseSubagent(ctx, "s1", "", fmt.Sprintf("Agent-%d", i), stats, serveT0.Add(time.Minute)); err != nil {
					return cur, err
				}
			}
		}
		return cur, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s, _, _ := f.st.GetSession(ctx, "s1")
	sd := filepath.Join(filepath.Dir(s.TranscriptPath), "subagents")
	if err := os.MkdirAll(sd, 0o750); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		live := fmt.Sprintf(`{"type":"assistant","message":{"usage":{"input_tokens":%d,"output_tokens":500},"content":[{"type":"text","text":"Waiting for the store-before.time profile to finish before comparing the two runs"}]}}`+"\n", 7000+i*3000)
		if err := os.WriteFile(filepath.Join(sd, fmt.Sprintf("agent-a%d.jsonl", i)), []byte(live), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestWriteLayoutFixtures renders real pages to $CURIA_LAYOUT_DIR with the real CSS and JS beside them,
// for scripts/check-layout-web.mjs (make check-layout-web). It does nothing unless the variable is set.
func TestWriteLayoutFixtures(t *testing.T) {
	dir := os.Getenv("CURIA_LAYOUT_DIR")
	if dir == "" {
		t.Skip("CURIA_LAYOUT_DIR not set")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	var lines strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&lines, `{"type":"user","message":{"content":"Question %d: %s"}}`+"\n", i, strings.Repeat("why does the layout scroll away? ", 6))
		fmt.Fprintf(&lines, `{"type":"assistant","message":{"content":[{"type":"text","text":"Answer %d. %s\n`+"```"+`\nx := %d\n`+"```"+`"},{"type":"tool_use","id":"t%d","name":"Bash","input":{"command":"go test ./..."}}]}}`+"\n", i, strings.Repeat("Here is a long reply with several sentences. ", 12), i, i)
		fmt.Fprintf(&lines, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t%d","content":"ok"}]}}`+"\n", i)
	}
	f, cookie, _ := codeFix(t, true, lines.String())
	layoutAgents(t, f)
	f.tm.Panes = append(f.tm.Panes, tmux.Pane{ID: "%7", Session: "work", WindowName: "curia-term-1"})
	// The info drawer open, as the strip's info button leaves it.
	open := strings.Replace(f.do(http.MethodGet, "/code/s1", cookie, nil).body, `<div class="code" data-split`, `<div class="code" data-split data-info`, 1)
	if err := root.WriteFile("code-info.html", []byte(open), 0o600); err != nil {
		t.Fatal(err)
	}
	layoutApp(t, f)
	for out, path := range map[string]string{"code-long.html": "/code/s1", "today.html": "/", "timeline.html": "/timeline", "sessions.html": "/sessions"} {
		if err := root.WriteFile(out, []byte(f.do(http.MethodGet, path, cookie, nil).body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.web.Term = true // the real terminal's page (MIT-549); no socket answers in the check
	if err := root.WriteFile("code-pty.html", []byte(f.do(http.MethodGet, "/code/s1", cookie, nil).body), 0o600); err != nil {
		t.Fatal(err)
	}
	f.web.Term = false
	// The terminal tab refetches this panel; the check serves it as a static file.
	f.tm.Styled = "hello from the shell" + strings.Repeat("\n", 80) // a real capture has a row per pane line, blank ones too
	if err := root.MkdirAll("p/code-one", 0o750); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("p/code-one/term", []byte(f.do(http.MethodGet, "/p/code-one/term?id=s1&pane=%257", cookie, nil).body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir("static", 0o750); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	writeVendor(t, root)
	for _, n := range []string{"web.css", "themes.css", "code.css", "app.js", "timeline.css", "overview.css", "charts.css"} {
		if b, err := servewebFiles.ReadFile("webtmpl/" + n); err == nil {
			if err := root.WriteFile("static/"+n, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// writeVendor puts the vendored xterm files where the page asks for them.
func writeVendor(t *testing.T, root *os.Root) {
	if err := root.MkdirAll("static/vendor", 0o750); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"xterm.js", "xterm.css", "addon-fit.js"} {
		b, err := servewebFiles.ReadFile("webtmpl/vendor/" + n)
		if err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile("static/vendor/"+n, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// layoutApp adds an idle app session with long values, as the Live table meets them.
func layoutApp(t *testing.T, f *servewebFix) {
	t.Helper()
	app := model.Session{ID: "app1", Agent: "claude", Cwd: "/private/tmp/claude-501/-Users-someone-Ark-Development-active/session", Repo: "/private/tmp/appdemo", Branch: "master", Model: "claude-opus-5-5", State: model.StateIdle, StartedAt: serveT0, UpdatedAt: serveT0, SeenAt: serveT0, LastUpdate: "Bash S=/private/tmp/claude-501/-Users-user1-Ark-Development-active/11ece379-1c56-49bb-9db5-a2048f9ecf08/scratchpad/run.sh --all --verbose"}
	if err := f.st.UpsertSession(context.Background(), app); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetSessionKind(context.Background(), "app1", model.SessionKindApp); err != nil {
		t.Fatal(err)
	}
}
