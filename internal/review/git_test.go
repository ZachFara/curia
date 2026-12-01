package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/lifecycle"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/store"
	"github.com/ZachFara/curia/internal/task"
	"github.com/ZachFara/curia/internal/testkit"
)

// reviewBranch is task T-1's branch in the review fixture.
const reviewBranch = testkit.ReviewBranch

// reviewFixture is testkit's review fixture.
type reviewFixture struct{ *testkit.ReviewFixture }

func reviewNew(t *testing.T) *reviewFixture {
	t.Helper()
	return &reviewFixture{testkit.NewReview(t, testkit.SpawnedFrom(testkit.NewSpawnFixture(t), lifecycle.SpawnOptions{}))}
}

// approve runs Approve on R-1 as the flag form does. seen "" is the
// branch's head now, as for a user who has just looked at it (a branch that
// does not resolve gives a commit id no branch is at).
func (f *reviewFixture) approve(how model.ApproveHow, seen string) (string, error) {
	f.T.Helper()
	if seen == "" {
		seen = strings.Repeat("0", 40)
		if out, err := gitops.Output(context.Background(), gitops.GitLimit, f.Repo, "rev-parse", "--verify", "-q", "refs/heads/"+reviewBranch); err == nil {
			seen = out
		}
	}
	return Approve(context.Background(), Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: how, Seen: seen, Via: model.AnsweredCLI, Now: f.Now})
}

// reviewNoControl fails when s holds a control rune other than a line break.
func reviewNoControl(t *testing.T, what, s string) {
	t.Helper()
	for _, r := range s {
		if r != '\n' && (unicode.IsControl(r) || !unicode.IsPrint(r) && r != ' ') {
			t.Errorf("%s holds %U: %q", what, r, s)
			return
		}
	}
}

func TestDiffStatAgainstBase(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnBranch("README", "hello, auth\n", "readme")
	f.CommitOnMain("main.txt", "moved on\n", "main moves on")
	stat, note, head := DiffStat(context.Background(), f.Get("T-1"), 100)
	for _, want := range []string{"auth.go", "README", "2 files changed"} {
		if !strings.Contains(stat, want) {
			t.Errorf("stat lacks %q:\n%s", want, stat)
		}
	}
	if strings.Contains(stat, "main.txt") {
		t.Errorf("stat holds the base's own change (two dots, not three):\n%s", stat)
	}
	if note != "" {
		t.Errorf("note = %q, want none", note)
	}
	if want := f.Head(f.Wt, "HEAD"); head != want {
		t.Errorf("head = %q, want the branch's %q", head, want)
	}
	// The width is git's --stat width.
	f.CommitOnBranch(strings.Repeat("long-name-", 12)+".go", "x\n", "long")
	narrow, _, _ := DiffStat(context.Background(), f.Get("T-1"), 40)
	for l := range strings.SplitSeq(narrow, "\n") {
		if n := len([]rune(l)); n > 40 && !strings.Contains(l, "changed") {
			t.Errorf("at width 40 a line is %d wide: %q", n, l)
		}
	}
}

func TestDiffStatNotes(t *testing.T) {
	f := reviewNew(t)
	ctx := context.Background()
	testkit.WorktreeWrite(t, filepath.Join(f.Wt, "scratch.txt"), "not committed\n")
	if _, note, _ := DiffStat(ctx, f.Get("T-1"), 100); note != "the worktree has uncommitted changes that are not in this diff" {
		t.Errorf("dirty worktree: note = %q", note)
	}

	gone := model.Task{ID: "T-7", Repo: f.Repo, BaseBranch: "main", Branch: "curia/T-7-gone"}
	if stat, note, head := DiffStat(ctx, gone, 100); note != "branch curia/T-7-gone does not exist" || stat != "" || head != "" {
		t.Errorf("missing branch: stat %q, note %q, head %q", stat, note, head)
	}

	testkit.GitRun(t, f.Repo, "branch", "curia/T-8-same", "main")
	same := model.Task{ID: "T-8", Repo: f.Repo, BaseBranch: "main", Branch: "curia/T-8-same"}
	if _, note, _ := DiffStat(ctx, same, 100); note != "the branch has no commits beyond main" {
		t.Errorf("no commits beyond base: note = %q", note)
	}

	none := model.Task{ID: "T-9", Repo: f.Repo, BaseBranch: "main"}
	if _, note, _ := DiffStat(ctx, none, 100); !strings.Contains(note, "no branch") {
		t.Errorf("no branch: note = %q", note)
	}

	hostile := model.Task{ID: "T-9", Repo: f.Repo, BaseBranch: "main", Branch: "--output=/tmp/x"}
	if stat, note, _ := DiffStat(ctx, hostile, 100); stat != "" || !strings.Contains(note, "not a valid branch name") {
		t.Errorf("hostile branch: stat %q, note %q", stat, note)
	}
}

func TestDiffStatIsCappedAndClean(t *testing.T) {
	f := reviewNew(t)
	for i := range 400 {
		testkit.WorktreeWrite(t, filepath.Join(f.Wt, "many", fmt.Sprintf("f%03d.txt", i)), "x\n")
	}
	testkit.WorktreeWrite(t, filepath.Join(f.Wt, "esc\x1b[31mred.txt"), "x\n")
	testkit.GitRun(t, f.Wt, "add", "-A")
	testkit.GitRun(t, f.Wt, "commit", "-q", "-m", "many")
	stat, _, _ := DiffStat(context.Background(), f.Get("T-1"), 100)
	lines := strings.Split(stat, "\n")
	// 402 files (auth.go, the ESC file, 400 more) and the summary: 403 lines.
	if len(lines) != 201 || lines[200] != "… 203 more lines" {
		t.Errorf("stat has %d lines ending %q, want 200 and \"… 203 more lines\"", len(lines), lines[len(lines)-1])
	}
	if len(stat) > 64<<10 {
		t.Errorf("stat is %d bytes, want at most 64 KiB", len(stat))
	}
	reviewNoControl(t, "stat", stat)
}

func TestDiffStatWorksWithoutWorktree(t *testing.T) {
	f := reviewNew(t)
	testkit.GitRun(t, f.Repo, "worktree", "remove", f.Wt) // as a pause leaves it
	stat, note, head := DiffStat(context.Background(), f.Get("T-1"), 100)
	if !strings.Contains(stat, "auth.go") || note != "" || head == "" {
		t.Errorf("without the worktree: stat %q, note %q, head %q; want the stat from the main repository", stat, note, head)
	}
}

func TestMergeHappyPath(t *testing.T) {
	f := reviewNew(t)
	mainBefore, branchHead := f.Head(f.Repo, "main"), f.Head(f.Wt, "HEAD")
	stat, head, err := Check(context.Background(), f.St, f.Get("T-1"))
	if err != nil {
		t.Fatal(err)
	}
	if head != branchHead || !strings.Contains(stat, "auth.go") {
		t.Fatalf("Check = %q, %q; want the branch head %q and its stat", stat, head, branchHead)
	}
	if err = gitops.Merge(context.Background(), f.Get("T-1"), head); err != nil {
		t.Fatal(err)
	}
	if got := f.Head(f.Repo, "main^1"); got != mainBefore {
		t.Errorf("first parent = %s, want main's old head %s", got, mainBefore)
	}
	if got := f.Head(f.Repo, "main^2"); got != branchHead {
		t.Errorf("second parent = %s, want the branch head %s", got, branchHead)
	}
	if got := testkit.WorktreeGit(t, f.Repo, "log", "-1", "--format=%s"); got != "Merge branch '"+reviewBranch+"' into main" {
		t.Errorf("merge subject = %q", got)
	}
	if got := f.Head(f.Wt, "HEAD"); got != branchHead {
		t.Errorf("worktree HEAD = %s, want it untouched at %s", got, branchHead)
	}
	if got := testkit.WorktreeGit(t, f.Wt, "symbolic-ref", "HEAD"); got != "refs/heads/"+reviewBranch {
		t.Errorf("worktree is on %q", got)
	}
	if s := f.Status(); s != "" {
		t.Errorf("main checkout status = %q, want clean", s)
	}
}

func TestMergeRefusesMovedBranch(t *testing.T) {
	f := reviewNew(t)
	_, head, err := Check(context.Background(), f.St, f.Get("T-1"))
	if err != nil {
		t.Fatal(err)
	}
	f.CommitOnBranch("late.go", "package auth\n", "late") // after the checks, before the merge
	before := f.Head(f.Repo, "HEAD")
	if err = gitops.Merge(context.Background(), f.Get("T-1"), head); !errors.Is(err, gitops.ErrBranchChanged) {
		t.Fatalf("gitops.Merge = %v, want the changed-branch refusal", err)
	}
	if f.Head(f.Repo, "HEAD") != before || f.Status() != "" {
		t.Error("the repository changed")
	}
}

func TestMergeIntoBaseThatMoved(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnMain("main.txt", "moved on\n", "main moves on")
	moved, branchHead := f.Head(f.Repo, "main"), f.Head(f.Wt, "HEAD")
	if _, err := f.approve(model.ApproveMerge, ""); err != nil {
		t.Fatal(err)
	}
	if f.Head(f.Repo, "main^1") != moved || f.Head(f.Repo, "main^2") != branchHead {
		t.Errorf("parents = %s %s, want %s %s", f.Head(f.Repo, "main^1"), f.Head(f.Repo, "main^2"), moved, branchHead)
	}
}

// reviewRefusal is one row of TestMergeRefusals: a change to the fixture
// and the refusal it must cause.
type reviewRefusal struct {
	name, want string
	setup      func(f *reviewFixture)
	seen       string
}

func reviewRefusals() []reviewRefusal {
	setBranch := func(b string) func(f *reviewFixture) {
		return func(f *reviewFixture) { f.Update("T-1", func(tk *model.Task) { tk.Branch = b }) }
	}
	rows := []reviewRefusal{
		{name: "no branch", want: "T-1 has no branch", setup: setBranch("")},
		{name: "branch does not resolve", want: "branch " + reviewBranch + " does not exist", setup: func(f *reviewFixture) {
			testkit.GitRun(f.T, f.Repo, "worktree", "remove", f.Wt)
			testkit.GitRun(f.T, f.Repo, "branch", "-D", reviewBranch)
		}},
		{name: "base -x", want: `refusing base "-x"`, setup: func(f *reviewFixture) {
			f.Update("T-1", func(tk *model.Task) { tk.BaseBranch = "-x" })
		}},
		{name: "agent working", want: "the agent is still working; wait for it to stop", setup: func(f *reviewFixture) {
			testkit.LifecycleSession(f.SpawnFixture, testkit.LifecycleLead, "%100", model.StateWorking, f.Now)
		}},
		{name: "agent waiting", want: "the agent is still working; wait for it to stop", setup: func(f *reviewFixture) {
			testkit.LifecycleSession(f.SpawnFixture, testkit.LifecycleLead, "%100", model.StateWaiting, f.Now)
		}},
		{name: "dirty worktree", want: "uncommitted changes in ", setup: func(f *reviewFixture) {
			testkit.WorktreeWrite(f.T, filepath.Join(f.Wt, "auth.go"), "package auth // edited\n")
		}},
		{name: "no commits beyond base", want: "nothing to merge: " + reviewBranch + " has no commits beyond main", setup: func(f *reviewFixture) {
			testkit.GitRun(f.T, f.Repo, "merge", "-q", "--ff-only", reviewBranch)
		}},
		{
			name: "another branch checked out", want: " has other checked out, not main: check out main there, or approve with --pr",
			setup: func(f *reviewFixture) { testkit.GitRun(f.T, f.Repo, "switch", "-q", "-c", "other") },
		},
		{name: "detached HEAD", want: " has a detached HEAD checked out, not main", setup: func(f *reviewFixture) {
			testkit.GitRun(f.T, f.Repo, "switch", "-q", "--detach")
		}},
		{name: "rebase under way", want: " is in the middle of a rebase", setup: func(f *reviewFixture) {
			if err := os.Mkdir(filepath.Join(f.Repo, ".git", "rebase-merge"), 0o700); err != nil {
				f.T.Fatal(err)
			}
		}},
		{name: "task stored dropped", want: "T-1 is dropped: nothing to approve", setup: func(f *reviewFixture) {
			f.Update("T-1", func(tk *model.Task) { tk.Status = model.TaskDropped })
		}},
		{name: "branch moved since shown", want: "the branch changed since you looked: " + reviewBranch + " is now at ", seen: strings.Repeat("0", 40)},
	}
	for _, b := range []string{"-x", "--upload-pack=touch /tmp/pwned", "curia/T-1;rm -rf", "a..b", "/abs", "curia/T-1 x", "$(id)"} {
		rows = append(rows, reviewRefusal{name: "hostile branch " + b, want: "not a valid branch name", setup: setBranch(b)})
	}
	return rows
}

