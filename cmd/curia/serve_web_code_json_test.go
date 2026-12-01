package main

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/model"
)

// MIT-561: a composer that asks for JSON gets the result at once, not a 303 to a page that renders again.
func TestCodeSendRepliesJSONWhenAsked(t *testing.T) {
	f, cookie, csrf := codeFix(t, true, "")
	codeState(t, f, model.StateIdle)
	r := f.do(http.MethodPost, "/code/send", cookie, url.Values{"session": {"s1"}, "text": {"hi"}, "csrf": {csrf}}, func(r *http.Request) {
		r.Header.Set("Origin", f.origin())
		r.Header.Set("Accept", "application/json")
	})
	if r.StatusCode != http.StatusOK || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || strings.TrimSpace(r.body) != `{"result":"sent hi"}` {
		t.Fatalf("json send = %d %q %q", r.StatusCode, r.Header.Get("Content-Type"), r.body)
	}
	if got := sent(f); !slices.Equal(got, []string{"SendKeys %1 hi"}) {
		t.Errorf("typed %q", got)
	}
}
