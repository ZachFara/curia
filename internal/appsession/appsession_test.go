package appsession

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestMain doubles as the fake claude: the tests start this binary with
// CURIA_FAKE_CLAUDE=1 and it speaks the stream-json lines recorded in
// docs/spikes/appsession. The real claude is never run.
func TestMain(m *testing.M) {
	if os.Getenv("CURIA_FAKE_CLAUDE") == "1" {
		fakeClaude()
		return
	}
	os.Exit(m.Run())
}

func fakeClaude() {
	sid := "unknown"
	for i, a := range os.Args {
		if (a == "--session-id" || a == "--resume") && i+1 < len(os.Args) {
			sid = os.Args[i+1]
		}
	}
	out := func(f string, a ...any) { fmt.Printf(f+"\n", a...) }
	out(`{"type":"system","subtype":"init","session_id":%q,"args":%q}`, sid, strings.Join(os.Args[1:], " "))
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var m struct {
			Type      string
			RequestID string `json:"request_id"`
			Message   struct{ Content string }
		}
		_ = json.Unmarshal(sc.Bytes(), &m)
		switch {
		case m.Type == "control_request":
			out(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`, m.RequestID)
		case m.Message.Content == "BIG":
			out(`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`, strings.Repeat("x", 3<<20))
		default:
			out(`{"type":"assistant","session_id":%q,"message":{"content":[{"type":"text","text":%q}]}}`, sid, m.Message.Content)
			out(`{"type":"result","subtype":"success","session_id":%q}`, sid)
		}
	}
	if os.Getenv("CURIA_FAKE_HANG") == "1" { // background tasks outlive stdin
		time.Sleep(time.Minute)
	}
}

func start(t *testing.T, o Options) *Session {
	t.Helper()
	o.Bin = os.Args[0]
	o.Env = append(o.Env, "CURIA_FAKE_CLAUDE=1")
	s, err := Start(context.Background(), t.TempDir(), "haiku", o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop() })
	return s
}

func next(t *testing.T, s *Session) Event {
	t.Helper()
	select {
	case e, ok := <-s.Events():
		if !ok {
			t.Fatal("events closed")
		}
		return e
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for event")
	}
	return Event{}
}

func TestSendInterruptStop(t *testing.T) {
	s := start(t, Options{MCPConfig: "/abs/mcp.json"})
	init := next(t, s)
	if init.Type != "system" || init.Subtype != "init" || init.SessionID != s.ID() {
		t.Fatalf("init = %+v", init)
	}
	for _, want := range []string{
		"-p", "--input-format stream-json", "--output-format stream-json", "--verbose",
		"--session-id " + s.ID(), "--model haiku", "--permission-prompt-tool " + PermissionTool, "--mcp-config /abs/mcp.json",
	} {
		if !strings.Contains(string(init.Raw), want) {
			t.Errorf("args missing %q: %s", want, init.Raw)
		}
	}
	if err := s.Send("hello"); err != nil {
		t.Fatal(err)
	}
	if e := next(t, s); e.Type != "assistant" || !strings.Contains(string(e.Raw), "hello") {
		t.Fatalf("assistant = %+v", e)
	}
	if e := next(t, s); e.Type != "result" {
		t.Fatalf("result = %+v", e)
	}
	if err := s.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if e := next(t, s); e.Type != "control_response" || !strings.Contains(string(e.Raw), "int-1") {
		t.Fatalf("ack = %+v", e)
	}
}

func TestBigLineAndStop(t *testing.T) {
	s := start(t, Options{})
	next(t, s)
	if err := s.Send("BIG"); err != nil { // lines beyond bufio.Scanner's default limit
		t.Fatal(err)
	}
	if e := next(t, s); e.Type != "assistant" || len(e.Raw) < 3<<20 {
		t.Fatalf("big line cut: %d bytes", len(e.Raw))
	}
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("Done not closed after Stop")
	}
	if err := s.Send("late"); err == nil {
		t.Fatal("Send after Stop succeeded")
	}
}

func TestResumeAndOneOwner(t *testing.T) {
	s := start(t, Options{ResumeID: "11111111-2222-4333-8444-555555555555"})
	if init := next(t, s); !strings.Contains(string(init.Raw), "--resume 11111111-2222-4333-8444-555555555555") {
		t.Fatalf("no --resume: %s", init.Raw)
	}
	_, err := Start(context.Background(), t.TempDir(), "", Options{Bin: os.Args[0], ResumeID: s.ID()})
	if !errors.Is(err, ErrOwned) {
		t.Fatalf("second owner err = %v", err)
	}
	_ = s.Stop()
	s2 := start(t, Options{ResumeID: s.ID()}) // freed after exit
	_ = s2.Stop()
}

func TestStopKillsAfterGrace(t *testing.T) {
	s := start(t, Options{Grace: 200 * time.Millisecond, Env: []string{"CURIA_FAKE_HANG=1"}})
	next(t, s)
	t0 := time.Now()
	_ = s.Stop()
	if d := time.Since(t0); d < 200*time.Millisecond || d > 5*time.Second {
		t.Fatalf("Stop took %v", d)
	}
}

func TestMCPConfigMustBeAbsolute(t *testing.T) {
	if _, err := Start(context.Background(), t.TempDir(), "", Options{MCPConfig: "rel.json"}); err == nil {
		t.Fatal("relative MCPConfig accepted")
	}
}

func TestArgsFork(t *testing.T) {
	got := strings.Join(args("haiku", "new1", Options{ForkFrom: "old1"}), " ")
	for _, want := range []string{"--resume old1", "--fork-session", "--session-id new1", "--model haiku"} {
		if !strings.Contains(got, want) {
			t.Errorf("args lack %q: %s", want, got)
		}
	}
}