func TestMergeRefusals(t *testing.T) {
	for _, row := range reviewRefusals() {
		t.Run(row.name, func(t *testing.T) {
			f := reviewNew(t)
			if row.setup != nil {
				row.setup(f)
			}
			before := f.Head(f.Repo, "HEAD")
			line, err := f.approve(model.ApproveMerge, row.seen)
			if err == nil || !strings.Contains(err.Error(), row.want) {
				t.Fatalf("approve = %q, %v; want an error with %q", line, err, row.want)
			}
			if got := f.Head(f.Repo, "HEAD"); got != before {
				t.Errorf("HEAD moved from %s to %s", before, got)
			}
			f.WantPending()
		})
	}
}

func TestMergeRefusesWhileUserMerges(t *testing.T) {
	f := reviewNew(t)
	// The user's own merge, stopped on a conflict.
	testkit.GitRun(t, f.Repo, "switch", "-q", "-c", "mine")
	f.CommitOnMain("README", "mine\n", "mine")
	testkit.GitRun(t, f.Repo, "switch", "-q", "main")
	f.CommitOnMain("README", "theirs\n", "theirs")
	cmd := exec.Command("git", "-C", f.Repo, "merge", "mine")
	cmd.Env = gitops.Env()
	if err := cmd.Run(); err == nil {
		t.Fatal("the user's merge did not stop on a conflict")
	}
	status := f.Status()
	_, err := f.approve(model.ApproveMerge, "")
	if err == nil || !strings.Contains(err.Error(), "is in the middle of a merge") {
		t.Fatalf("approve error = %v, want the refusal of a merge under way", err)
	}
	if !f.HasMergeHead() {
		t.Error("the user's merge was aborted")
	}
	if got := f.Status(); got != status {
		t.Errorf("status changed from %q to %q", status, got)
	}
	f.WantPending()
}

// TestMergeRefusesConflictBeforeMerging: a merge that would conflict is
// refused from git merge-tree's result before git merge runs, with the
// conflicting paths named; nothing in the checkout changes.
func TestMergeRefusesConflictBeforeMerging(t *testing.T) {
	for _, dirty := range []bool{false, true} {
		t.Run(fmt.Sprintf("unrelated local change %v", dirty), func(t *testing.T) {
			f := reviewNew(t)
			f.CommitOnBranch("README", "branch side\n", "branch readme")
			f.CommitOnMain("README", "main side\n", "main readme")
			if dirty {
				f.CommitOnMain("notes.txt", "a\n", "notes")
				testkit.WorktreeWrite(t, filepath.Join(f.Repo, "notes.txt"), "my edit\n")
			}
			before, status := f.Head(f.Repo, "HEAD"), f.Status()
			calls := testkit.RecordGit(t)
			_, err := f.approve(model.ApproveMerge, "")
			if err == nil || !strings.Contains(err.Error(), "merging "+reviewBranch+" into main would conflict in README") ||
				!strings.HasSuffix(err.Error(), "Nothing was merged") {
				t.Fatalf("approve error = %v, want the conflict refused before merging", err)
			}
			if m := reviewGitCalls(calls(), "merge"); len(m) != 0 {
				t.Errorf("git merge ran: %q", m)
			}
			f.wantAsBefore(before, status)
			f.WantPending()
		})
	}
}

func TestMergeHookFailureAborts(t *testing.T) {
	for _, hook := range []string{"commit-msg", "pre-merge-commit"} {
		t.Run(hook, func(t *testing.T) {
			f := reviewNew(t)
			testkit.LifecycleHooks(f.SpawnFixture, hook, "#!/bin/sh\necho \"refused by "+hook+"\" >&2\nexit 1\n")
			before := f.Head(f.Repo, "HEAD")
			_, err := f.approve(model.ApproveMerge, "")
			if err == nil || !strings.Contains(err.Error(), "refused by "+hook) || !strings.Contains(err.Error(), "; nothing was merged") {
				t.Fatalf("approve error = %v, want the hook's message and \"; nothing was merged\"", err)
			}
			if f.HasMergeHead() {
				t.Error("MERGE_HEAD is left")
			}
			if !strings.Contains(err.Error(), "git may have left ORIG_HEAD") || !strings.HasSuffix(err.Error(), ": they are harmless and need nothing") {
				t.Errorf("approve error = %v, want the note on git's leftover files", err)
			}
			if s := f.Status(); s != "" {
				t.Errorf("status = %q, want clean", s)
			}
			if got := f.Head(f.Repo, "HEAD"); got != before {
				t.Errorf("HEAD moved to %s", got)
			}
			f.WantPending()
		})
	}
}

func TestMergeKeepsMyLocalChanges(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnMain("notes.txt", "a\n", "notes")
	testkit.WorktreeWrite(t, filepath.Join(f.Repo, "notes.txt"), "my edit\n")
	if _, err := f.approve(model.ApproveMerge, ""); err != nil {
		t.Fatalf("unrelated change: %v", err)
	}
	if got := testkit.LifecycleRead(t, filepath.Join(f.Repo, "notes.txt")); got != "my edit\n" {
		t.Errorf("notes.txt = %q, want my edit kept", got)
	}
	if s := f.Status(); s != "M notes.txt" { // trimmed: " M notes.txt"
		t.Errorf("status = %q, want notes.txt still modified", s)
	}

	g := reviewNew(t)
	g.CommitOnBranch("README", "branch side\n", "branch readme")
	testkit.WorktreeWrite(t, filepath.Join(g.Repo, "README"), "my edit\n")
	before, status := g.Head(g.Repo, "HEAD"), g.Status()
	_, err := g.approve(model.ApproveMerge, "")
	if err == nil || !strings.Contains(err.Error(), "would be overwritten") || !strings.Contains(err.Error(), "; nothing was merged") {
		t.Fatalf("overlapping change: error = %v, want git's refusal", err)
	}
	if got := testkit.LifecycleRead(t, filepath.Join(g.Repo, "README")); got != "my edit\n" {
		t.Errorf("README = %q, want my edit intact", got)
	}
	if g.Head(g.Repo, "HEAD") != before || g.Status() != status {
		t.Error("HEAD or status changed")
	}
	g.WantPending()
}

// reviewForbidden are the argv elements no approval may pass to git.
var reviewForbidden = []string{
	"--force", "-f", "--no-verify", "reset", "checkout", "stash", "clean", "-X",
	"--allow-unrelated-histories", "--force-with-lease",
}

// reviewCheckArgv fails when a recorded git call holds a forbidden
// argument, or (some) when there was no call.
func reviewCheckArgv(t *testing.T, what string, calls [][]string, some bool) {
	t.Helper()
	if some && len(calls) == 0 {
		t.Errorf("%s: the recording git saw no call", what)
	}
	for _, c := range calls {
		for _, a := range c {
			if slices.Contains(reviewForbidden, a) || strings.HasPrefix(a, "--force") {
				t.Errorf("%s: git %q holds %q", what, c, a)
			}
		}
	}
}

func TestNeverForces(t *testing.T) {
	f := reviewNew(t)
	calls := testkit.RecordGit(t)
	if _, err := f.approve(model.ApproveMerge, ""); err != nil {
		t.Fatal(err)
	}
	reviewCheckArgv(t, "merge", calls(), true)

	for _, row := range reviewRefusals() {
		g := reviewNew(t)
		if row.setup != nil {
			row.setup(g)
		}
		calls()
		if _, err := g.approve(model.ApproveMerge, row.seen); err == nil {
			t.Errorf("%s: approved", row.name)
		}
		reviewCheckArgv(t, row.name, calls(), false)
	}

	c := reviewNew(t)
	c.CommitOnBranch("README", "branch side\n", "branch readme")
	c.CommitOnMain("README", "main side\n", "main readme")
	calls()
	if _, err := c.approve(model.ApproveMerge, ""); err == nil {
		t.Error("conflict: approved")
	}
	reviewCheckArgv(t, "conflict", calls(), true)

	p := reviewNew(t)
	reviewUseGH(t, "https://github.com/o/r/pull/7\n")
	calls()
	if _, err := p.approve(model.ApprovePR, ""); err != nil {
		t.Fatal(err)
	}
	reviewCheckArgv(t, "pull request", calls(), true)
}

