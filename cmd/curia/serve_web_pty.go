package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/tmux"
)

// The real terminal of the Code page (MIT-549, decision D-42): a WebSocket carries bytes between xterm.js in the
// page and a PTY in this process that runs `tmux attach` to a GROUPED session, so the browser has its own current
// window and never moves the owner's tmux view. Closing the socket kills only that grouped session.
const (
	webPTYRoute     = "/code/pty"
	webPTYMax       = 4 // terminals open at once per device
	webPTYIdle      = 30 * time.Minute
	webPTYMaxInput  = 64 << 10
	webPTYSessionID = "curia-web-"
)

// webPTYStart makes the unstarted command that shows pane p to one browser, and the cleanup that ends it.
type webPTYStart func(ctx context.Context, p tmux.Pane, name string) (*exec.Cmd, func(), error)

func webPTYTmux(ctx context.Context, p tmux.Pane, name string) (*exec.Cmd, func(), error) {
	if err := tmux.GroupNew(ctx, p.Socket, p.Session, name, p.WindowID); err != nil {
		return nil, nil, err
	}
	kill := func() {
		kctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tmux.GroupKill(kctx, p.Socket, name)
	}
	return tmux.GroupAttach(p.Socket, name), kill, nil
}

// webPTYShell makes the unstarted login shell of an app session's terminal (MIT-625), in dir. There is no tmux
// pane to attach to, so the PTY runs the owner's shell itself; nothing to clean up.
type webPTYShell func(ctx context.Context, dir string) *exec.Cmd

const webPTYShellPane = "shell-" // pane= prefix of an app session's shell terminal

func webPTYLoginShell(ctx context.Context, dir string) *exec.Cmd {
	cmd := exec.Command(tmux.DefaultShell(ctx, ""), "-l")
	cmd.Dir = dir
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TMUX=") && !strings.HasPrefix(e, "TERM=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	return cmd
}

// webTermEnabled: auto means on only when the listener is loopback.
func webTermEnabled(mode string, loopback bool) bool {
	return mode == "on" || mode == "auto" && loopback
}

// Close ends every open terminal and waits for their cleanup; serve calls it when it stops.
func (w *serveWeb) Close() {
	w.ptyStop()
	w.ptyWG.Wait()
}

// webPTYBegin makes the unstarted command of one terminal and the cleanup that ends it.
type webPTYBegin func(ctx context.Context, name string) (*exec.Cmd, func(), error)

// ptyStarter is how to start the terminal the request names: an app session's shell, or a curia-term window.
func (w *serveWeb) ptyStarter(r *http.Request) (webPTYBegin, bool) {
	if strings.HasPrefix(r.URL.Query().Get("pane"), webPTYShellPane) {
		s, _, why := w.codeLiveSession(r.Context(), r.URL.Query().Get("session"))
		if why != "" || s.Kind != model.SessionKindApp {
			return nil, false
		}
		return func(ctx context.Context, _ string) (*exec.Cmd, func(), error) {
			return w.ptyShell(ctx, s.Cwd), func() {}, nil
		}, true
	}
	p, ok := w.ptyTarget(r)
	if !ok {
		return nil, false
	}
	return func(ctx context.Context, name string) (*exec.Cmd, func(), error) { return w.ptyStart(ctx, p, name) }, true
}

// ptyTarget checks the request names a curia-term window of a live session and returns its pane.
func (w *serveWeb) ptyTarget(r *http.Request) (tmux.Pane, bool) {
	s, _, why := w.codeLiveSession(r.Context(), r.URL.Query().Get("session"))
	if why != "" {
		return tmux.Pane{}, false
	}
	_, extra := w.termPanes(r.Context(), s)
	i := slices.IndexFunc(extra, func(p tmux.Pane) bool { return p.ID == r.URL.Query().Get("pane") })
	if i < 0 {
		return tmux.Pane{}, false
	}
	return extra[i], true
}

