package review

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func ciFixture(t *testing.T, name string) []byte {
	t.Helper()
	root, err := os.OpenRoot("../../testdata/ci")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	b, err := root.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCIParse(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 5, 0, 0, time.UTC)
	pr, err := ParseCI(ciFixture(t, "pr_view.json"), now)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 221 || pr.State != "OPEN" || pr.Mergeable != "MERGEABLE" || len(pr.Checks) != 4 {
		t.Fatalf("pr = %+v", pr)
	}
	want := []struct {
		name, result string
		secs         int64
	}{{"static", "success", 65}, {"unit (2)", "failure", 270}, {"latency", "running", 120}, {"ci/legacy", "pending", 0}}
	for i, w := range want {
		c := pr.Checks[i]
		if c.Name != w.name || c.Result != w.result || c.Seconds != w.secs {
			t.Errorf("check %d = %+v, want %+v", i, c, w)
		}
	}
	const wantLine = "PR #221 OPEN mergeable, checks: 1 failure, 1 pending, 1 running, 1 success"
	if line := pr.Line(); line != wantLine {
		t.Errorf("line = %q, want %q", line, wantLine)
	}
}

func TestCIParseNoChecksAndGarbage(t *testing.T) {
	pr, err := ParseCI(ciFixture(t, "pr_nochecks.json"), time.Now())
	if err != nil || pr.State != "MERGED" || !strings.Contains(pr.Line(), "no checks") {
		t.Fatalf("pr = %+v, %v, %q", pr, err, pr.Line())
	}
	if _, err := ParseCI([]byte("not json"), time.Now()); err == nil {
		t.Fatal("garbage parsed")
	}
}

func TestCIFetchNotes(t *testing.T) {
	old := GH
	defer func() { GH = old }()
	task := model.Task{Repo: "/r", Branch: "feat/x"}
	cases := []struct {
		name string
		t    model.Task
		out  []byte
		err  error
		want string
	}{
		{"no branch", model.Task{}, nil, nil, "no branch"},
		{"no gh", task, nil, errors.New(`exec: "gh": executable file not found in $PATH`), "gh is not installed"},
		{"not logged in", task, nil, errors.New("exit 4: To get started with GitHub CLI, please run:  gh auth login"), "not logged in"},
		{"no pr", task, nil, errors.New("exit 1: no pull requests found for branch \"feat/x\""), "no pull request"},
		{"other", task, nil, errors.New("exit 1: boom"), "gh failed"},
	}
	for _, c := range cases {
		GH = func(context.Context, string, ...string) ([]byte, error) { return c.out, c.err }
		got := FetchCI(context.Background(), c.t, time.Now())
		if got.PR != nil || !strings.Contains(got.Note, c.want) || strings.Contains(got.Note, "\n") {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	GH = func(_ context.Context, dir string, a ...string) ([]byte, error) {
		if dir != "/r" || a[0] != "pr" || a[1] != "view" || a[2] != "feat/x" {
			t.Errorf("gh called %q %v", dir, a)
		}
		return ciFixture(t, "pr_nochecks.json"), nil
	}
	if got := FetchCI(context.Background(), task, time.Now()); got.PR == nil || got.PR.Number != 7 {
		t.Fatalf("%+v", got)
	}
}

func TestCIPRShort(t *testing.T) {
	fail := []CICheck{{Result: "success"}, {Result: "failure"}}
	for _, tc := range []struct {
		pr   CIPR
		want string
	}{
		{CIPR{Number: 1, State: "OPEN", Mergeable: "MERGEABLE"}, "#1 open"},
		{CIPR{Number: 2, State: "OPEN", Mergeable: "MERGEABLE", Checks: fail}, "#2 checks failing"},
		{CIPR{Number: 3, State: "OPEN", Mergeable: "CONFLICTING", Checks: fail}, "#3 conflict"},
		{CIPR{Number: 4, State: "MERGED", Mergeable: "UNKNOWN", Checks: fail}, "#4 merged"},
	} {
		if got := tc.pr.Short(); got != tc.want {
			t.Errorf("Short() = %q, want %q", got, tc.want)
		}
	}
}