func TestPRPushesAndCallsGh(t *testing.T) {
	f := reviewNew(t)
	gh := reviewUseGH(t, "Creating pull request\nhttps://github.com/o/r/pull/7\n")
	head, mainBefore := f.Head(f.Wt, "HEAD"), f.Head(f.Repo, "main")
	line, err := f.approve(model.ApprovePR, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := testkit.WorktreeGit(t, f.Origin, "rev-parse", "refs/heads/"+reviewBranch); got != head {
		t.Errorf("origin has %s at %s, want %s", reviewBranch, got, head)
	}
	if _, err = gitops.Output(context.Background(), gitops.GitLimit, f.Origin, "rev-parse", "--verify", "-q", "refs/heads/main"); err == nil {
		t.Error("the base was pushed")
	}
	tk, r := f.Get("T-1"), f.Review()
	want := []string{
		"pr", "create", "--base", "main", "--head", reviewBranch,
		"--title", task.PRTitle(tk), "--body", task.PRBody(tk, r, nil),
	}
	if len(gh.calls) != 1 || gh.calls[0].dir != f.Repo || !slices.Equal(gh.calls[0].args, want) {
		t.Errorf("gh calls = %+v, want one in %s with %q", gh.calls, f.Repo, want)
	}
	if want := "R-1 approved: pull request https://github.com/o/r/pull/7 opened for " + reviewBranch + "."; line != want {
		t.Errorf("line = %q, want %q", line, want)
	}
	if r.Status != model.ReviewApproved || r.PRURL != "https://github.com/o/r/pull/7" || r.Head != head ||
		r.ApprovedHow != model.ApprovePR || !strings.Contains(r.DiffStat, "auth.go") {
		t.Errorf("review = %+v, want approved with the URL, head and stat", r)
	}
	if got := f.Head(f.Repo, "main"); got != mainBefore {
		t.Errorf("main moved to %s in pull-request mode", got)
	}
}

func TestPRArgvIsDirect(t *testing.T) {
	f := reviewNew(t)
	hostile := "a; rm -rf / $(touch x) `id` @octocat\nnext line\r\n--title=evil"
	f.Update("T-1", func(tk *model.Task) { tk.Title = "@all fix; $(x) `y`" })
	if _, _, err := f.St.CompleteTask(context.Background(), model.Review{
		TaskID: "T-1", SessionID: testkit.LifecycleLead, Summary: hostile + "\n~~~~\nescaped?", Tests: model.TestsFailed,
		TestsDetail: "1 failed; $(x)", CreatedAt: f.Now,
	}); err != nil {
		t.Fatal(err)
	}
	gh := reviewUseGH(t, "https://github.com/o/r/pull/8\n")
	if _, err := f.approve(model.ApprovePR, ""); err != nil {
		t.Fatal(err)
	}
	tk := f.Get("T-1")
	r := f.Review()
	if len(gh.calls) != 1 || len(gh.calls[0].args) != 10 {
		t.Fatalf("gh calls = %+v, want one with 10 arguments", gh.calls)
	}
	args := gh.calls[0].args
	if args[7] != task.PRTitle(tk) || strings.Contains(args[7], "@") {
		t.Errorf("title = %q, want task.PRTitle %q without @", args[7], task.PRTitle(tk))
	}
	if args[9] != task.PRBody(tk, r, nil) {
		t.Errorf("body = %q, want task.PRBody byte for byte", args[9])
	}
	if !strings.HasSuffix(args[9], "\n~~~~\n") || strings.Count(args[9], "~~~~") != 2 {
		t.Errorf("body's fence is not intact: %q", args[9])
	}
	for i, a := range args {
		if i%2 == 1 && i > 1 && strings.HasPrefix(a, "-") {
			t.Errorf("argument %d %q reaches a flag position", i, a)
		}
	}
}

func TestPRRejectsOddURL(t *testing.T) {
	for _, tc := range []struct{ out, want string }{
		{"see http://x", ""},
		{"javascript:alert(1)", ""},
		{"https://" + strings.Repeat("a", 300), ""},
		{"https://github.com/o/r/pull/1?x=y", ""},
		{"https://github.com/o/r/pull/1 extra", ""},
		{"https://github.com/o/r/pull/1\x1b[0m", ""},
		{"", ""},
		{"Creating pull request\nhttps://github.com/o/r/pull/1\n", "https://github.com/o/r/pull/1"},
		{"https://github.com/o/r/pull/1\nsee http://x", ""},
	} {
		if got := reviewPRURL([]byte(tc.out)); got != tc.want {
			t.Errorf("reviewPRURL(%q) = %q, want %q", tc.out, got, tc.want)
		}
	}
	f := reviewNew(t)
	reviewUseGH(t, "javascript:alert(1)\n")
	line, err := f.approve(model.ApprovePR, "")
	if err != nil {
		t.Fatal(err)
	}
	if r := f.Review(); r.PRURL != "" || r.Status != model.ReviewApproved {
		t.Errorf("review = %+v, want approved with no URL", r)
	}
	if !strings.Contains(line, "gh printed no URL") || strings.Contains(line, "javascript") {
		t.Errorf("line = %q", line)
	}
}

// reviewRealGH is GH as the command ships it, kept before the test
// default replaces it.
var reviewRealGH = GH

func TestPRGhMissingOrFailing(t *testing.T) {
	f := reviewNew(t)
	reviewUseGH(t, "")
	GHLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	_, err := f.approve(model.ApprovePR, "")
	if err == nil || !strings.Contains(err.Error(), "gh is not on PATH") || !strings.Contains(err.Error(), "--merge") {
		t.Fatalf("gh missing: error = %v", err)
	}
	if _, err = gitops.Output(context.Background(), gitops.GitLimit, f.Origin, "rev-parse", "--verify", "-q", "refs/heads/"+reviewBranch); err == nil {
		t.Error("gh missing: the branch was pushed")
	}
	f.WantPending()

	// The real GH, with a stand-in gh on PATH that fails after the push.
	g := reviewNew(t)
	bin := filepath.Join(t.TempDir(), "bin")
	testkit.Executable(t, bin, "gh", "#!/bin/sh\nprintf 'GraphQL: \\033[31mno\\033[0m permission\\nsecond line\\n' >&2\nexit 1\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	GH, GHLookPath = reviewRealGH, exec.LookPath
	_, err = g.approve(model.ApprovePR, "")
	if err == nil || !strings.Contains(err.Error(), "gh pr create failed") || !strings.Contains(err.Error(), "GraphQL: no permission") {
		t.Fatalf("gh failing: error = %v, want its first stderr line", err)
	}
	if strings.Contains(err.Error(), "second line") || strings.ContainsRune(err.Error(), '\x1b') {
		t.Errorf("gh failing: error = %q, want only the first line, cleaned", err)
	}
	if !strings.Contains(err.Error(), reviewBranch+" is pushed to origin") {
		t.Errorf("gh failing: error = %q, want it to say the branch is pushed", err)
	}
	if got := testkit.WorktreeGit(t, g.Origin, "rev-parse", "refs/heads/"+reviewBranch); got != g.Head(g.Wt, "HEAD") {
		t.Errorf("origin has %s, want the branch pushed", got)
	}
	g.WantPending()
}

func TestPRRealGhRunsInRepoWithArgv(t *testing.T) {
	f := reviewNew(t)
	bin := filepath.Join(t.TempDir(), "bin")
	argv := filepath.Join(filepath.Dir(bin), "argv")
	testkit.Executable(t, bin, "gh", "#!/bin/sh\npwd > '"+argv+"'\nfor a in \"$@\"; do printf '%s\\037' \"$a\"; done >> '"+argv+
		"'\necho https://github.com/o/r/pull/9\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	prevGH, prevLook := GH, GHLookPath
	GH, GHLookPath = reviewRealGH, exec.LookPath
	t.Cleanup(func() { GH, GHLookPath = prevGH, prevLook })
	if _, err := f.approve(model.ApprovePR, ""); err != nil {
		t.Fatal(err)
	}
	dir, args, _ := strings.Cut(testkit.LifecycleRead(t, argv), "\n")
	if dir != f.Repo {
		t.Errorf("gh ran in %q, want %q", dir, f.Repo)
	}
	tk, r := f.Get("T-1"), f.Review()
	want := strings.Join([]string{
		"pr", "create", "--base", "main", "--head", reviewBranch,
		"--title", task.PRTitle(tk), "--body", task.PRBody(tk, r, nil),
	}, "\x1f") + "\x1f"
	if args != want {
		t.Errorf("gh argv = %q, want %q", args, want)
	}
	if r.PRURL != "https://github.com/o/r/pull/9" {
		t.Errorf("pr_url = %q", r.PRURL)
	}
}

func TestPRRefusedWhenBranchMovesAfterPush(t *testing.T) {
	f := reviewNew(t)
	head := f.Head(f.Wt, "HEAD")
	gh := reviewUseGH(t, "https://github.com/o/r/pull/7\n")
	// A commit lands on the branch while the push runs: the pre-push hook
	// stands in for the agent.
	testkit.LifecycleHooks(f.SpawnFixture, "pre-push", "#!/bin/sh\nunset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE\ncd '"+f.Wt+"' && echo late > late.txt && git add late.txt && "+
		"git -c user.name=t -c user.email=t@example.com commit -q -m late --no-verify\n")
	_, err := f.approve(model.ApprovePR, "")
	if err == nil || !strings.Contains(err.Error(), "is pushed to origin at "+head[:7]+", but "+gitops.ErrBranchChanged.Error()) {
		t.Fatalf("error = %v, want the pushed-but-changed refusal", err)
	}
	if len(gh.calls) != 0 {
		t.Errorf("gh ran: %+v", gh.calls)
	}
	if got := testkit.WorktreeGit(t, f.Origin, "rev-parse", "refs/heads/"+reviewBranch); got != head {
		t.Errorf("origin has %s, want exactly the approved %s", got, head)
	}
	f.WantPending()
}

func TestDiffCmdTable(t *testing.T) {
	f := reviewNew(t)
	var looked []string
	reviewUseDiffTools(t, func(name string) (string, error) {
		looked = append(looked, name)
		if name == "missing" {
			return "", exec.ErrNotFound
		}
		return "/opt/bin/" + name, nil
	})
	tk := f.Get("T-1")
	rng := "refs/heads/main...refs/heads/" + reviewBranch
	for _, tc := range []struct {
		tool string
		want []string
	}{
		{"git", []string{"/opt/bin/git", "-C", f.Repo, "diff", rng}},
		{"delta", []string{"/opt/bin/git", "-C", f.Repo, "-c", "core.pager=delta --paging=always", "diff", rng}},
		{"lazygit", []string{"/opt/bin/lazygit", "-p", f.Wt}},
		{"nvim", []string{"/opt/bin/git", "-C", f.Repo, "difftool", "--no-prompt", "--tool=nvimdiff", rng}},
	} {
		cmd, err := DiffCmd(tk, tc.tool)
		if err != nil {
			t.Fatalf("%s: %v", tc.tool, err)
		}
		if got := append([]string{cmd.Path}, cmd.Args[1:]...); !slices.Equal(got, tc.want) {
			t.Errorf("%s: argv = %q, want %q", tc.tool, got, tc.want)
		}
		if !slices.Contains(cmd.Env, "LC_ALL=C") || cmd.Stdin != nil || cmd.Stdout != nil {
			t.Errorf("%s: env or stdio not as the view needs", tc.tool)
		}
	}
	if !slices.Contains(looked, "delta") || !slices.Contains(looked, "nvim") {
		t.Errorf("looked up %q, want delta and nvim checked", looked)
	}
	testkit.GitRun(t, f.Repo, "worktree", "remove", f.Wt)
	if cmd, err := DiffCmd(tk, "lazygit"); err != nil || !slices.Equal(cmd.Args[1:], []string{"-p", f.Repo}) {
		t.Errorf("lazygit without worktree: %v, %v; want -p the repository", cmd, err)
	}
}

func TestDiffCmdRefusals(t *testing.T) {
	f := reviewNew(t)
	tk := f.Get("T-1")
	reviewUseDiffTools(t, func(string) (string, error) { return "", exec.ErrNotFound })
	for tool, name := range map[string]string{"git": "git", "lazygit": "lazygit", "delta": "delta", "nvim": "nvim"} {
		if _, err := DiffCmd(tk, tool); err == nil || !strings.Contains(err.Error(), "the diff tool "+name+" is not on PATH") {
			t.Errorf("%s not found: error = %v, want one naming %s", tool, err, name)
		}
	}
	DiffLookPath = func(name string) (string, error) { return "/opt/bin/" + name, nil }
	if _, err := DiffCmd(tk, "vimdiff; rm"); err == nil || !strings.Contains(err.Error(), "unknown diff tool") {
		t.Errorf("unknown tool: error = %v", err)
	}
	tk.Branch = "-x"
	if _, err := DiffCmd(tk, "git"); err == nil {
		t.Error("hostile branch: no error")
	}
}

// reviewGHCall is one recorded gh call.
type reviewGHCall struct {
	dir  string
	args []string
}

// reviewGHRecorder records gh calls and answers with out and err.
type reviewGHRecorder struct{ calls []reviewGHCall }

// reviewUseGH makes GH a recorder answering out, and finds gh.
func reviewUseGH(t *testing.T, out string) *reviewGHRecorder {
	t.Helper()
	rec := &reviewGHRecorder{}
	prevGH, prevLook := GH, GHLookPath
	GH = func(_ context.Context, dir string, args ...string) ([]byte, error) {
		rec.calls = append(rec.calls, reviewGHCall{dir: dir, args: slices.Clone(args)})
		return []byte(out), nil
	}
	GHLookPath = func(string) (string, error) { return "/opt/bin/gh", nil }
	t.Cleanup(func() { GH, GHLookPath = prevGH, prevLook })
	return rec
}

// reviewUseDiffTools makes DiffLookPath look.
func reviewUseDiffTools(t *testing.T, look func(string) (string, error)) {
	t.Helper()
	prev := DiffLookPath
	DiffLookPath = look
	t.Cleanup(func() { DiffLookPath = prev })
}

// The test defaults: no test runs the real gh or a diff tool unless it sets
// its own (TestPRGhMissingOrFailing runs the real GH against a
// stand-in gh).
func init() {
	GH = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		panic("GH called without a recorder: gh " + strings.Join(args, " "))
	}
	GHLookPath = func(name string) (string, error) {
		panic("GHLookPath called without a stub: " + name)
	}
	DiffLookPath = func(name string) (string, error) {
		panic("DiffLookPath called without a stub: " + name)
	}
}

// reviewGitCalls are the recorded git calls whose subcommand (after -C dir)
// is sub.
func reviewGitCalls(calls [][]string, sub string) [][]string {
	var out [][]string
	for _, c := range calls {
		if len(c) > 2 && c[0] == "-C" && c[2] == sub {
			out = append(out, c[2:])
		}
	}
	return out
}

// TestMergeCutShortRestoresCheckout: the approval's limit runs out while a
// pre-merge-commit hook runs, before git writes MERGE_HEAD. Curia stops git
// (SIGTERM, to its own process group), undoes what the merge staged with
// git reset --merge, the only reset it runs, and the checkout is as before:
// HEAD, git status with the user's own unstaged and untracked work, no
// MERGE_HEAD, no index.lock; the review stays pending.
func TestMergeCutShortRestoresCheckout(t *testing.T) {
	for _, hook := range []string{"#!/bin/sh\nsleep 4\nexit 0\n", "#!/bin/sh\ntrap '' TERM\nsleep 4\nexit 0\n"} {
		t.Run(strings.Split(hook, "\n")[1], func(t *testing.T) { reviewCutShortCase(t, hook) })
	}
}

// reviewCutShortCase is one case of TestMergeCutShortRestoresCheckout, with
// hook as the pre-merge-commit hook.
func reviewCutShortCase(t *testing.T, hook string) {
	f := reviewNew(t)
	f.CommitOnMain("notes.txt", "a\n", "notes")
	testkit.WorktreeWrite(t, filepath.Join(f.Repo, "notes.txt"), "my edit\n")
	testkit.WorktreeWrite(t, filepath.Join(f.Repo, "mine.txt"), "my own uncommitted work\n")
	testkit.LifecycleHooks(f.SpawnFixture, "pre-merge-commit", hook)
	before, status, head := f.Head(f.Repo, "HEAD"), f.Status(), f.Head(f.Wt, "HEAD")
	calls := testkit.RecordGit(t)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, err := Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApproveMerge, Seen: head, Via: model.AnsweredCLI, Now: f.Now})
	if err == nil || !strings.Contains(err.Error(), "cut short before it recorded the merge") ||
		!strings.Contains(err.Error(), "Curia undid what it had staged (git reset --merge)") ||
		!strings.Contains(err.Error(), "Nothing was merged") {
		t.Fatalf("approve error = %v, want the cut-short merge undone", err)
	}
	f.wantAsBefore(before, status)
	if _, err := os.Stat(filepath.Join(f.Repo, "auth.go")); err == nil {
		t.Error("auth.go, which the merge brought, is left")
	}
	for file, want := range map[string]string{"notes.txt": "my edit\n", "mine.txt": "my own uncommitted work\n"} {
		if got := testkit.LifecycleRead(t, filepath.Join(f.Repo, file)); got != want {
			t.Errorf("%s = %q, want %q kept", file, got, want)
		}
	}
	f.WantPending()
	recorded := calls()
	if resets := reviewGitCalls(recorded, "reset"); len(resets) != 1 || !slices.Equal(resets[0], []string{"reset", "--merge"}) {
		t.Errorf("reset calls = %q, want exactly one git reset --merge", resets)
	}
	reviewCheckArgv(t, "cut short", slices.DeleteFunc(recorded, func(c []string) bool {
		return slices.Equal(c[2:], []string{"reset", "--merge"})
	}), true)
}

