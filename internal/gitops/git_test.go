package gitops

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// subprocessTimeout is the bound cmd/curia passes to Info (its hook's subprocess timeout).
const subprocessTimeout = time.Second

// fakeGitArgs is the argv Info passes after `-C <cwd>`.
const fakeGitArgs = "rev-parse --path-format=absolute --show-toplevel --absolute-git-dir --git-common-dir"

// useFakeGit puts a "git" on PATH that is a symlink to /bin/sh and returns
// the cwd to pass to Info: a shell script file. Info runs
// `git -C <cwd> <args>`, which /bin/sh reads as -C (noclobber) and then runs
// the script with <args> as $1, $2, ... (A real executable would need a file
// mode gosec rejects in tests.) This depends on Info's argv: should it
// change, sh rejects the options, or the script exits 97 naming the
// arguments, and the test sees that failure in the log rather than passing.
// Every run appends a line to the returned calls file.
func useFakeGit(t *testing.T, script string) (cwd, calls string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Symlink("/bin/sh", filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	cwd = filepath.Join(dir, "fake-git.sh")
	calls = filepath.Join(dir, "calls")
	guard := "echo run >> '" + calls + "'\n" +
		`[ "$*" = "` + fakeGitArgs + `" ] || { echo "fake git: unexpected arguments: $*" >&2; exit 97; }` + "\n"
	if err := os.WriteFile(cwd, []byte(guard+script), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return cwd, calls
}

// gitRun runs git in dir with Env and a fixed identity.
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Env = Env()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// fakeGitDir makes a directory holding a HEAD file with head as content,
// for the fake git to print as its git dir.
func fakeGitDir(t *testing.T, head string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "HEAD"), []byte(head), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// hermeticGit keeps the real git from reading the user's config or finding
// a repository above the test's temp dirs. It returns a fresh temp dir.
func hermeticGit(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return dir
}

// gitInit makes dir a git repository on branch. It runs git with Env, so
// a GIT_DIR inherited from a git hook cannot make it reinitialise (and mark
// bare) the repository running the tests.
func gitInit(t *testing.T, dir, branch string) {
	t.Helper()
	cmd := exec.Command("git", "init", "-q", "-b", branch, dir)
	cmd.Env = Env()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
}

func testLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

func logLines(buf *bytes.Buffer) []string {
	if buf.Len() == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
}

func TestGitInfo(t *testing.T) {
	dir := hermeticGit(t)
	// A git hook (lefthook's pre-commit runs these tests) exports GIT_DIR and
	// friends; Info must look at cwd regardless.
	other := t.TempDir()
	gitInit(t, other, "main")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	logger, buf := testLogger()

	if repo, branch, wt := Info(context.Background(), dir, logger, subprocessTimeout); repo != "" || branch != "" || wt != "" {
		t.Errorf("outside a repo: %q, %q, %q", repo, branch, wt)
	}
	if repo, branch, wt := Info(context.Background(), "", logger, subprocessTimeout); repo != "" || branch != "" || wt != "" {
		t.Errorf("empty cwd: %q, %q, %q", repo, branch, wt)
	}
	if lines := logLines(buf); lines != nil {
		t.Errorf("logged for a directory outside a repo: %q", lines)
	}

	gitInit(t, dir, "feat/x") // no commits yet: HEAD names an unborn branch
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	repo, branch, wt := Info(context.Background(), sub, logger, subprocessTimeout)
	wantRepo, _ := filepath.EvalSymlinks(dir)
	if repo != wantRepo || branch != "feat/x" || wt != "" {
		t.Errorf("Info = %q, %q, %q, want %q, feat/x and no worktree", repo, branch, wt, wantRepo)
	}
	if lines := logLines(buf); lines != nil {
		t.Errorf("logged for a good repo: %q", lines)
	}
}

func TestGitInfoLogsMissingGit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	logger, buf := testLogger()
	if repo, branch, wt := Info(context.Background(), t.TempDir(), logger, subprocessTimeout); repo != "" || branch != "" || wt != "" {
		t.Errorf("without git: %q, %q, %q", repo, branch, wt)
	}
	if lines := logLines(buf); len(lines) != 1 || !strings.Contains(lines[0], "git failed") {
		t.Errorf("log = %q, want one git failure", lines)
	}
}

func TestGitInfoLogsTimeout(t *testing.T) {
	// sleep is a grandchild holding stdout after git (sh) is killed, as a
	// hook or pager git started might be.
	cwd, _ := useFakeGit(t, "/bin/sleep 5\nexit 0\n")
	logger, buf := testLogger()
	start := time.Now()
	repo, branch, wt := Info(context.Background(), cwd, logger, subprocessTimeout)
	// The grandchild keeps stdout open for 5s; gitWaitDelay stops the wait
	// soon after the timeout, well before the grandchild exits.
	elapsed := time.Since(start)
	if elapsed < subprocessTimeout || elapsed > subprocessTimeout+time.Second {
		t.Errorf("Info took %v, want about %v", elapsed, subprocessTimeout)
	}
	if repo != "" || branch != "" || wt != "" {
		t.Errorf("after a timeout: %q, %q, %q", repo, branch, wt)
	}
	if lines := logLines(buf); len(lines) != 1 || !strings.Contains(lines[0], "timed out") {
		t.Errorf("log = %q, want one timeout line", lines)
	}
}

// Ruling 30 and plan section 4.5: one git process per SessionStart gives the
// top level, the git dir and the common dir; the branch comes from the HEAD
// file in the git dir it reports. Here the common dir names a linked
// worktree of /fake/repo.
func TestGitInfoIsOneProcess(t *testing.T) {
	gitDir := fakeGitDir(t, "ref: refs/heads/feat/one\n")
	cwd, calls := useFakeGit(t, "printf '/fake/wt\\n%s\\n/fake/repo/.git\\n' '"+gitDir+"'\n")
	logger, buf := testLogger()
	repo, branch, wt := Info(context.Background(), cwd, logger, subprocessTimeout)
	if repo != "/fake/repo" || branch != "feat/one" || wt != "/fake/wt" {
		t.Errorf("Info = %q, %q, %q, want /fake/repo, feat/one, /fake/wt", repo, branch, wt)
	}
	if b, _ := os.ReadFile(filepath.Clean(calls)); string(b) != "run\n" {
		t.Errorf("git ran %d times, want once", strings.Count(string(b), "run"))
	}
	if lines := logLines(buf); lines != nil {
		t.Errorf("log = %q, want none", lines)
	}
}

func TestGitInfoLinkedWorktree(t *testing.T) {
	dir := hermeticGit(t)
	gitInit(t, dir, "main")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	wt := filepath.Join(t.TempDir(), "wt")
	gitRun(t, dir, "worktree", "add", "-q", "-b", "feat/wt", wt)
	logger, buf := testLogger()
	repo, branch, worktree := Info(context.Background(), wt, logger, subprocessTimeout)
	wantRepo, _ := filepath.EvalSymlinks(dir)
	wantWorktree, _ := filepath.EvalSymlinks(wt)
	if repo != wantRepo || branch != "feat/wt" || worktree != wantWorktree {
		t.Errorf("Info = %q, %q, %q, want %q, feat/wt, %q", repo, branch, worktree, wantRepo, wantWorktree)
	}
	if lines := logLines(buf); lines != nil {
		t.Errorf("log = %q, want none", lines)
	}
}

func TestGitInfoDetachedHead(t *testing.T) {
	dir := hermeticGit(t)
	gitInit(t, dir, "main")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	gitRun(t, dir, "checkout", "-q", "--detach")
	logger, buf := testLogger()
	repo, branch, wt := Info(context.Background(), dir, logger, subprocessTimeout)
	wantRepo, _ := filepath.EvalSymlinks(dir)
	if repo != wantRepo || branch != "" || wt != "" {
		t.Errorf("Info = %q, %q, %q, want %q and no branch or worktree", repo, branch, wt, wantRepo)
	}
	if lines := logLines(buf); lines != nil {
		t.Errorf("log = %q, want none", lines)
	}
}

// A HEAD that is a FIFO (a hostile or broken checkout) must not block the
// hook: opening or reading it would wait for a writer that never comes.
func TestGitInfoHeadFIFODoesNotBlock(t *testing.T) {
	gitDir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(gitDir, "HEAD"), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd, _ := useFakeGit(t, "printf '/fake/repo\\n%s\\n/fake/repo/.git\\n' '"+gitDir+"'\n")
	logger, buf := testLogger()
	start := time.Now()
	done := make(chan [3]string, 1)
	go func() {
		repo, branch, wt := Info(context.Background(), cwd, logger, subprocessTimeout)
		done <- [3]string{repo, branch, wt}
	}()
	select {
	case got := <-done:
		if got != [3]string{"/fake/repo", "", ""} {
			t.Errorf("Info = %q, want /fake/repo and no branch", got)
		}
	case <-time.After(subprocessTimeout + time.Second):
		t.Fatalf("Info still blocked on a FIFO HEAD after %v", time.Since(start))
	}
	if lines := logLines(buf); len(lines) != 1 || !strings.Contains(lines[0], "HEAD") {
		t.Errorf("log = %q, want one line about HEAD", lines)
	}
}

// The HEAD file is untrusted: an oversized one is not read whole and gives
// no branch; a missing one is logged.
func TestGitInfoBadHeadFile(t *testing.T) {
	for name, tc := range map[string]struct {
		gitDir, wantLog string
	}{
		"oversized": {fakeGitDir(t, "ref: refs/heads/"+strings.Repeat("x", 1<<20)), "HEAD"},
		"missing":   {t.TempDir(), "HEAD"},
	} {
		t.Run(name, func(t *testing.T) {
			cwd, _ := useFakeGit(t, "printf '/fake/repo\\n%s\\n/fake/repo/.git\\n' '"+tc.gitDir+"'\n")
			logger, buf := testLogger()
			repo, branch, wt := Info(context.Background(), cwd, logger, subprocessTimeout)
			if repo != "/fake/repo" || branch != "" || wt != "" {
				t.Errorf("Info = %q, %q, %q, want /fake/repo and no branch or worktree", repo, branch, wt)
			}
			if lines := logLines(buf); len(lines) != 1 || !strings.Contains(lines[0], tc.wantLog) {
				t.Errorf("log = %q, want one line about %s", lines, tc.wantLog)
			}
		})
	}
}

func TestGitInfoMainWorktree(t *testing.T) {
	dir := hermeticGit(t)
	gitInit(t, dir, "main")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	// A linked worktree elsewhere does not change what the main one reports.
	gitRun(t, dir, "worktree", "add", "-q", "-b", "feat/wt", filepath.Join(t.TempDir(), "wt"))
	logger, buf := testLogger()
	repo, branch, wt := Info(context.Background(), dir, logger, subprocessTimeout)
	wantRepo, _ := filepath.EvalSymlinks(dir)
	if repo != wantRepo || branch != "main" || wt != "" {
		t.Errorf("Info = %q, %q, %q, want %q, main and no worktree", repo, branch, wt, wantRepo)
	}
	if lines := logLines(buf); lines != nil {
		t.Errorf("log = %q, want none", lines)
	}
}

func TestGitInfoSubdirectoryOfWorktree(t *testing.T) {
	dir := hermeticGit(t)
	gitInit(t, dir, "main")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	wt := filepath.Join(t.TempDir(), "wt")
	gitRun(t, dir, "worktree", "add", "-q", "-b", "curia/T-7-x", wt)
	sub := filepath.Join(wt, "a", "b")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	logger, buf := testLogger()
	repo, branch, worktree := Info(context.Background(), sub, logger, subprocessTimeout)
	wantRepo, _ := filepath.EvalSymlinks(dir)
	wantWorktree, _ := filepath.EvalSymlinks(wt)
	if repo != wantRepo || branch != "curia/T-7-x" || worktree != wantWorktree {
		t.Errorf("Info = %q, %q, %q, want %q, curia/T-7-x, %q", repo, branch, worktree, wantRepo, wantWorktree)
	}
	if lines := logLines(buf); lines != nil {
		t.Errorf("log = %q, want none", lines)
	}
}

// Only a common dir named .git outside the top level marks a linked
// worktree; any other (a submodule's, under .git/modules) leaves the top
// level as the repository.
func TestGitInfoRepoFromCommonDir(t *testing.T) {
	gitDir := fakeGitDir(t, "ref: refs/heads/main\n")
	for common, want := range map[string][2]string{
		"/fake/top/.git":             {"/fake/top", ""},
		"/fake/main/.git":            {"/fake/main", "/fake/top"},
		"/fake/super/.git/modules/x": {"/fake/top", ""},
	} {
		cwd, _ := useFakeGit(t, "printf '/fake/top\\n%s\\n%s\\n' '"+gitDir+"' '"+common+"'\n")
		logger, buf := testLogger()
		repo, branch, wt := Info(context.Background(), cwd, logger, subprocessTimeout)
		if repo != want[0] || branch != "main" || wt != want[1] {
			t.Errorf("common dir %s: Info = %q, %q, %q, want %q, main, %q", common, repo, branch, wt, want[0], want[1])
		}
		if lines := logLines(buf); lines != nil {
			t.Errorf("common dir %s: log = %q, want none", common, lines)
		}
	}
}

// Output that is not three absolute paths is logged once and yields
// nothing.
func TestGitInfoUnexpectedOutput(t *testing.T) {
	gitDir := fakeGitDir(t, "ref: refs/heads/main\n")
	for name, out := range map[string]string{
		"two lines":     "/fake/top\n" + gitDir + "\n",
		"four lines":    "/fake/top\n" + gitDir + "\n/fake/top/.git\n/extra\n",
		"empty line":    "/fake/top\n\n/fake/top/.git\n",
		"relative path": "fake/top\n" + gitDir + "\n/fake/top/.git\n",
	} {
		t.Run(name, func(t *testing.T) {
			cwd, _ := useFakeGit(t, "printf '%s' '"+out+"'\n")
			logger, buf := testLogger()
			if repo, branch, wt := Info(context.Background(), cwd, logger, subprocessTimeout); repo != "" || branch != "" || wt != "" {
				t.Errorf("Info = %q, %q, %q, want nothing", repo, branch, wt)
			}
			if lines := logLines(buf); len(lines) != 1 || !strings.Contains(lines[0], "unexpected output") {
				t.Errorf("log = %q, want one line about unexpected output", lines)
			}
		})
	}
}

// TestRunGroupOwnProcessGroup: the child leads a process group of its own,
// so a signal to Curia's group does not reach it.
func TestRunGroupOwnProcessGroup(t *testing.T) {
	out, _, err := RunProcessGroup(context.Background(), "", os.Environ(), "/bin/sh", "-c", "ps -o pgid= -p $$; echo $$")
	if err != nil {
		t.Fatal(err)
	}
	pgid, pid, _ := strings.Cut(out, "\n")
	if strings.TrimSpace(pgid) != strings.TrimSpace(pid) {
		t.Errorf("the child's process group is %s, want its own (%s)", pgid, pid)
	}
	if strings.TrimSpace(pgid) == strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("the child is in Curia's process group %s", pgid)
	}
}

