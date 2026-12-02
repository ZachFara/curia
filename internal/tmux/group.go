package tmux

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// socketArgs is the tmux flag that picks a server: -S for an absolute socket
// path, -L for a name, nothing for the default server.
func socketArgs(socket string) []string {
	switch {
	case strings.HasPrefix(socket, "/"):
		return []string{"-S", socket}
	case socket != "":
		return []string{"-L", socket}
	}
	return nil
}

// GroupNew creates a session named name grouped with target, so it shares
// target's windows but has its own current window, and makes window (an id like
// @3) that window. The status line is off: a browser terminal draws no tmux bar.
func GroupNew(ctx context.Context, socket, target, name, window string) error {
	args := append(socketArgs(socket), "new-session", "-d", "-t", target, "-s", name,
		";", "set-option", "-t", name, "status", "off", ";", "select-window", "-t", name+":"+window)
	if out, err := exec.CommandContext(ctx, "tmux", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("tmux new-session: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// GroupKill kills the grouped session name only; the windows live on in the group.
func GroupKill(ctx context.Context, socket, name string) error {
	return exec.CommandContext(ctx, "tmux", append(socketArgs(socket), "kill-session", "-t", "="+name)...).Run()
}

// GroupAttach is the command that attaches to the session name. Its TERM is
// xterm-256color and TMUX is unset, so it also works when serve runs inside tmux.
func GroupAttach(socket, name string) *exec.Cmd {
	cmd := exec.Command("tmux", append(socketArgs(socket), "attach-session", "-t", "="+name)...)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TMUX=") && !strings.HasPrefix(e, "TERM=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	return cmd
}

// DefaultShell is the shell tmux opens new panes with: its default-shell option, else $SHELL, else /bin/sh.
func DefaultShell(ctx context.Context, socket string) string {
	c, _ := NewExec(socket).(*execClient)
	return c.defaultShell(ctx)
}
