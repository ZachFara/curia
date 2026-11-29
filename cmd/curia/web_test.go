package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/notify"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/testkit"
)

// webFixture answers /healthz on a loopback address that the config names as [serve] listen.
func webFixture(t *testing.T, serveWeb bool) (db, addr string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	t.Cleanup(srv.Close)
	addr = srv.Listener.Addr().String()
	db = testkit.HookHome(t)
	userTerminalAs(t, true)
	body := "[serve]\nlisten = \"" + addr + "\"\n"
	if serveWeb {
		body += "web = true\n"
	}
	pushWriteConfig(t, db, body)
	webURLOnly = false
	t.Cleanup(func() { webURLOnly = false })
	return db, addr
}

func TestWebUrlOnlyPrintsOneLinkThatWorksOnce(t *testing.T) {
	db, addr := webFixture(t, true)
	opened := false
	prev := webOpen
	webOpen = func(string) error { opened = true; return nil }
	t.Cleanup(func() { webOpen = prev })
	out, err := runRoot(t, "web", "--url-only")
	if err != nil {
		t.Fatal(err)
	}
	prefix := "http://" + addr + "/login/"
	if strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, prefix) || opened {
		t.Fatalf("output %q (opened %v), want one line starting %s and nothing opened", out, opened, prefix)
	}
	tok := strings.TrimSpace(strings.TrimPrefix(out, prefix))
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	if d, uerr := st.UseWebLogin(ctx, notify.HashToken(tok), clock()); uerr != nil || d.Name == "" {
		t.Fatalf("the link did not work: %+v, %v", d, uerr)
	}
	if _, err = st.UseWebLogin(ctx, notify.HashToken(tok), clock()); !errors.Is(err, store.ErrBadToken) {
		t.Errorf("second use = %v, want ErrBadToken", err)
	}
	if devs, _ := st.Devices(ctx); len(devs) != 1 {
		t.Errorf("devices = %+v, want one", devs)
	}
	if _, err = runRoot(t, "web", "--url-only"); err != nil { // reuses the device
		t.Fatal(err)
	}
	if devs, _ := st.Devices(ctx); len(devs) != 1 {
		t.Errorf("after a second run devices = %+v, want still one", devs)
	}
}

func TestWebOpensTheLink(t *testing.T) {
	webFixture(t, true)
	var got string
	prev := webOpen
	webOpen = func(u string) error { got = u; return nil }
	t.Cleanup(func() { webOpen = prev })
	out, err := runRoot(t, "web")
	if err != nil || out != "" || !strings.Contains(got, "/login/") {
		t.Errorf("web = %q, %v, opened %q; want it silent and the link opened", out, err, got)
	}
}

func TestWebStartsServeWhenNothingAnswers(t *testing.T) {
	db, _ := webFixture(t, true)
	pushWriteConfig(t, db, "[serve]\nlisten = \"127.0.0.1:1\"\nweb = true\n")
	spawned := ""
	prev := webSpawn
	webSpawn = func(log string) error { spawned = log; return errors.New("test: no spawn") }
	t.Cleanup(func() { webSpawn = prev })
	if _, err := runRoot(t, "web", "--url-only"); err == nil || spawned == "" || !strings.Contains(err.Error(), "could not start") {
		t.Errorf("web with nothing listening = %v (spawn log %q), want an attempt to start serve", err, spawned)
	}
}

func TestWebNeedsServeWebOn(t *testing.T) {
	webFixture(t, false)
	_, err := runRoot(t, "web", "--url-only")
	if err == nil || !strings.Contains(err.Error(), "curia config set serve.web true") {
		t.Errorf("web with serve.web off = %v, want the hint", err)
	}
}

func TestWebServeCommandDoesNotInheritOutput(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "serve.log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	c := webServeCommand("curia", f)
	if c.Stdout != f || c.Stderr != f || c.Stdout == os.Stdout || c.Stderr == os.Stderr || c.Stdin != nil || !c.SysProcAttr.Setsid {
		t.Errorf("serve command stdio = %v %v %v, want the log file twice, no stdin, own session", c.Stdout, c.Stderr, c.Stdin)
	}
}

// webAppTable is Curia.app (macos/, decision 0047) running curia through a login shell: no terminal.
func webAppTable() map[int]userProc {
	return map[int]userProc{os.Getppid(): {fakePID + 1, "/bin/zsh", ""}, fakePID + 1: {1, "/Users/u/Applications/Curia.app/Contents/MacOS/Curia", ""}}
}

// TestWebFromTheAppNeedsNoTerminal: only `--url-only` under Curia.app skips the terminal check; the
// agent checks still apply.
func TestWebFromTheAppNeedsNoTerminal(t *testing.T) {
	webFixture(t, true)
	userTerminalAs(t, false)
	userProcessesAs(t, webAppTable())
	if _, err := runRoot(t, "web", "--url-only"); err != nil {
		t.Fatalf("from the app: %v", err)
	}
	webURLOnly = false // the flag variable outlives one run
	if _, err := runRoot(t, "web"); err == nil || !strings.Contains(err.Error(), "without a terminal") {
		t.Errorf("opening a browser from the app = %v, want the terminal refusal", err)
	}
	userProcessesAs(t, userShellTable())
	if _, err := runRoot(t, "web", "--url-only"); err == nil || !strings.Contains(err.Error(), "without a terminal") {
		t.Errorf("no terminal and no app = %v, want the terminal refusal", err)
	}
	userProcessesAs(t, webAppTable())
	t.Setenv("CLAUDECODE", "1")
	if _, err := runRoot(t, "web", "--url-only"); err == nil || !strings.Contains(err.Error(), "agent session") {
		t.Errorf("agent env under the app = %v, want the agent refusal", err)
	}
}