// ptyAdmit takes one of the device's terminal slots; the caller must call the returned release.
func (w *serveWeb) ptyAdmit(device string) (release func(), ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ptyN[device] >= webPTYMax {
		return nil, false
	}
	w.ptyN[device]++
	w.ptyWG.Add(1)
	return func() {
		w.mu.Lock()
		w.ptyN[device]--
		w.mu.Unlock()
		w.ptyWG.Done()
	}, true
}

// ptyRoute answers GET /code/pty after the session check.
func (w *serveWeb) ptyRoute(rw http.ResponseWriter, r *http.Request, sess servewebSession) {
	if !w.Term || !w.Code || !w.Write {
		w.text(rw, r, webPTYRoute, http.StatusNotFound, "not found")
		return
	}
	if o := r.Header.Values("Origin"); len(o) != 1 || !strings.EqualFold(o[0], w.origin) {
		w.text(rw, r, webPTYRoute, http.StatusForbidden, "forbidden")
		return
	}
	start, ok := w.ptyStarter(r)
	if !ok {
		w.text(rw, r, webPTYRoute, http.StatusNotFound, "not found")
		return
	}
	release, ok := w.ptyAdmit(sess.device)
	if !ok {
		w.text(rw, r, webPTYRoute, http.StatusTooManyRequests, "too many terminals")
		return
	}
	defer release()
	c, err := websocket.Accept(rw, r, nil)
	if err != nil {
		return // Accept already answered
	}
	w.Log.Info("serve: terminal opened", "device", sess.device)
	w.ptyServe(c, start)
}

// ptyServe pumps the socket and the PTY until either ends or the terminal is idle.
func (w *serveWeb) ptyServe(c *websocket.Conn, start webPTYBegin) {
	defer func() { _ = c.CloseNow() }()
	ctx, cancel := context.WithCancel(w.ptyCtx)
	defer cancel()
	c.SetReadLimit(webPTYMaxInput)
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	cmd, cleanup, err := start(ctx, webPTYSessionID+hex.EncodeToString(b))
	if err != nil {
		w.Log.Warn("serve: terminal not started", "err", sanitize.Line(err.Error(), 200))
		_ = c.Close(websocket.StatusInternalError, "terminal not started")
		return
	}
	defer cleanup()
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		_ = c.Close(websocket.StatusInternalError, "terminal not started")
		return
	}
	defer func() { _ = f.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	go ptyOutput(ctx, cancel, c, f, &last)
	go ptyIdle(ctx, cancel, &last)
	for ctx.Err() == nil { // input
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		last.Store(time.Now().UnixNano())
		ptyInput(f, typ, data)
	}
}

// ptyInput: a binary frame is keystrokes; a text frame is a JSON resize {cols, rows}.
func ptyInput(f *os.File, typ websocket.MessageType, data []byte) {
	if typ == websocket.MessageBinary {
		_, _ = f.Write(data)
		return
	}
	var m struct{ Cols, Rows uint16 }
	if json.Unmarshal(data, &m) == nil && m.Cols > 0 && m.Rows > 0 && m.Cols < 1000 && m.Rows < 1000 {
		_ = pty.Setsize(f, &pty.Winsize{Rows: m.Rows, Cols: m.Cols})
	}
}

// ptyOutput copies the PTY to the socket until either ends.
func ptyOutput(ctx context.Context, cancel context.CancelFunc, c *websocket.Conn, f *os.File, last *atomic.Int64) {
	defer cancel()
	buf := make([]byte, 32<<10)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			last.Store(time.Now().UnixNano())
			if c.Write(ctx, websocket.MessageBinary, buf[:n]) != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// ptyIdle ends the terminal after webPTYIdle with no traffic either way.
func ptyIdle(ctx context.Context, cancel context.CancelFunc, last *atomic.Int64) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if time.Since(time.Unix(0, last.Load())) > webPTYIdle {
				cancel()
			}
		}
	}
}