// TestRunGroupStopsWithTermThenKill: when the context ends the child gets
// SIGTERM first; one that ignores it is killed after the grace period, with
// what is left of its group.
func TestRunGroupStopsWithTermThenKill(t *testing.T) {
	prev := groupGrace
	groupGrace = 300 * time.Millisecond
	t.Cleanup(func() { groupGrace = prev })

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	out, _, err := RunProcessGroup(ctx, "", os.Environ(), "/bin/sh", "-c", "trap 'echo got TERM; exit 3' TERM; sleep 30 & wait")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 || out != "got TERM" {
		t.Errorf("a child that stops on SIGTERM: out %q, err %v; want it to see TERM and exit 3", out, err)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	pidFile := filepath.Join(t.TempDir(), "pid")
	start := time.Now()
	_, _, err = RunProcessGroup(ctx2, "", os.Environ(), "/bin/sh", "-c", "trap '' TERM; sleep 30 & echo $! > '"+pidFile+"'; wait")
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("RunProcessGroup took %s to stop a child that ignores SIGTERM", took)
	}
	if ws, ok := exitStatus(err); !ok || ws.Signal() != syscall.SIGKILL {
		t.Errorf("a child that ignores SIGTERM: err %v, want it killed", err)
	}
	b, rerr := os.ReadFile(filepath.Clean(pidFile))
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the child's own child %d still runs", pid)
		}
	}
}

