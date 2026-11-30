package main

import (
	"errors"
	"strings"
	"testing"
)

func TestWebPlainError(t *testing.T) {
	plain, detail := webPlainError("Could not read pull requests from GitHub; it will retry on the next load", errors.New("signal: terminated\nexit 1"))
	if plain != "Could not read pull requests from GitHub; it will retry on the next load." {
		t.Errorf("plain = %q", plain)
	}
	if strings.Contains(plain, "signal") || detail != "signal: terminated exit 1" {
		t.Errorf("detail = %q, plain = %q: the raw text belongs in detail, one line", detail, plain)
	}
}
