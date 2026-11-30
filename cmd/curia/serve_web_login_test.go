package main

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/notify"
)

// loginLink stores a one-time link for a new device and returns its plain token.
func (f *servewebFix) loginLink(device string, ttl time.Duration) string {
	f.t.Helper()
	f.device(device)
	plain, hash, err := notify.NewToken(rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	if err = f.st.AddWebLogin(context.Background(), device, hash, f.clock(), f.clock().Add(ttl)); err != nil {
		f.t.Fatal(err)
	}
	return plain
}

func TestServewebLoginLinkWorksOnce(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	tok := f.loginLink("mac", time.Minute)
	r := f.do("GET", "/login/"+tok, "", nil)
	if r.StatusCode != 303 || r.Header.Get("Location") != "/sessions" || len(r.Cookies()) != 1 {
		t.Fatalf("first use = %d %q with %d cookies, want 303 to /sessions with the cookie", r.StatusCode, r.Header.Get("Location"), len(r.Cookies()))
	}
	ck := r.Cookies()[0]
	if p := f.do("GET", "/", ck.Name+"="+ck.Value, nil); p.StatusCode != 200 {
		t.Errorf("GET / with the cookie = %d, want 200", p.StatusCode)
	}
	second := f.do("GET", "/login/"+tok, "", nil)
	if second.StatusCode != 401 || len(second.Cookies()) != 0 || !strings.Contains(second.body, `name="token"`) || !strings.Contains(second.body, "does not work") {
		t.Errorf("second use = %d %q, want the login page with an error and no cookie", second.StatusCode, second.body)
	}
	if strings.Contains(f.log.String(), tok) {
		t.Error("the log holds the link token")
	}
}

func TestServewebLoginLinkExpiresAndUnknownLooksTheSame(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	tok := f.loginLink("mac", time.Minute)
	f.now.Store(f.clock().Add(time.Minute).UnixNano())
	expired := f.do("GET", "/login/"+tok, "", nil)
	unknown := f.do("GET", "/login/"+strings.Repeat("z", 43), "", nil)
	if expired.StatusCode != 401 || len(expired.Cookies()) != 0 || expired.body != unknown.body || expired.StatusCode != unknown.StatusCode {
		t.Errorf("expired = %d %q, unknown = %d %q; want the same refusal", expired.StatusCode, expired.body, unknown.StatusCode, unknown.body)
	}
}