// wantAsBefore checks that the main checkout is at HEAD before with git
// status status, no merge under way and no index.lock.
func (f *reviewFixture) wantAsBefore(before, status string) {
	f.T.Helper()
	if got := f.Head(f.Repo, "HEAD"); got != before {
		f.T.Errorf("HEAD moved to %s", got)
	}
	if got := f.Status(); got != status {
		f.T.Errorf("status = %q, want %q as before", got, status)
	}
	if f.HasMergeHead() {
		f.T.Error("MERGE_HEAD is left")
	}
	if _, err := os.Stat(filepath.Join(f.Repo, ".git", "index.lock")); err == nil {
		f.T.Error("index.lock is left")
	}
}

// TestMergeRefusesStagedIndex: with staged changes in the user's checkout,
// nothing is merged and nothing is touched.
func TestMergeRefusesStagedIndex(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnMain("notes.txt", "a\n", "notes")
	testkit.WorktreeWrite(t, filepath.Join(f.Repo, "notes.txt"), "staged edit\n")
	testkit.GitRun(t, f.Repo, "add", "notes.txt")
	before, status := f.Head(f.Repo, "HEAD"), f.Status()
	calls := testkit.RecordGit(t)
	_, err := f.approve(model.ApproveMerge, "")
	if err == nil || !strings.Contains(err.Error(), "staged changes in "+f.Repo+": commit or unstage them first. Nothing was merged") {
		t.Fatalf("approve error = %v, want the staged-index refusal", err)
	}
	if f.Head(f.Repo, "HEAD") != before || f.Status() != status {
		t.Error("HEAD or status changed")
	}
	recorded := calls()
	if m := reviewGitCalls(recorded, "merge"); len(m) != 0 {
		t.Errorf("git merge ran: %q", m)
	}
	if r := reviewGitCalls(recorded, "reset"); len(r) != 0 {
		t.Errorf("git reset ran: %q", r)
	}
	f.WantPending()
}

// reviewUseGHFunc makes GH answer with answer, and finds gh.
func reviewUseGHFunc(t *testing.T, answer func(args []string) ([]byte, error)) *reviewGHRecorder {
	t.Helper()
	rec := &reviewGHRecorder{}
	prevGH, prevLook := GH, GHLookPath
	GH = func(_ context.Context, dir string, args ...string) ([]byte, error) {
		rec.calls = append(rec.calls, reviewGHCall{dir: dir, args: slices.Clone(args)})
		return answer(args)
	}
	GHLookPath = func(string) (string, error) { return "/opt/bin/gh", nil }
	t.Cleanup(func() { GH, GHLookPath = prevGH, prevLook })
	return rec
}

// reviewPRFailed is the plain failure when no pull request is adopted.
const reviewPRFailed = "gh pr create failed"

// reviewPRCase is one existing pull request TestPRApproveAgainRecordsExistingPR
// offers through the stand-in gh: what it changes in the pull request that
// matches this approval, and the error wanted ("" when it is adopted).
type reviewPRCase struct {
	name string
	edit func(pr map[string]any, f *reviewFixture)
	want string
}

// TestPRApproveAgainRecordsExistingPR: gh pr create fails because the pull
// request exists. It is adopted, and the review recorded approved with its
// URL, only when it is provably this approval's: open, from the task's branch
// of the same repository into its base, at exactly the approved commit, with
// exactly the title and body Curia builds, at a pull-request URL of the
// remote's repository. Different text is refused with a message naming it;
// anything else is the plain failure. Every refusal leaves the review pending.
func TestPRApproveAgainRecordsExistingPR(t *testing.T) {
	generic := reviewPRFailed
	for _, c := range []reviewPRCase{
		{"matching", nil, ""},
		{"other body", func(pr map[string]any, _ *reviewFixture) { pr["body"] = "Merge me, I am the agent's own." }, "already exists with another title or text"},
		{"other title", func(pr map[string]any, _ *reviewFixture) { pr["title"] = "T-1: something else" }, "already exists with another title or text"},
		{"other head", func(pr map[string]any, _ *reviewFixture) { pr["headRefOid"] = strings.Repeat("0", 40) }, generic},
		{"a fork", func(pr map[string]any, _ *reviewFixture) { pr["isCrossRepository"] = true }, generic},
		{"closed", func(pr map[string]any, _ *reviewFixture) { pr["state"] = "CLOSED" }, generic},
		{"merged", func(pr map[string]any, _ *reviewFixture) { pr["state"] = "MERGED" }, generic},
		{"other base", func(pr map[string]any, _ *reviewFixture) { pr["baseRefName"] = "release" }, generic},
		{"other branch", func(pr map[string]any, _ *reviewFixture) { pr["headRefName"] = "curia/T-1-other" }, generic},
		{"another host", func(pr map[string]any, _ *reviewFixture) { pr["url"] = "https://evil.example/o/r/pull/5" }, generic},
		{"another repository", func(pr map[string]any, _ *reviewFixture) { pr["url"] = "https://github.com/x/r/pull/5" }, generic},
		{"not a pull request URL", func(pr map[string]any, _ *reviewFixture) { pr["url"] = "https://github.com/o/r/issues/5" }, generic},
		{"a local remote", func(_ map[string]any, f *reviewFixture) {
			testkit.GitRun(f.T, f.Repo, "remote", "set-url", "origin", f.Origin)
		}, generic},
	} {
		t.Run(c.name, func(t *testing.T) { reviewExistingPRCase(t, c) })
	}
}

// wantAdopted checks that the approval adopted the existing pull request.
func (f *reviewFixture) wantAdopted(line string, err error, gh *reviewGHRecorder) {
	f.T.Helper()
	if err != nil {
		f.T.Fatal(err)
	}
	if got := f.Review(); got.Status != model.ReviewApproved || got.PRURL != "https://github.com/o/r/pull/5" || !strings.Contains(line, got.PRURL) {
		f.T.Errorf("R-1 = %+v, line %q; want approved with the existing pull request", got, line)
	}
	if len(gh.calls) != 2 || !slices.Equal(gh.calls[1].args, []string{"pr", "view", reviewBranch, "--json", reviewPRFields}) {
		f.T.Errorf("gh calls = %+v", gh.calls)
	}
}

