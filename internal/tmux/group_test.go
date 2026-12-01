package tmux

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A grouped session selects its own window without moving the owner's, and
// killing it leaves every window alone.
func TestGroupedSessionKeepsOwnersView(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tm := realTmux(ctx, t)
	if out, err := tm("new-window", "-d", "-t", "t", "-n", "curia-term-1"); err != nil {
		t.Fatalf("new-window: %v: %s", err, out)
	}
	win, _ := tm("display-message", "-p", "-t", "t:curia-term-1", "#{window_id}")
	if err := GroupNew(ctx, realSocket, "t", "curia-web-x", strings.TrimSpace(win)); err != nil {
		t.Fatal(err)
	}
	if cur, _ := tm("display-message", "-p", "-t", "t", "#{window_name}"); strings.TrimSpace(cur) == "curia-term-1" {
		t.Errorf("owner's current window moved to %q", cur)
	}
	if cur, _ := tm("display-message", "-p", "-t", "curia-web-x", "#{window_name} #{status}"); strings.TrimSpace(cur) != "curia-term-1 off" {
		t.Errorf("grouped session shows %q, want %q", cur, "curia-term-1 off")
	}
	if err := GroupKill(ctx, realSocket, "curia-web-x"); err != nil {
		t.Fatal(err)
	}
	if out, _ := tm("list-windows", "-t", "t"); !strings.Contains(out, "curia-term-1") {
		t.Errorf("window gone after killing the grouped session: %s", out)
	}
}
