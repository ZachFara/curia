package main

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/tmux"
)

// ptyFix is a Code page fixture with the terminal on, a curia-term window and /bin/cat in place of tmux attach.
func ptyFix(t *testing.T) (f *servewebFix, cookie string, cleaned *atomic.Int32, names chan string) {
	f, cookie, _ = codeFix(t, true, "")
	f.tm.Panes = append(f.tm.Panes, tmux.Pane{ID: "%7", Session: "work", WindowID: "@7", WindowName: "curia-term-1"}, tmux.Pane{ID: "%8", Session: "work", WindowName: "editor"})
	f.web.Term = true
	cleaned, names = new(atomic.Int32), make(chan string, 8)
	f.web.ptyStart = func(_ context.Context, p tmux.Pane, name string) (*exec.Cmd, func(), error) {
		names <- p.Session + " " + p.WindowID + " " + name
		return exec.Command("/bin/cat"), func() { cleaned.Add(1) }, nil
	}
	return f, cookie, cleaned, names
}

func ptyURL(f *servewebFix, pane string) string {
	return "ws" + strings.TrimPrefix(f.srv.URL, "http") + webPTYRoute + "?" + url.Values{"session": {"s1"}, "pane": {pane}}.Encode()
}

// ptyDial returns the socket, or the status of the refusal.
func ptyDial(f *servewebFix, cookie, origin, pane string) (*websocket.Conn, int, error) {
	h := http.Header{"Cookie": {cookie}}
	if origin != "" {
		h.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, ptyURL(f, pane), &websocket.DialOptions{HTTPHeader: h})
	status := 0
	if resp != nil {
		status = resp.StatusCode
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	return c, status, err
}

func TestPTYRefusals(t *testing.T) {
	f, cookie, _, _ := ptyFix(t)
	for name, c := range map[string]struct {
		cookie, origin, pane string
		want                 int
	}{
		"no session":     {"", "", "%7", 401},
		"wrong origin":   {cookie, "http://evil.example", "%7", 403},
		"no origin":      {cookie, "", "%7", 403},
		"agent's pane":   {cookie, f.origin(), "%1", 404},
		"not curia-term": {cookie, f.origin(), "%8", 404},
	} {
		_, status, err := ptyDial(f, c.cookie, c.origin, c.pane)
		if err == nil || status != c.want {
			t.Errorf("%s: got %d %v, want %d", name, status, err, c.want)
		}
	}
	f.web.Term = false
	if _, status, err := ptyDial(f, cookie, f.origin(), "%7"); err == nil || status != 404 {
		t.Errorf("setting off: %d %v", status, err)
	}
}

func TestPTYRoundTripResizeAndCleanup(t *testing.T) {
	f, cookie, cleaned, names := ptyFix(t)
	c, _, err := ptyDial(f, cookie, f.origin(), "%7")
	if err != nil {
		t.Fatal(err)
	}
	if got := <-names; !strings.HasPrefix(got, "work @7 curia-web-") {
		t.Errorf("grouped session = %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"cols":100,"rows":30}`)); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageBinary, []byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	for !strings.Contains(got.String(), "hello") {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("read after %q: %v", got.String(), err)
		}
		got.Write(b)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
	for i := 0; cleaned.Load() == 0; i++ {
		if i > 100 {
			t.Fatal("grouped session not cleaned up after the socket closed")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestPTYServeStopClosesTerminals(t *testing.T) {
	f, cookie, cleaned, _ := ptyFix(t)
	c, _, err := ptyDial(f, cookie, f.origin(), "%7")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	f.web.Close()
	if cleaned.Load() != 1 {
		t.Errorf("cleanups after Close = %d, want 1", cleaned.Load())
	}
}

func TestPTYLimitPerDevice(t *testing.T) {
	f, cookie, _, _ := ptyFix(t)
	for i := 0; i < webPTYMax; i++ {
		c, _, err := ptyDial(f, cookie, f.origin(), "%7")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.CloseNow() }()
	}
	if _, status, err := ptyDial(f, cookie, f.origin(), "%7"); err == nil || status != http.StatusTooManyRequests {
		t.Errorf("one more terminal: %d %v", status, err)
	}
}

func TestWebTermEnabled(t *testing.T) {
	for _, c := range []struct {
		mode     string
		loopback bool
		want     bool
	}{{"auto", true, true}, {"auto", false, false}, {"on", false, true}, {"off", true, false}} {
		if got := webTermEnabled(c.mode, c.loopback); got != c.want {
			t.Errorf("%s loopback=%v: %v", c.mode, c.loopback, got)
		}
	}
}

// An app session has no pane: pane=shell-1 runs a shell (a fake here) in the session's folder, kept to the same rules.
func TestPTYAppSessionShell(t *testing.T) {
	f, cookie, _, _ := ptyFix(t)
	dir := t.TempDir()
	want, _ := filepath.EvalSymlinks(dir)
	f.web.ptyShell = func(_ context.Context, d string) *exec.Cmd {
		c := exec.Command("/bin/sh", "-c", "echo cwd=$(pwd -P); cat")
		c.Dir = d
		return c
	}
	if err := f.st.UpdateSession(context.Background(), "s1", func(s model.Session, _ bool) model.Session {
		s.Cwd = dir
		return s
	}); err != nil {
		t.Fatal(err)
	}
	if _, status, err := ptyDial(f, cookie, f.origin(), "shell-1"); err == nil || status != 404 {
		t.Errorf("terminal session: %d %v", status, err)
	}
	if err := f.st.SetSessionKind(context.Background(), "s1", model.SessionKindApp); err != nil {
		t.Fatal(err)
	}
	f.web.Write = false
	if _, status, err := ptyDial(f, cookie, f.origin(), "shell-1"); err == nil || status != 404 {
		t.Errorf("no write permission: %d %v", status, err)
	}
	f.web.Write = true
	c, _, err := ptyDial(f, cookie, f.origin(), "shell-1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var got bytes.Buffer
	for !strings.Contains(got.String(), "cwd="+want) {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("read after %q: %v", got.String(), err)
		}
		got.Write(b)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
}
