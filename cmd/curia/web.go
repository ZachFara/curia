package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/notify"
	"github.com/ZachFara/curia/internal/store"
)

const (
	webLinkTTL   = 60 * time.Second // how long a login link works
	webServeWait = 5 * time.Second  // how long to wait for a started serve to answer
	// serveDetachedEnv tells `curia serve` it was started by `curia web`, which passed the user guard
	// itself; setsid leaves the child with no terminal for serve's own check.
	serveDetachedEnv = "CURIA_SERVE_DETACHED"
)

var webURLOnly bool

// webOpen opens url in the default browser; tests replace it.
var webOpen = func(url string) error { return exec.Command("open", url).Run() }

// webSpawn starts `curia serve` detached, its output in logPath; tests replace it.
var webSpawn = func(logPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Clean(logPath), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	cmd := webServeCommand(exe, f)
	if err = cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// webServeCommand is `curia serve` detached: stdout and stderr in log, stdin /dev/null (nil), so a caller
// reading curia web's stdout to EOF is never held open by it.
func webServeCommand(exe string, log *os.File) *exec.Cmd {
	cmd := exec.Command(exe, "serve")
	cmd.Env = append(os.Environ(), serveDetachedEnv+"=1")
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

func init() {
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Open the web page in your browser, logged in (the user only)",
		Long: "Starts curia serve in the background if it is not running, makes a login link that works\n" +
			"once for about a minute, and opens it, so the browser lands logged in. Needs serve.web.\n" +
			"--url-only prints the link instead of opening it. Other browsers use curia serve token.",
		Annotations: userOnlyMark(),
		Args:        cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := webGuard(); err != nil {
				return err
			}
			return runWeb(cmd, args)
		},
	}
	cmd.Flags().BoolVar(&webURLOnly, "url-only", false, "print the login link and open nothing")
	rootCmd.AddCommand(cmd)
}

func runWeb(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if !cfg.Serve.Web {
		return errors.New("curia web: the web page is off: run curia config set serve.web true")
	}
	addr, err := serveListenAddr("", cfg.Serve)
	if err != nil {
		return err
	}
	if err = webEnsureServe(cmd.Context(), cfg, addr); err != nil {
		return err
	}
	link, err := webLoginURL(cmd.Context(), cfg)
	if err != nil {
		return err
	}
	if webURLOnly {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), link)
		return err
	}
	if err = webOpen(link); err != nil {
		return fmt.Errorf("curia web: could not open the browser: %w (run curia web --url-only)", err)
	}
	return nil
}

// webEnsureServe returns once something answers on addr, starting curia serve if nothing does.
func webEnsureServe(ctx context.Context, cfg config.Config, addr string) error {
	if webAnswers(ctx, addr) {
		return nil
	}
	logPath := filepath.Join(filepath.Dir(cfg.DBPath), "serve.log")
	if err := webSpawn(logPath); err != nil {
		return fmt.Errorf("curia web: could not start curia serve: %w", err)
	}
	for deadline := time.Now().Add(webServeWait); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if webAnswers(ctx, addr) {
			return nil
		}
	}
	return fmt.Errorf("curia web: curia serve did not answer on %s within %s (see %s)", addr, webServeWait, logPath)
}

func webAnswers(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

var webBadNameChars = regexp.MustCompile(`[^a-z0-9_-]+`)

// webDeviceName is the device this Mac logs in as: its host name, as serve token allows.
func webDeviceName() string {
	h, _ := os.Hostname()
	n := strings.Trim(webBadNameChars.ReplaceAllString(strings.ToLower(h), "-"), "-")
	if n == "" {
		return "this-mac"
	}
	return n[:min(len(n), 32)]
}

// webLoginURL makes (or reuses) this Mac's device and a link that works once; neither token is shown or kept.
func webLoginURL(ctx context.Context, cfg config.Config) (string, error) {
	st, err := openStore(cfg)
	if err != nil {
		return "", err
	}
	defer func() { _ = st.Close() }()
	now, name := clock(), webDeviceName()
	_, hash, err := notify.NewToken(rand.Reader) // the device's own token is never needed: a link logs in by device name
	if err != nil {
		return "", err
	}
	if err = st.AddDevice(ctx, name, hash, now); err != nil && !errors.Is(err, store.ErrDeviceExists) {
		return "", err
	}
	plain, linkHash, err := notify.NewToken(rand.Reader)
	if err != nil {
		return "", err
	}
	if err = st.AddWebLogin(ctx, name, linkHash, now, now.Add(webLinkTTL)); err != nil {
		return "", err
	}
	return serveBaseURL(cfg) + "/login/" + plain, nil
}

// webGuard is userOnly, except that `--url-only` run by Curia.app (macos/, decision 0047), which has no
// terminal, gets only the agent checks. An agent that starts the app gets nothing: the link goes into
// the app's own window. shortcut: the app is known by its path, which any same-user process can copy
// (the guard's stated limit); a secret only the app holds would need signing with a real identity.
func webGuard() error {
	if webURLOnly && webFromApp() {
		return userOnlyNoTerminal("web", "open the web page")
	}
	return userOnly("web", "open the web page")
}

// webFromApp reports whether Curia.app's executable is among the caller's first few parents (the app
// runs curia through a login shell).
func webFromApp() bool {
	table, err := userProcesses()
	if err != nil {
		return false
	}
	pid := os.Getppid()
	for range 3 {
		p, ok := table[pid]
		if !ok {
			return false
		}
		if strings.HasSuffix(p.Comm, "/Curia.app/Contents/MacOS/Curia") {
			return true
		}
		pid = p.PPID
	}
	return false
}
