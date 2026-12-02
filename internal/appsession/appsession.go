// Package appsession drives one Claude Code session over stream-json
// (decision D-45, spike MIT-563): Curia owns the child process, writes user
// lines and control requests to its stdin, and reads parsed lines from stdout.
// It does no UI and has no store; serve wires it in later.
package appsession

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// PermissionTool is the MCP tool Claude Code calls for each permission prompt.
const PermissionTool = "mcp__curia__permission_prompt"

// ErrOwned is returned by Start when another live Session owns the session id.
var ErrOwned = errors.New("appsession: session id already has an owner")

// Options configure Start. The zero value runs `claude` with a new session id.
type Options struct {
	Bin       string        // claude binary; default "claude"
	ResumeID  string        // resume this session id instead of starting a new one
	ID        string        // the id of a new session (from NewID); empty picks one
	ForkFrom  string        // start the new session ID from this session's history (--fork-session); the original is not written
	Effort    string        // --effort level; "" is claude's default
	MCPConfig string        // absolute path of the MCP config; enables the permission tool
	Env       []string      // extra environment, appended to the parent's
	Stderr    io.Writer     // child stderr; nil discards it
	Grace     time.Duration // Stop waits this long after closing stdin; default 5s
}

// Event is one parsed stdout line. Raw is the whole line for the consumer.
type Event struct {
	Type      string // system, assistant, user, result, control_response, ...
	Subtype   string // init, compact_boundary, success, ...
	SessionID string
	Raw       json.RawMessage
}

// Permission is a tool call waiting for the owner's answer (slice 3 serves it
// through the MCP tool; these are the arguments Claude Code sends).
type Permission struct {
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
}

// Decision is the answer; Behavior is "allow" or "deny". The MCP tool returns
// it as JSON text content.
type Decision struct {
	Behavior     string          `json:"behavior"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
}

// Decider answers permission prompts. Calls may be concurrent and may block
// until the owner answers.
type Decider interface {
	Decide(ctx context.Context, p Permission) (Decision, error)
}

// Session is one running claude child.
type Session struct {
	id     string
	cmd    *exec.Cmd
	grace  time.Duration
	events chan Event
	done   chan struct{} // closed when the process has exited
	quit   chan struct{} // closed when Stop kills, to unblock a stalled reader

	killOnce sync.Once

	mu     sync.Mutex // guards stdin, closed and reqs
	stdin  io.WriteCloser
	closed bool
	reqs   int
}

var (
	ownersMu sync.Mutex
	owners   = map[string]bool{}
)

func claim(id string) bool {
	ownersMu.Lock()
	defer ownersMu.Unlock()
	if owners[id] {
		return false
	}
	owners[id] = true
	return true
}

func release(id string) {
	ownersMu.Lock()
	delete(owners, id)
	ownersMu.Unlock()
}

// NewID is a fresh random session id (UUID v4), for a caller that must know it before Start.
func NewID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func args(model, id string, o Options) []string {
	a := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	switch {
	case o.ForkFrom != "":
		a = append(a, "--resume", o.ForkFrom, "--fork-session", "--session-id", id)
	case o.ResumeID != "":
		a = append(a, "--resume", id)
	default:
		a = append(a, "--session-id", id)
	}
	if model != "" {
		a = append(a, "--model", model)
	}
	if o.Effort != "" {
		a = append(a, "--effort", o.Effort)
	}
	if o.MCPConfig != "" {
		a = append(a, "--permission-prompt-tool", PermissionTool, "--mcp-config", o.MCPConfig)
	}
	return a
}

// Start runs claude in repo and returns once the process is started; the init
// line arrives on Events. The session id is known up front (new sessions get
// --session-id), so one owner per id is enforced here.
func Start(ctx context.Context, repo, model string, o Options) (*Session, error) {
	if o.MCPConfig != "" && !filepath.IsAbs(o.MCPConfig) {
		return nil, errors.New("appsession: MCPConfig must be an absolute path")
	}
	id := cmp.Or(o.ResumeID, o.ID)
	if id == "" {
		var err error
		if id, err = NewID(); err != nil {
			return nil, err
		}
	}
	if !claim(id) {
		return nil, ErrOwned
	}
	s, err := launch(ctx, repo, model, id, o)
	if err != nil {
		release(id)
		return nil, err
	}
	return s, nil
}

func launch(ctx context.Context, repo, model, id string, o Options) (*Session, error) {
	bin := o.Bin
	if bin == "" {
		bin = "claude"
	}
	cmd := exec.CommandContext(ctx, bin, args(model, id, o)...)
	cmd.Dir = repo
	cmd.Env = append(cmd.Environ(), o.Env...)
	cmd.Stderr = o.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Background tasks outlive claude, so a kill takes the whole process group.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("appsession: start %s: %w", bin, err)
	}
	s := &Session{
		id: id, cmd: cmd, stdin: stdin, grace: o.Grace,
		events: make(chan Event, 256), done: make(chan struct{}), quit: make(chan struct{}),
	}
	if s.grace == 0 {
		s.grace = 5 * time.Second
	}
	go s.read(stdout)
	return s, nil
}

// read parses stdout lines until EOF, then reaps the process and frees the id.
func (s *Session) read(r io.Reader) {
	defer close(s.done)
	defer close(s.events)
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n') // no line limit: tool results can be large
		if len(line) > 1 {
			select {
			case s.events <- parse(line):
			case <-s.quit:
			}
		}
		if err != nil {
			break
		}
	}
	_ = s.cmd.Wait()
	release(s.id)
}

func parse(line []byte) Event {
	raw := json.RawMessage(append([]byte(nil), line...))
	var h struct {
		Type      string
		Subtype   string
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(line, &h) != nil {
		return Event{Type: "unparsed", Raw: raw}
	}
	return Event{Type: h.Type, Subtype: h.Subtype, SessionID: h.SessionID, Raw: raw}
}

// ID is the session id (known before the init line).
func (s *Session) ID() string { return s.id }

// Events yields parsed lines in order and is closed when the process ends.
// The consumer must keep reading; a stalled consumer stalls the child.
func (s *Session) Events() <-chan Event { return s.events }

// Done is closed once the process has exited and the id is free again.
func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("appsession: session is stopped")
	}
	_, err = s.stdin.Write(append(b, '\n'))
	return err
}

// Send writes a user message. Idle it starts a turn; mid-turn the agent takes
// it at the next tool boundary. Slash commands and skills go as plain text.
func (s *Session) Send(text string) error {
	return s.write(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
}

// Interrupt stops the current turn; the session survives. The ack arrives as
// a control_response event.
func (s *Session) Interrupt() error {
	s.mu.Lock()
	s.reqs++
	id := fmt.Sprintf("int-%d", s.reqs)
	s.mu.Unlock()
	return s.write(map[string]any{
		"type": "control_request", "request_id": id,
		"request": map[string]any{"subtype": "interrupt"},
	})
}

// Stop closes stdin and waits for the process; after the grace period it kills
// the process group (background tasks keep claude alive past stdin close).
func (s *Session) Stop() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		_ = s.stdin.Close()
	}
	s.mu.Unlock()
	select {
	case <-s.done:
	case <-time.After(s.grace):
		s.killOnce.Do(func() { close(s.quit) })
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		<-s.done
	}
	return nil
}