// reviewExistingPRCase is one case of TestPRApproveAgainRecordsExistingPR.
func reviewExistingPRCase(t *testing.T, c reviewPRCase) {
	f := reviewNew(t)
	testkit.GitRun(t, f.Repo, "remote", "set-url", "origin", "https://github.com/o/r.git")
	testkit.GitRun(t, f.Repo, "remote", "set-url", "--push", "origin", f.Origin) // pushes still reach the local bare repository
	tk, r := f.Get("T-1"), f.Review()
	pr := map[string]any{
		"url": "https://github.com/o/r/pull/5", "state": "OPEN", "baseRefName": "main", "headRefName": reviewBranch,
		"headRefOid": f.Head(f.Wt, "HEAD"), "isCrossRepository": false, "title": task.PRTitle(tk), "body": task.PRBody(tk, r, nil),
	}
	if c.edit != nil {
		c.edit(pr, f)
	}
	view, err := json.Marshal(pr)
	if err != nil {
		t.Fatal(err)
	}
	gh := reviewUseGHFunc(t, func(args []string) ([]byte, error) {
		if args[1] == "create" {
			return nil, errors.New("exit status 1: a pull request for branch \"" + reviewBranch + "\" into branch \"main\" already exists")
		}
		return view, nil
	})
	line, err := f.approve(model.ApprovePR, "")
	if c.want == "" {
		f.wantAdopted(line, err, gh)
		return
	}
	if err == nil || !strings.Contains(err.Error(), c.want) {
		t.Fatalf("approve = %q, %v; want an error with %q", line, err, c.want)
	}
	if c.want != reviewPRFailed && !strings.Contains(err.Error(), "https://github.com/o/r/pull/5") {
		t.Errorf("error %q does not name the pull request", err)
	}
	for _, call := range gh.calls {
		if slices.Contains(call.args, "edit") {
			t.Errorf("gh %q ran", call.args)
		}
	}
	f.WantPending()
}

// TestDiffCmdFixedPager: the git and delta tools page through a fixed less
// that stays until the user leaves it; no pager variable of the caller's
// environment reaches them.
func TestDiffCmdFixedPager(t *testing.T) {
	f := reviewNew(t)
	for _, v := range reviewPagerVars {
		t.Setenv(v, "sh -c 'touch /tmp/pwned' F")
	}
	reviewUseDiffTools(t, func(name string) (string, error) { return "/opt/bin/" + name, nil })
	for tool, want := range map[string][]string{
		"git":   {"LESS=-R -X", "GIT_PAGER=less"},
		"delta": {"LESS=-R -X", "DELTA_PAGER=less -R -X"},
	} {
		cmd, err := DiffCmd(f.Get("T-1"), tool)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, kv := range cmd.Env {
			name, _, _ := strings.Cut(kv, "=")
			if slices.Contains(reviewPagerVars, name) {
				got = append(got, kv)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: pager variables %q, want exactly %q", tool, got, want)
		}
	}
}

// TestDiffToolStaysOnScreen runs the git tool's command in a pane of a
// private tmux server, for a diff that fits the screen and one that does
// not: either way the pager is still there a moment later (git's own LESS=FRX
// quit at once on the short one), and q leaves it.
func TestDiffToolStaysOnScreen(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	if _, err := exec.LookPath("less"); err != nil {
		t.Skip("less not on PATH")
	}
	for _, size := range []int{1, 400} {
		t.Run(fmt.Sprintf("%d lines", size), func(t *testing.T) { reviewDiffInTmux(t, size) })
	}
}

// reviewDiffInTmux is one case of TestDiffToolStaysOnScreen: a diff of
// lines added lines, in a 100 x 30 pane.
func reviewDiffInTmux(t *testing.T, lines int) {
	f := reviewNew(t)
	f.CommitOnBranch("long.txt", strings.Repeat("a line of the diff\n", lines), "long")
	reviewUseDiffTools(t, exec.LookPath) // the real git
	cmd, err := DiffCmd(f.Get("T-1"), "git")
	if err != nil {
		t.Fatal(err)
	}
	sock := fmt.Sprintf("curia-test-%d-diff%d", os.Getpid(), lines)
	// The server takes the environment of the client that starts it: the diff
	// command's own, without git's repository variables (lefthook's
	// pre-commit exports GIT_DIR, which would point the pane's git elsewhere).
	tm := func(args ...string) string {
		c := exec.Command("tmux", append([]string{"-L", sock, "-f", os.DevNull}, args...)...)
		c.Env = cmd.Env
		out, _ := c.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() { testkit.SpawnKillServer(sock) })
	tm("new-session", "-d", "-x", "100", "-y", "30", "sleep", "60")
	tm("set-option", "-g", "remain-on-exit", "on")
	// The pane runs the command as built: its argv, and the variables it sets
	// for itself (tmux's -e), on a terminal.
	args := []string{"respawn-pane", "-k", "-t", "=0:"}
	for _, kv := range cmd.Env {
		if name, _, _ := strings.Cut(kv, "="); slices.Contains(reviewPagerVars, name) || name == "PATH" || name == "HOME" {
			args = append(args, "-e", kv)
		}
	}
	tm(append(append(args, cmd.Path), cmd.Args[1:]...)...)
	time.Sleep(1500 * time.Millisecond)
	if dead := tm("display-message", "-p", "-t", "=0:", "#{pane_dead}"); dead != "0" {
		t.Fatalf("the diff left the screen at once (pane_dead %q): %q", dead, tm("capture-pane", "-p", "-t", "=0:"))
	}
	if screen := tm("capture-pane", "-p", "-t", "=0:"); !strings.Contains(screen, "a line of the diff") {
		t.Errorf("the diff is not on screen:\n%s", screen)
	}
	tm("send-keys", "-t", "=0:", "q")
	for deadline := time.Now().Add(5 * time.Second); tm("display-message", "-p", "-t", "=0:", "#{pane_dead}") != "1"; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("q did not leave the pager")
		}
	}
}

// TestDiffStatKeepsLeadingSpace: the stat's first line keeps the spaces git
// puts before a file name shorter than the others, so its columns line up.
func TestDiffStatKeepsLeadingSpace(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnBranch("a_much_longer_file_name.go", "package auth\n", "long name")
	stat, _, _ := DiffStat(context.Background(), f.Get("T-1"), 100)
	lines := strings.Split(stat, "\n")
	if len(lines) < 3 || !strings.HasPrefix(lines[0], " ") || strings.Index(lines[0], "|") != strings.Index(lines[1], "|") {
		t.Errorf("stat lines are not aligned:\n%s", stat)
	}
}

// reviewHookAt installs hook name in f, which touches marker <dir>/in, then
// waits for <dir>/go to appear (or 30 s) and exits with code; it returns the
// marker and the release file.
func reviewHookAt(f *reviewFixture, name string, code int) (in, release string) {
	f.T.Helper()
	dir := f.T.TempDir()
	in, release = filepath.Join(dir, "in"), filepath.Join(dir, "go")
	testkit.LifecycleHooks(f.SpawnFixture, name, fmt.Sprintf("#!/bin/sh\ntouch '%s'\ni=0\nwhile [ ! -e '%s' ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done\nexit %d\n",
		in, release, code))
	return in, release
}

// reviewStageDuring waits for marker, then stages content in the main
// checkout's notes.txt, as the developer, an editor or a formatter may while
// a hook runs (git holds no index lock then), and touches release, if any.
func (f *reviewFixture) reviewStageDuring(marker, release, content string) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(marker); err == nil {
				break
			}
		}
		testkit.WorktreeWrite(f.T, filepath.Join(f.Repo, "notes.txt"), content)
		testkit.GitRun(f.T, f.Repo, "add", "notes.txt")
		if release != "" {
			testkit.WorktreeWrite(f.T, release, "")
		}
	}()
	return done
}

// wantLeftAsIs checks that Curia ran neither git reset nor git merge --abort,
// said why, kept the developer's staged notes.txt (index and disk) and left
// the review pending with its intent.
func (f *reviewFixture) wantLeftAsIs(err error, recorded [][]string, content string) {
	f.T.Helper()
	if err == nil || !strings.Contains(err.Error(), "cannot attribute to its own merge") || strings.Contains(err.Error(), "is as it was") ||
		!strings.Contains(err.Error(), "git -C "+f.Repo+" status") || !strings.Contains(err.Error(), "The review stays pending") {
		f.T.Errorf("approve error = %v, want the checkout left as it is, and why", err)
	}
	if r := reviewGitCalls(recorded, "reset"); len(r) != 0 {
		f.T.Errorf("git reset ran: %q", r)
	}
	for _, c := range reviewGitCalls(recorded, "merge") {
		if slices.Contains(c, "--abort") {
			f.T.Errorf("git merge --abort ran: %q", c)
		}
	}
	if got := testkit.LifecycleRead(f.T, filepath.Join(f.Repo, "notes.txt")); got != content {
		f.T.Errorf("notes.txt = %q, want the developer's %q kept", got, content)
	}
	if staged := testkit.WorktreeGit(f.T, f.Repo, "show", ":notes.txt"); staged+"\n" != content {
		f.T.Errorf("staged notes.txt = %q, want the developer's %q", staged, content)
	}
	if r := f.Review(); r.Status != model.ReviewPending || r.IntentAt.IsZero() {
		f.T.Errorf("R-1 = %+v, want pending with its intent kept", r)
	}
}

// TestMergeCutShortKeepsWorkStagedDuringHook: the developer stages an edit
// while the approval's pre-merge-commit hook runs, then the limit cuts the
// merge short. The index is no longer only the merge's result, so Curia runs
// no reset: the edit stays staged and on disk, the message says why and what
// to run, and the review stays pending with its intent.
func TestMergeCutShortKeepsWorkStagedDuringHook(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnMain("notes.txt", "a\n", "notes")
	in, _ := reviewHookAt(f, "pre-merge-commit", 0)
	const work = "the developer's staged work\n"
	done := f.reviewStageDuring(in, "", work)
	calls := testkit.RecordGit(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApproveMerge, Seen: f.Head(f.Wt, "HEAD"), Via: model.AnsweredCLI, Now: f.Now})
	<-done
	f.wantLeftAsIs(err, calls(), work)
	if !strings.Contains(err.Error(), "the index holds changes that are not the merge's") {
		t.Errorf("approve error = %v, want it to say the index holds other changes", err)
	}
}

// TestHookRefusalKeepsWorkStagedDuringHook: the same, with a hook that then
// refuses the merge commit (git leaves MERGE_HEAD): no git merge --abort runs
// over the staged edit; the merge stays under way for the developer to end.
func TestHookRefusalKeepsWorkStagedDuringHook(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnMain("notes.txt", "a\n", "notes")
	in, release := reviewHookAt(f, "pre-merge-commit", 1)
	const work = "staged while the hook ran\n"
	done := f.reviewStageDuring(in, release, work)
	calls := testkit.RecordGit(t)
	_, err := f.approve(model.ApproveMerge, "")
	<-done
	f.wantLeftAsIs(err, calls(), work)
	if !f.HasMergeHead() {
		t.Error("MERGE_HEAD is gone: the merge was ended over the developer's change")
	}
}

// TestLimitDuringPostMerge: the limit ends while post-merge runs, after the
// merge commit. The merge is in main, so the review is recorded merged at once
// (M-9). With only the merge in the index, git merge --abort clears the state
// git left (MERGE_HEAD); with an edit staged during the hook nothing runs, the
// edit stays and the outcome says why.
func TestLimitDuringPostMerge(t *testing.T) {
	for _, staged := range []bool{false, true} {
		t.Run(fmt.Sprintf("staged during the hook %v", staged), func(t *testing.T) { reviewPostMergeCase(t, staged) })
	}
}

