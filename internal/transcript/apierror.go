package transcript

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// APIError is the synthetic assistant line Claude Code writes when a turn
// ends on an API failure: isApiErrorMessage true, a coarse "error" code
// ("server_error", "rate_limit", "authentication_failed", ...) and, for a
// plan quota, "apiError":"usage_limit_reached". Only these fields are read;
// the message text is never kept.
type APIError struct {
	At       time.Time
	Code     string
	APIError string
}

// Retryable reports whether waiting and sending "continue" can help: a
// server fault, rate limit or overload, but not the plan quota (it resets
// hours later) nor an authentication, request or billing error.
func (e APIError) Retryable() bool {
	if e.APIError == "usage_limit_reached" {
		return false
	}
	switch e.Code {
	case "server_error", "rate_limit", "overloaded":
		return true
	}
	return false
}

type apiErrEntry struct {
	Type              string `json:"type"`
	IsSidechain       bool   `json:"isSidechain"`
	Timestamp         string `json:"timestamp"`
	IsAPIErrorMessage bool   `json:"isApiErrorMessage"`
	Error             string `json:"error"`
	APIError          string `json:"apiError"`
}

// LastAPIError returns the API error that is the last user or assistant
// line after offset, if there is one. It errs towards not found, as
// Interrupted does: a missing or irregular file, an offset the file cannot
// have, a line it cannot read, a line still being written, or an error line
// without an RFC 3339 timestamp all yield found false.
func LastAPIError(path string, offset int64) (APIError, bool, error) {
	if path == "" {
		return APIError{}, false, nil
	}
	if pre, serr := os.Stat(filepath.Clean(path)); errors.Is(serr, fs.ErrNotExist) || (serr == nil && !pre.Mode().IsRegular()) {
		return APIError{}, false, nil
	}
	f, info, err := openTranscript(path)
	if f == nil {
		return APIError{}, false, err
	}
	defer func() { _ = f.Close() }()
	size := info.Size()
	if !info.Mode().IsRegular() || offset < 0 || offset > size {
		return APIError{}, false, nil
	}
	src := bounded(f, size)
	r := bufio.NewReaderSize(src, 64<<10)
	var buf []byte
	if _, ok, err := position(src, r, size, offset, &buf); err != nil || !ok {
		return APIError{}, false, err
	}
	return lastAPIError(r, &buf)
}

// lastAPIError reads the remaining lines of r and returns the error that is
// the last turn line, if there is one.
func lastAPIError(r *bufio.Reader, buf *[]byte) (APIError, bool, error) {
	var last APIError
	found := false
	for {
		data, n, complete, err := readLine(r, buf)
		if err != nil {
			return APIError{}, false, wrap("read transcript", err)
		}
		if !complete {
			if !found || n != 0 { // a half-written line may be the next turn
				return APIError{}, false, nil
			}
			return last, true, nil
		}
		if ae, f, skip := apiErrLine(data); !skip {
			last, found = ae, f
		}
	}
}

// apiErrLine reads one line: skip for a line that is no turn (other types,
// sidechains); otherwise the error it holds, and whether it is one. A line
// it cannot read is a turn that is not an error.
func apiErrLine(data []byte) (e APIError, isErr, skip bool) {
	var l apiErrEntry
	if data == nil || json.Unmarshal(data, &l) != nil {
		return APIError{}, false, false
	}
	if l.Type != "user" && l.Type != "assistant" || l.IsSidechain {
		return APIError{}, false, true
	}
	at, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	return APIError{At: at, Code: l.Error, APIError: l.APIError}, l.IsAPIErrorMessage && err == nil, false
}
