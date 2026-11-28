package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func errLine(ts, code, apiError string) string {
	extra := ""
	if apiError != "" {
		extra = `,"apiError":"` + apiError + `"`
	}
	return `{"type":"assistant","timestamp":"` + ts + `","isApiErrorMessage":true,"error":"` + code + `"` + extra + `,"message":{"content":[{"type":"text","text":"API Error"}]}}`
}

const (
	userLine = `{"type":"user","timestamp":"2026-11-28T10:00:00Z","message":{"content":"go"}}`
	okLine   = `{"type":"assistant","timestamp":"2026-11-28T10:00:01Z","message":{"content":[{"type":"text","text":"done"}]}}`
)

func TestLastAPIError(t *testing.T) {
	ts := "2026-11-28T10:05:00Z"
	for _, c := range []struct {
		name   string
		lines  []string
		found  bool
		code   string
		apiErr string
	}{
		{"error is last", []string{userLine, errLine(ts, "server_error", "")}, true, "server_error", ""},
		{"quota error", []string{userLine, errLine(ts, "rate_limit", "usage_limit_reached")}, true, "rate_limit", "usage_limit_reached"},
		{"later turn clears it", []string{errLine(ts, "server_error", ""), userLine, okLine}, false, "", ""},
		{"no error", []string{userLine, okLine}, false, "", ""},
		{"later non-conversational line is skipped", []string{errLine(ts, "server_error", ""), `{"type":"system"}`}, true, "server_error", ""},
		{"bad timestamp", []string{errLine("later", "server_error", "")}, false, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "t.jsonl")
			if err := os.WriteFile(p, []byte(strings.Join(c.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			e, found, err := LastAPIError(p, 0)
			if err != nil || found != c.found || e.Code != c.code || e.APIError != c.apiErr {
				t.Fatalf("got %+v found=%v err=%v", e, found, err)
			}
			if found && !e.At.Equal(time.Date(2026, 11, 28, 10, 5, 0, 0, time.UTC)) {
				t.Errorf("At = %v", e.At)
			}
		})
	}
	if _, found, err := LastAPIError("", 0); found || err != nil {
		t.Errorf("empty path: found=%v err=%v", found, err)
	}
}

func TestRetryable(t *testing.T) {
	for _, c := range []struct {
		code, apiErr string
		want         bool
	}{
		{"server_error", "", true},
		{"rate_limit", "", true},
		{"overloaded", "", true},
		{"rate_limit", "usage_limit_reached", false}, // the 5-hour quota: waiting a minute does not help
		{"authentication_failed", "", false},
		{"invalid_request", "", false},
		{"billing_error", "", false},
		{"", "", false},
	} {
		if got := (APIError{Code: c.code, APIError: c.apiErr}).Retryable(); got != c.want {
			t.Errorf("Retryable(%q,%q) = %v, want %v", c.code, c.apiErr, got, c.want)
		}
	}
}