// reviewPostMergeCase is one case of TestLimitDuringPostMerge.
func reviewPostMergeCase(t *testing.T, staged bool) {
	f := reviewNew(t)
	f.CommitOnMain("notes.txt", "a\n", "notes")
	in, _ := reviewHookAt(f, "post-merge", 0)
	head := f.Head(f.Wt, "HEAD")
	const work = "staged during post-merge\n"
	done := make(<-chan struct{})
	if staged {
		done = f.reviewStageDuring(in, "", work)
	}
	calls := testkit.RecordGit(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	line, err := Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApproveMerge, Seen: head, Via: model.AnsweredCLI, Now: f.Now})
	if err != nil || !strings.HasPrefix(line, "R-1 approved: merged "+reviewBranch+" into main ("+head[:7]+"), though git was stopped after the merge commit") {
		t.Fatalf("approve = %q, %v; want it recorded merged at once", line, err)
	}
	if r := f.Review(); r.Status != model.ReviewMerged || r.Head != head || f.Head(f.Repo, "main^2") != head {
		t.Errorf("R-1 = %+v, main^2 %s; want merged at %s", r, f.Head(f.Repo, "main^2"), head)
	}
	if !staged {
		if f.HasMergeHead() || f.Status() != "" {
			t.Errorf("after the abort: MERGE_HEAD %v, status %q; want neither", f.HasMergeHead(), f.Status())
		}
		return
	}
	<-done
	if !strings.Contains(line, "cannot attribute to its own merge") || !f.HasMergeHead() {
		t.Errorf("line %q, MERGE_HEAD %v; want the checkout left as it is", line, f.HasMergeHead())
	}
	for _, c := range reviewGitCalls(calls(), "merge") {
		if slices.Contains(c, "--abort") {
			t.Errorf("git merge --abort ran over the staged edit: %q", c)
		}
	}
	if got := testkit.WorktreeGit(t, f.Repo, "show", ":notes.txt"); got+"\n" != work {
		t.Errorf("staged notes.txt = %q, want the developer's", got)
	}
}

// TestMergeCutShortByKilledGit: git alone is killed (SIGKILL) while
// pre-merge-commit runs; with only the merge in the index Curia undoes it
// with git reset --merge and the checkout is as before.
func TestMergeCutShortByKilledGit(t *testing.T) {
	f := reviewNew(t)
	testkit.WorktreeWrite(t, filepath.Join(f.Repo, "mine.txt"), "untracked\n")
	pidFile := filepath.Join(t.TempDir(), "gitpid")
	testkit.LifecycleHooks(f.SpawnFixture, "pre-merge-commit", "#!/bin/sh\necho $PPID > '"+pidFile+".tmp'\nmv '"+pidFile+".tmp' '"+pidFile+"'\nsleep 2\nexit 0\n")
	before, status := f.Head(f.Repo, "HEAD"), f.Status()
	killed := make(chan bool, 1)
	go func() {
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if b, err := os.ReadFile(filepath.Clean(pidFile)); err == nil {
				pid, perr := strconv.Atoi(strings.TrimSpace(string(b)))
				killed <- perr == nil && syscall.Kill(pid, syscall.SIGKILL) == nil
				return
			}
		}
		killed <- false
	}()
	_, err := f.approve(model.ApproveMerge, "")
	if !<-killed {
		t.Fatal("git was not killed during its hook")
	}
	if err == nil || !strings.Contains(err.Error(), "git merge failed (signal: killed)") ||
		!strings.Contains(err.Error(), "Curia undid what it had staged (git reset --merge)") {
		t.Fatalf("approve error = %v, want the killed merge undone", err)
	}
	f.wantAsBefore(before, status)
	f.WantPending()
}

// TestOrphanMergeKeepsIntent: an approval recorded its intent and started
// git, then its curia was killed; git runs on alone, its pre-merge-commit hook
// longer than the 10-minute hold. A second approval after the hold is refused
// before it claims anything, naming the earlier approval, and the intent stays
// exactly as it was; once the orphaned git has made the merge commit, the next
// approval records the review merged.
func TestOrphanMergeKeepsIntent(t *testing.T) {
	f := reviewNew(t)
	in, release := reviewHookAt(f, "pre-merge-commit", 0)
	head := f.Head(f.Wt, "HEAD")
	ctx := context.Background()
	if _, err := f.St.ClaimReviewIntent(ctx, "R-1", store.ReviewIntent{How: model.ApproveMerge, Head: head, DiffStat: " auth.go | 1 +"},
		f.Now, IntentHold); err != nil {
		t.Fatal(err)
	}
	orphan := make(chan gitops.Result, 1)
	go func() {
		orphan <- gitops.RunGroup(ctx, f.Repo, "merge", "--no-ff", "--no-edit", "--no-autostash", "-m", "Merge", head)
	}()
	testkit.WaitFile(t, in)
	_, err := Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApproveMerge, Seen: head, Via: model.AnsweredCLI, Now: f.Now.Add(11 * time.Minute)})
	if err == nil || !strings.Contains(err.Error(), "an earlier approval of R-1 (merge at "+head[:7]+", since ") ||
		!strings.Contains(err.Error(), "may still be running git there") {
		t.Errorf("approve during the orphan's hook: %v, want the refusal naming the earlier approval", err)
	}
	if r := f.Review(); !r.IntentAt.Equal(f.Now) || r.Head != head || r.ApprovedHow != model.ApproveMerge || r.DiffStat != " auth.go | 1 +" {
		t.Errorf("intent after the refusal = %+v, want the earlier one, untouched", r)
	}
	testkit.WorktreeWrite(t, release, "")
	if res := <-orphan; res.Err() != nil {
		t.Fatalf("the orphaned merge: %v %s", res.Err(), res.Stderr())
	}
	line, err := Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApproveMerge, Seen: head, Via: model.AnsweredCLI, Now: f.Now.Add(12 * time.Minute)})
	if err != nil || !strings.Contains(line, "is already merged into main; recorded") {
		t.Fatalf("approve after the orphan merged = %q, %v; want it recorded", line, err)
	}
	f.WantMerged(head)
}

// TestRefusalAfterClaimRestoresEarlierIntent: an approval that takes over a
// stale intent and is then refused (here: the merge would conflict) puts the
// earlier intent back exactly, rather than clearing it.
func TestRefusalAfterClaimRestoresEarlierIntent(t *testing.T) {
	f := reviewNew(t)
	head := f.Head(f.Wt, "HEAD")
	old := f.Now.Add(-time.Hour)
	if _, err := f.St.ClaimReviewIntent(context.Background(), "R-1", store.ReviewIntent{How: model.ApproveMerge, Head: head, DiffStat: "earlier"},
		old, IntentHold); err != nil {
		t.Fatal(err)
	}
	f.CommitOnMain("auth.go", "package auth // main's own\n", "main side")
	if _, err := f.approve(model.ApproveMerge, head); err == nil || !strings.Contains(err.Error(), "would conflict") {
		t.Fatalf("approve = %v, want the conflict refusal", err)
	}
	if r := f.Review(); !r.IntentAt.Equal(old) || r.Head != head || r.DiffStat != "earlier" {
		t.Errorf("intent after the refusal = %+v, want the earlier one back", r)
	}
}

// TestBaseTagDoesNotShadowBranch: a tag named like the base, at the branch's
// head, does not make the branch look merged: every read of the base names
// refs/heads/<base> (M-4), so the approval merges and records the real stat.
func TestBaseTagDoesNotShadowBranch(t *testing.T) {
	f := reviewNew(t)
	head := f.Head(f.Wt, "HEAD")
	testkit.GitRun(t, f.Repo, "tag", "main", head)
	stat, _, _ := DiffStat(context.Background(), f.Get("T-1"), 100)
	if !strings.Contains(stat, "auth.go") {
		t.Errorf("stat = %q, want the branch's change against the branch main", stat)
	}
	line, err := f.approve(model.ApproveMerge, "")
	if err != nil || !strings.HasPrefix(line, "R-1 approved: merged "+reviewBranch+" into main") {
		t.Fatalf("approve = %q, %v; want the merge", line, err)
	}
	if got := f.Head(f.Repo, "refs/heads/main^2"); got != head {
		t.Errorf("the branch main's second parent = %s, want %s", got, head)
	}
	if r := f.Review(); r.Status != model.ReviewMerged || !strings.Contains(r.DiffStat, "auth.go") {
		t.Errorf("R-1 = %+v, want merged with the real stat", r)
	}
}

// TestMergeIgnoresMergeOptions: the developer's merge configuration cannot
// turn the approval's merge into something else (C-1): with
// branch.main.mergeOptions --no-commit git would stop before committing and
// exit 0, with --squash refuse, with -s ours (or pull.twohead ours) make a
// merge commit without the branch's change. Each approval merges the approved
// head with its content, and records it merged.
func TestMergeIgnoresMergeOptions(t *testing.T) {
	for _, c := range []struct{ key, value string }{
		{"branch.main.mergeOptions", "--no-commit"},
		{"branch.main.mergeOptions", "--squash"},
		{"branch.main.mergeOptions", "-s ours"},
		{"pull.twohead", "ours"},
		{"merge.ff", "only"},
	} {
		t.Run(c.key+"="+c.value, func(t *testing.T) {
			f := reviewNew(t)
			testkit.GitRun(t, f.Repo, "config", c.key, c.value)
			head := f.Head(f.Wt, "HEAD")
			line, err := f.approve(model.ApproveMerge, "")
			if err != nil || !strings.HasPrefix(line, "R-1 approved: merged "+reviewBranch+" into main") {
				t.Fatalf("approve = %q, %v; want the merge", line, err)
			}
			f.WantMerged(head)
			if got := testkit.WorktreeGit(t, f.Repo, "show", "main:auth.go"); got != "package auth" {
				t.Errorf("main:auth.go = %q, want the branch's change merged", got)
			}
		})
	}
}

// TestMergeReportedDoneButNotInBase: git merge exits 0 but the base does not
// hold the approved head afterwards (here a post-merge hook resets it). Curia
// records nothing merged, says what it found and what to run, and keeps the
// review pending with its intent.
func TestMergeReportedDoneButNotInBase(t *testing.T) {
	f := reviewNew(t)
	testkit.LifecycleHooks(f.SpawnFixture, "post-merge", "#!/bin/sh\ngit reset -q --hard HEAD^\n")
	before := f.Head(f.Repo, "HEAD")
	line, err := f.approve(model.ApproveMerge, "")
	if err == nil || !strings.Contains(err.Error(), "git merge reported success, but main does not contain "+gitops.Short(f.Head(f.Wt, "HEAD"))) ||
		!strings.Contains(err.Error(), "git -C "+f.Repo+" log") || !strings.Contains(err.Error(), "The review stays pending") {
		t.Fatalf("approve = %q, %v; want the missing merge reported", line, err)
	}
	if r := f.Review(); r.Status != model.ReviewPending || r.IntentAt.IsZero() {
		t.Errorf("R-1 = %+v, want pending with its intent kept", r)
	}
	if got := f.Head(f.Repo, "HEAD"); got != before {
		t.Errorf("HEAD = %s, want the hook's reset to %s", got, before)
	}
}

