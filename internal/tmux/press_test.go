package tmux_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/tmux"
)

// Press and Paste refuse before running tmux, so no server is needed.
func TestPressAndPasteRefuseBadInput(t *testing.T) {
	c := tmux.NewExec("curia-press-test-none")
	ctx := context.Background()
	for name, err := range map[string]error{
		"pane":    c.Press(ctx, "main:0", "Enter"),
		"key":     c.Press(ctx, "%1", "C-c"),
		"letter":  c.Press(ctx, "%1", "y"),
		"paste":   c.Paste(ctx, "work", "hi"),
		"empty":   c.Paste(ctx, "%1", ""),
		"control": c.Paste(ctx, "%1", "a\x1bb"),
		"long":    c.Paste(ctx, "%1", strings.Repeat("x", 4001)),
	} {
		if err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
	}
}