// TestRunGroupOutputInFiles: what the child writes is kept, at most
// groupMaxOut bytes of each stream, and it does not die writing once no one
// reads.
func TestRunGroupOutputInFiles(t *testing.T) {
	out, errOut, err := RunProcessGroup(context.Background(), "", os.Environ(), "/bin/sh", "-c",
		"echo out; echo err >&2; head -c 200000 /dev/zero | tr '\\0' x")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "out\nxxx") || len(out) != groupMaxOut {
		t.Errorf("stdout starts %q and is %d bytes, want %d", out[:min(10, len(out))], len(out), groupMaxOut)
	}
	if errOut != "err" {
		t.Errorf("stderr = %q", errOut)
	}
}

// exitStatus is the wait status of a child that err says did not exit 0.
func exitStatus(err error) (syscall.WaitStatus, bool) {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return 0, false
	}
	ws, ok := exit.Sys().(syscall.WaitStatus)
	return ws, ok
}

// CurrentBranch names the checked-out branch, and "" when HEAD is detached (MIT-484).
func TestCurrentBranch(t *testing.T) {
	repo := worktreeRepo(t, "cur")
	if got, err := CurrentBranch(context.Background(), repo); err != nil || got != "main" {
		t.Fatalf("CurrentBranch = %q, %v; want main", got, err)
	}
	gitRun(t, repo, "checkout", "-q", "--detach")
	if got, err := CurrentBranch(context.Background(), repo); err != nil || got != "" {
		t.Fatalf("detached CurrentBranch = %q, %v; want empty", got, err)
	}
}