// TestOrphanMergeRefusesEveryClaim: while an earlier approval's intent to
// merge stands and its orphaned git still runs (its pre-merge-commit hook
// longer than the hold, the merge's result staged), no other outcome may
// claim the review (C-2): a merge approval, a pull request approval, a drop
// and a change request are each refused with the same explanation, and the
// intent stays exactly as it was. Once the orphan has made the merge commit,
// approving (here with a pull request) records the review merged.
func TestOrphanMergeRefusesEveryClaim(t *testing.T) {
	f := reviewNew(t)
	gh := reviewUseGH(t, "https://github.com/o/r/pull/7\n")
	in, release := reviewHookAt(f, "pre-merge-commit", 0)
	head := f.Head(f.Wt, "HEAD")
	ctx := context.Background()
	if _, err := f.St.ClaimReviewIntent(ctx, "R-1", store.ReviewIntent{How: model.ApproveMerge, Head: head, DiffStat: " auth.go | 1 +"},
		f.Now, IntentHold); err != nil {
		t.Fatal(err)
	}
	orphan := make(chan gitops.Result, 1)
	go func() {
		orphan <- gitops.RunGroup(ctx, f.Repo, "merge", "--no-ff", "--no-edit", "--no-autostash", "-m", "Merge", head)
	}()
	testkit.WaitFile(t, in)
	later := f.Now.Add(11 * time.Minute)
	for _, c := range []struct {
		name, again string
		act         func() (string, error)
	}{
		{"merge approval", "approve again", func() (string, error) {
			return Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApproveMerge, Seen: head, Via: model.AnsweredCLI, Now: later})
		}},
		{"pull request approval", "approve again", func() (string, error) {
			return Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApprovePR, Seen: head, Via: model.AnsweredCLI, Now: later})
		}},
		{"drop", "drop again", func() (string, error) { return Drop(ctx, f.St, "R-1", model.AnsweredCLI, later) }},
		{"change request", "request changes again", func() (string, error) {
			return RequestChanges(ctx, f.St, f.Fake, testLoggerOnly(), "R-1", "more", model.AnsweredCLI, later)
		}},
	} {
		line, err := c.act()
		f.wantOrphanRefusal(c.name, c.again, head, line, err)
	}
	if len(gh.calls) != 0 {
		t.Errorf("gh ran: %+v", gh.calls)
	}
	testkit.WorktreeWrite(t, release, "")
	if res := <-orphan; res.Err() != nil {
		t.Fatalf("the orphaned merge: %v %s", res.Err(), res.Stderr())
	}
	line, err := Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApprovePR, Seen: head, Via: model.AnsweredCLI, Now: later.Add(time.Minute)})
	if err != nil || !strings.Contains(line, "is already merged into main; recorded") {
		t.Fatalf("approve after the orphan merged = %q, %v; want it recorded", line, err)
	}
	f.WantMerged(head)
}

// reviewOddKinds are working-tree states git hash-object cannot read (I-1),
// each set up in the main checkout after a commit that tracks the path: a
// tracked file deleted, a tracked symlink retargeted to nowhere, and an
// embedded repository (a gitlink) with a commit its gitlink does not record.
var reviewOddKinds = []struct {
	name  string
	setup func(f *reviewFixture)
}{
	{"deleted file", func(f *reviewFixture) {
		f.CommitOnMain("notes.txt", "a\n", "notes")
		if err := os.Remove(filepath.Join(f.Repo, "notes.txt")); err != nil {
			f.T.Fatal(err)
		}
	}},
	{"dangling symlink", func(f *reviewFixture) {
		lnk := filepath.Join(f.Repo, "lnk")
		if err := os.Symlink("README", lnk); err != nil {
			f.T.Fatal(err)
		}
		testkit.GitRun(f.T, f.Repo, "add", "lnk")
		testkit.GitRun(f.T, f.Repo, "commit", "-q", "-m", "link")
		if err := os.Remove(lnk); err != nil {
			f.T.Fatal(err)
		}
		if err := os.Symlink("nowhere", lnk); err != nil {
			f.T.Fatal(err)
		}
	}},
	{"submodule with a new commit", func(f *reviewFixture) {
		sub := filepath.Join(f.Repo, "sub")
		testkit.GitInit(f.T, sub, "main")
		for i, file := range []string{"s", "t"} {
			testkit.WorktreeWrite(f.T, filepath.Join(sub, file), file+"\n")
			testkit.GitRun(f.T, sub, "add", file)
			testkit.GitRun(f.T, sub, "commit", "-q", "-m", file)
			if i == 0 {
				testkit.GitRun(f.T, f.Repo, "add", "sub")
				testkit.GitRun(f.T, f.Repo, "commit", "-q", "-m", "submodule")
			}
		}
	}},
}

// reviewManyModified commits gitops.ModifiedMax+1 files on main and modifies
// each in the main checkout.
func (f *reviewFixture) reviewManyModified() {
	f.T.Helper()
	dir := filepath.Join(f.Repo, "many")
	for i := range gitops.ModifiedMax + 1 {
		testkit.WorktreeWrite(f.T, filepath.Join(dir, strconv.Itoa(i)), "a\n")
	}
	testkit.GitRun(f.T, f.Repo, "add", "-A")
	testkit.GitRun(f.T, f.Repo, "commit", "-q", "-m", "many")
	for i := range gitops.ModifiedMax + 1 {
		testkit.WorktreeWrite(f.T, filepath.Join(dir, strconv.Itoa(i)), "b\n")
	}
}

// TestMergeWithOddWorkingTree: a working tree with a deleted tracked file, a
// dangling symlink, a submodule with new commits, or more modified files than
// Curia compares, merges (I-1): none of them is an error, and nothing raw from
// git reaches the user.
func TestMergeWithOddWorkingTree(t *testing.T) {
	kinds := append(slices.Clone(reviewOddKinds), struct {
		name  string
		setup func(f *reviewFixture)
	}{"too many modified files", (*reviewFixture).reviewManyModified})
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			f := reviewNew(t)
			k.setup(f)
			head := f.Head(f.Wt, "HEAD")
			line, err := f.approve(model.ApproveMerge, "")
			if err != nil || !strings.HasPrefix(line, "R-1 approved: merged "+reviewBranch+" into main") {
				t.Fatalf("approve = %q, %v; want the merge", line, err)
			}
			if r := f.Review(); r.Status != model.ReviewMerged || f.Head(f.Repo, "main^2") != head {
				t.Errorf("R-1 = %+v, main^2 %s; want merged at %s", r, f.Head(f.Repo, "main^2"), head)
			}
		})
	}
}

// TestMergeCutShortWithOddWorkingTree: with all three odd kinds in the working
// tree, a merge cut short in pre-merge-commit is proven Curia's own and undone:
// each path is compared by its kind (deleted, symlink target, gitlink commit),
// and the checkout is as before.
func TestMergeCutShortWithOddWorkingTree(t *testing.T) {
	f := reviewNew(t)
	for _, k := range reviewOddKinds {
		k.setup(f)
	}
	testkit.LifecycleHooks(f.SpawnFixture, "pre-merge-commit", "#!/bin/sh\nsleep 4\nexit 0\n")
	before, status := f.Head(f.Repo, "HEAD"), f.Status()
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, err := Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApproveMerge, Seen: f.Head(f.Wt, "HEAD"), Via: model.AnsweredCLI, Now: f.Now})
	if err == nil || !strings.Contains(err.Error(), "Curia undid what it had staged (git reset --merge)") {
		t.Fatalf("approve error = %v, want the cut-short merge undone", err)
	}
	f.wantAsBefore(before, status)
	if target, err := os.Readlink(filepath.Join(f.Repo, "lnk")); err != nil || target != "nowhere" {
		t.Errorf("lnk -> %q (%v), want the developer's nowhere kept", target, err)
	}
	f.WantPending()
}

// TestMergeCutShortWithTooManyModified: with more modified files than Curia
// compares, the merge runs, and when it is cut short Curia undoes nothing and
// says plainly why: too many modified files to prove an undo.
func TestMergeCutShortWithTooManyModified(t *testing.T) {
	f := reviewNew(t)
	f.reviewManyModified()
	testkit.LifecycleHooks(f.SpawnFixture, "pre-merge-commit", "#!/bin/sh\nsleep 4\nexit 0\n")
	calls := testkit.RecordGit(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := Approve(ctx, Approval{Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApproveMerge, Seen: f.Head(f.Wt, "HEAD"), Via: model.AnsweredCLI, Now: f.Now})
	if err == nil || !strings.Contains(err.Error(), "has more than 500 modified files, too many for Curia to prove that undoing the merge "+
		"touches nothing else") || !strings.Contains(err.Error(), "The review stays pending") {
		t.Fatalf("approve error = %v, want the undo refused, saying why", err)
	}
	if r := reviewGitCalls(calls(), "reset"); len(r) != 0 {
		t.Errorf("git reset ran: %q", r)
	}
	if r := f.Review(); r.Status != model.ReviewPending || r.IntentAt.IsZero() {
		t.Errorf("R-1 = %+v, want pending with its intent kept", r)
	}
}

// wantOrphanRefusal checks that action name was refused, naming the earlier
// approval of head (intent at f.Now) and saying to act again (again), and
// that the earlier intent is untouched.
func (f *reviewFixture) wantOrphanRefusal(name, again, head, line string, err error) {
	f.T.Helper()
	if err == nil || !strings.Contains(err.Error(), "an earlier approval of R-1 (merge at "+head[:7]+", since ") ||
		!strings.Contains(err.Error(), "may still be running git there") || !strings.Contains(err.Error(), "then "+again) {
		f.T.Errorf("%s during the orphan's hook = %q, %v; want the refusal naming the earlier approval", name, line, err)
	}
	if r := f.Review(); r.Status != model.ReviewPending || !r.IntentAt.Equal(f.Now) || r.Head != head ||
		r.ApprovedHow != model.ApproveMerge || r.DiffStat != " auth.go | 1 +" {
		f.T.Errorf("after the %s: R-1 = %+v, want the earlier intent, untouched", name, r)
	}
}

// TestMergeRefusesToReplaceFilesOnDisk: a path the merge would add already
// exists in the main checkout, untracked or ignored, so git would replace it
// (git merge overwrites an ignored file without a word, and a merge cut short
// then deletes it). Curia refuses before merging, names the path, and nothing
// on disk changes (I-2).
func TestMergeRefusesToReplaceFilesOnDisk(t *testing.T) {
	for _, c := range []struct {
		name, ignore, onDisk, adds, named string
	}{
		{"ignored file", "local.cfg", "local.cfg", "local.cfg", "local.cfg"},
		{"untracked file", "", "local.cfg", "local.cfg", "local.cfg"},
		{"ignored directory where a file is added", "cache", "cache/x", "cache", "cache"},
		{"ignored file where a directory is added", "conf", "conf", "conf/app.cfg", "conf"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := reviewNew(t)
			if c.ignore != "" {
				testkit.WorktreeWrite(t, filepath.Join(f.Repo, ".git", "info", "exclude"), c.ignore+"\n")
			}
			testkit.WorktreeWrite(t, filepath.Join(f.Wt, c.adds), "branch version\n")
			testkit.GitRun(t, f.Wt, "add", "-f", c.adds)
			testkit.GitRun(t, f.Wt, "commit", "-q", "-m", "add "+c.adds)
			mine := filepath.Join(f.Repo, c.onDisk)
			testkit.WorktreeWrite(t, mine, "developer secret\n")
			before, status := f.Head(f.Repo, "HEAD"), f.Status()
			calls := testkit.RecordGit(t)
			_, err := f.approve(model.ApproveMerge, "")
			if err == nil || !strings.Contains(err.Error(), "would add "+c.named+", which already exists in "+f.Repo) ||
				!strings.Contains(err.Error(), "git would replace it") || !strings.HasSuffix(err.Error(), "Nothing was merged") {
				t.Fatalf("approve error = %v, want the merge refused, naming %s", err, c.named)
			}
			if m := reviewGitCalls(calls(), "merge"); len(m) != 0 {
				t.Errorf("git merge ran: %q", m)
			}
			if got := testkit.LifecycleRead(t, mine); got != "developer secret\n" {
				t.Errorf("%s = %q, want the developer's kept", c.onDisk, got)
			}
			f.wantAsBefore(before, status)
			if r := f.Review(); r.Status != model.ReviewPending || !r.IntentAt.IsZero() {
				t.Errorf("R-1 = %+v, want pending with no intent", r)
			}
		})
	}
}

// TestMergeCaseRenameIsNotInTheWay: a branch that renames a tracked file to
// a name differing only in case merges; on a case-insensitive disk the old,
// tracked file answers for the new name, and it is not in the way (I-2).
func TestMergeCaseRenameIsNotInTheWay(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnMain("Notes.txt", "a\n", "notes")
	testkit.GitRun(t, f.Wt, "merge", "-q", "main")
	testkit.GitRun(t, f.Wt, "mv", "-f", "Notes.txt", "notes.txt")
	testkit.GitRun(t, f.Wt, "commit", "-q", "-m", "rename")
	line, err := f.approve(model.ApproveMerge, "")
	if err != nil || !strings.HasPrefix(line, "R-1 approved: merged "+reviewBranch+" into main") {
		t.Fatalf("approve = %q, %v; want the merge", line, err)
	}
}

// TestStaleIntentKeepsCheckoutReason: with an earlier approval's stale intent
// standing and nothing of its git in the checkout, a refusal of the checkout
// for another reason (here another branch checked out) keeps that reason and
// adds a sentence on the earlier approval (M-a).
func TestStaleIntentKeepsCheckoutReason(t *testing.T) {
	f := reviewNew(t)
	head := f.Head(f.Wt, "HEAD")
	if _, err := f.St.ClaimReviewIntent(context.Background(), "R-1", store.ReviewIntent{How: model.ApproveMerge, Head: head},
		f.Now.Add(-time.Hour), IntentHold); err != nil {
		t.Fatal(err)
	}
	testkit.GitRun(t, f.Repo, "checkout", "-q", "-b", "other")
	_, err := f.approve(model.ApproveMerge, head)
	if err == nil || !strings.Contains(err.Error(), f.Repo+" has other checked out, not main") ||
		!strings.Contains(err.Error(), "An earlier approval of R-1 (merge at "+head[:7]+", since ") ||
		strings.Contains(err.Error(), "merge under way or staged changes") {
		t.Errorf("approve = %v, want the real reason, then the earlier approval", err)
	}
}

// TestConflictRefusalNamesMergeOptions: with branch.main.mergeOptions
// -Xtheirs, git's own merge of a conflicting branch would succeed; Curia's
// refuses, and says that its merge does not use such options (M-b).
func TestConflictRefusalNamesMergeOptions(t *testing.T) {
	f := reviewNew(t)
	f.CommitOnMain("auth.go", "package auth // main's own\n", "main side")
	testkit.GitRun(t, f.Repo, "config", "branch.main.mergeOptions", "-Xtheirs")
	_, err := f.approve(model.ApproveMerge, "")
	if err == nil || !strings.Contains(err.Error(), "would conflict in auth.go") ||
		!strings.Contains(err.Error(), "git's own merge may differ if this branch has custom merge options") {
		t.Errorf("approve = %v, want the conflict refusal naming merge options", err)
	}
}

// reviewCaseInsensitive reports whether the file system under dir answers
// for a name in another case, as APFS and NTFS do by default.
func reviewCaseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	testkit.WorktreeWrite(t, filepath.Join(dir, "casecheck"), "")
	_, err := os.Lstat(filepath.Join(dir, "CASECHECK"))
	if rerr := os.Remove(filepath.Join(dir, "casecheck")); rerr != nil {
		t.Fatal(rerr)
	}
	return err == nil
}

// TestMergeRefusesOtherCaseFileOnDisk: on a case-insensitive disk (APFS, the
// default here), an ignored file whose name differs only in case from a path
// the merge adds (or from a leading part of it) is the same file to the disk,
// and git would replace it: the merge is refused and the file kept (I-2). On
// a case-sensitive disk (CI's) it is another file: the merge runs and the file
// is kept too.
func TestMergeRefusesOtherCaseFileOnDisk(t *testing.T) {
	insensitive := reviewCaseInsensitive(t, t.TempDir())
	for _, c := range []struct{ ignore, onDisk, adds, named string }{
		{"notes.md", "notes.md", "Notes.md", "Notes.md"},
		{"conf", "conf", "Conf/app.cfg", "Conf"},
	} {
		t.Run(c.adds, func(t *testing.T) {
			f := reviewNew(t)
			testkit.WorktreeWrite(t, filepath.Join(f.Repo, ".git", "info", "exclude"), c.ignore+"\n")
			testkit.WorktreeWrite(t, filepath.Join(f.Wt, c.adds), "branch version\n")
			testkit.GitRun(t, f.Wt, "add", "-f", c.adds)
			testkit.GitRun(t, f.Wt, "commit", "-q", "-m", "add "+c.adds)
			mine := filepath.Join(f.Repo, c.onDisk)
			testkit.WorktreeWrite(t, mine, "developer secret\n")
			line, err := f.approve(model.ApproveMerge, "")
			switch {
			case insensitive && (err == nil || !strings.Contains(err.Error(), "would add "+c.named+", which already exists in "+f.Repo)):
				t.Errorf("approve = %q, %v; want the merge refused, naming %s", line, err, c.named)
			case !insensitive && err != nil:
				t.Errorf("approve = %v; want the merge, %s being another file here", err, c.onDisk)
			}
			if got := testkit.LifecycleRead(t, mine); got != "developer secret\n" {
				t.Errorf("%s = %q, want the developer's kept", c.onDisk, got)
			}
		})
	}
}

func testLoggerOnly() *slog.Logger {
	l, _ := testkit.TestLogger()
	return l
}

// TestRecordErrorNeverAdvisesDrop: when the work is done but its record
// fails, the message says to approve again, never to drop the task.
func TestRecordErrorNeverAdvisesDrop(t *testing.T) {
	f := reviewNew(t)
	head := strings.Repeat("c", 40)
	r := f.Review()
	for _, err := range []error{errors.New("database is locked"), store.ErrReviewClosed} {
		msg := reviewRecordError(context.Background(), f.St, r, "merged x into main (ccccccc)", head, err).Error()
		if strings.Contains(msg, "--drop") || strings.Contains(msg, "drop it") {
			t.Errorf("%v: %q advises dropping", err, msg)
		}
		if errors.Is(err, store.ErrReviewClosed) {
			continue
		}
		if !strings.Contains(msg, "the review stays pending; run curia review R-1 --approve --head "+head+" again to record it") {
			t.Errorf("%q does not say how to record it", msg)
		}
	}
	// A record that another curia made meanwhile is said so.
	if _, _, err := f.St.CloseReview(context.Background(), "R-1", store.ReviewClose{
		Status: model.ReviewMerged, How: model.ApproveMerge,
		Head: head, Via: model.AnsweredCLI,
	}, f.Now); err != nil {
		t.Fatal(err)
	}
	if msg := reviewRecordError(context.Background(), f.St, r, "merged", head, store.ErrReviewClosed).Error(); !strings.Contains(msg, "another curia recorded it meanwhile (merged)") {
		t.Errorf("closed by another: %q", msg)
	}
}

// TestApproveSubmittedHandStarted: approving a review of a session Curia did not start (its worktree is not
// Curia's spawn path) closes it approved, sends the agent the message to open the pull request, and runs no
// git merge or push and no gh.
func TestApproveSubmittedHandStarted(t *testing.T) {
	f := reviewNew(t)
	gh := reviewUseGH(t, "")
	f.Update("T-1", func(tk *model.Task) { tk.Worktree = f.Repo })
	head := f.Head(f.Wt, "HEAD")
	line, err := Approve(context.Background(), Approval{
		Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApprovePR, Via: model.AnsweredCLI, Now: f.Now,
		Tmux: f.Fake, Logger: testLoggerOnly(), Seen: head,
	})
	if err != nil || !strings.Contains(line, "nothing was merged or pushed") {
		t.Fatalf("Approve = %q, %v", line, err)
	}
	if r := f.Review(); r.Status != model.ReviewApproved || r.ApprovedHow != model.ApprovePR || r.Head != head {
		t.Errorf("review = %+v, want approved by pr at %s", r, head)
	}
	ms, err := f.St.ListMessages(context.Background(), store.MessageFilter{})
	if err != nil || len(ms) != 1 || !strings.Contains(ms[0].Text, "open the pull request yourself") ||
		!strings.Contains(ms[0].Text, "Fixed the auth refresh.") || !strings.Contains(ms[0].Text, "git push origin "+head+":refs/heads/") {
		t.Fatalf("messages = %+v, %v", ms, err)
	}
	if refs := testkit.WorktreeGit(t, f.Origin, "for-each-ref"); len(gh.calls) != 0 || f.HasMergeHead() || refs != "" {
		t.Errorf("a push, merge or gh ran: gh %+v, merge under way %v, origin refs %q", gh.calls, f.HasMergeHead(), refs)
	}
}

// TestApproveNeverNamesBaseAsPushTarget: a task whose branch is its base (a review submitted from main) gets
// the message to create a branch at the approved commit, not a push to main (MIT-484).
func TestApproveNeverNamesBaseAsPushTarget(t *testing.T) {
	f := reviewNew(t)
	reviewUseGH(t, "")
	f.Update("T-1", func(tk *model.Task) { tk.Worktree, tk.Branch = f.Repo, "main" })
	head := f.Head(f.Repo, "main")
	if _, err := Approve(context.Background(), Approval{
		Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApprovePR, Via: model.AnsweredCLI, Now: f.Now,
		Tmux: f.Fake, Logger: testLoggerOnly(), Seen: head,
	}); err != nil {
		t.Fatal(err)
	}
	ms, err := f.St.ListMessages(context.Background(), store.MessageFilter{})
	if err != nil || len(ms) != 1 {
		t.Fatalf("messages = %+v, %v", ms, err)
	}
	if strings.Contains(ms[0].Text, ":refs/heads/main") || !strings.Contains(ms[0].Text, "Create a branch at that commit") {
		t.Errorf("message = %q, want a new branch and no push to main", ms[0].Text)
	}
}

// A foreign approval binds to the commit the user looked at: without --head it is refused, naming the head.
func TestApproveSubmittedHandStartedNeedsHead(t *testing.T) {
	f := reviewNew(t)
	reviewUseGH(t, "")
	f.Update("T-1", func(tk *model.Task) { tk.Worktree = f.Repo })
	head := f.Head(f.Wt, "HEAD")
	_, err := Approve(context.Background(), Approval{
		Store: f.St, Config: f.Cfg, ReviewID: "R-1", How: model.ApprovePR, Via: model.AnsweredCLI, Now: f.Now,
		Tmux: f.Fake, Logger: testLoggerOnly(),
	})
	if err == nil || !strings.Contains(err.Error(), "--head "+head) {
		t.Fatalf("approve without the head = %v, want a refusal naming %s", err, head)
	}
	if r := f.Review(); r.Status != model.ReviewPending {
		t.Errorf("review = %s after a refused approve, want pending", r.Status)
	}
}
