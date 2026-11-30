package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
)

// ciGHLimit bounds the one read-only gh call of FetchCI.
const ciGHLimit = 20 * time.Second

// ciFields are the fields FetchCI asks gh pr view for; nothing is written to GitHub.
const ciFields = "number,state,mergeable,url,statusCheckRollup"

// CICheck is one check of a pull request. Result is lower case: success, failure, running, pending, ...
type CICheck struct {
	Name    string `json:"name"`
	Result  string `json:"result"`
	Seconds int64  `json:"seconds"` // 0 when unknown
	URL     string `json:"url"`
}

// CIPR is a task's pull request with its checks. Its text is cleaned: gh's JSON is untrusted.
type CIPR struct {
	Number    int       `json:"number"`
	State     string    `json:"state"`
	Mergeable string    `json:"mergeable"`
	URL       string    `json:"url"`
	Checks    []CICheck `json:"checks"`
}

// CIResult is what FetchCI found: the pull request, or one line (Note) saying why there is none.
type CIResult struct {
	PR   *CIPR  `json:"pr"`
	Note string `json:"note"`
	Slow bool   `json:"-"` // gh did not answer within the time given: the answer may still come
}

// ciRollup is one entry of gh's statusCheckRollup: a CheckRun or a StatusContext.
type ciRollup struct {
	Name, Context, Status, Conclusion, State string
	StartedAt, CompletedAt                   time.Time
	DetailsURL, TargetURL                    string
}

// ParseCI reads the JSON of `gh pr view --json ciFields`; now times the checks still running.
func ParseCI(raw []byte, now time.Time) (CIPR, error) {
	var v struct {
		Number            int
		State, Mergeable  string
		URL               string
		StatusCheckRollup []ciRollup
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return CIPR{}, fmt.Errorf("gh gave unreadable JSON: %w", err)
	}
	l := func(s string) string { return sanitize.Line(s, 200) }
	pr := CIPR{Number: v.Number, State: l(v.State), Mergeable: l(v.Mergeable), URL: l(v.URL), Checks: []CICheck{}}
	for _, r := range v.StatusCheckRollup {
		c := CICheck{Name: l(ciName(r)), URL: l(ciURL(r))}
		switch {
		case r.Context != "": // StatusContext
			c.Result = strings.ToLower(r.State)
		case r.Status == "COMPLETED":
			c.Result = strings.ToLower(r.Conclusion)
			c.Seconds = ciSeconds(r.StartedAt, r.CompletedAt)
		default:
			c.Result = strings.ToLower(strings.ReplaceAll(r.Status, "_", " "))
			if c.Result == "in progress" {
				c.Result = "running"
			}
			c.Seconds = ciSeconds(r.StartedAt, now)
		}
		pr.Checks = append(pr.Checks, c)
	}
	return pr, nil
}

func ciName(r ciRollup) string {
	if r.Context != "" {
		return r.Context
	}
	return r.Name
}

func ciURL(r ciRollup) string {
	if r.DetailsURL != "" {
		return r.DetailsURL
	}
	return r.TargetURL
}

func ciSeconds(from, to time.Time) int64 {
	if from.IsZero() || to.Before(from) {
		return 0
	}
	return int64(to.Sub(from) / time.Second)
}

// Line is the one-line state: "PR #12 OPEN mergeable, checks: 1 failure, 2 success".
func (p CIPR) Line() string {
	n := map[string]int{}
	for _, c := range p.Checks {
		n[c.Result]++
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(n)) {
		parts = append(parts, fmt.Sprintf("%d %s", n[k], k))
	}
	slices.SortStableFunc(parts, func(a, b string) int { return ciRank(a) - ciRank(b) })
	checks := "no checks"
	if len(parts) > 0 {
		checks = "checks: " + strings.Join(parts, ", ")
	}
	return fmt.Sprintf("PR #%d %s %s, %s", p.Number, p.State, strings.ToLower(p.Mergeable), checks)
}

// Short is the dashboard's cell: "#12 merged", "#12 conflict", "#12 checks failing" or "#12 open".
func (p CIPR) Short() string {
	state := "open"
	switch {
	case p.State == "MERGED":
		state = "merged"
	case p.State == "CLOSED":
		state = "closed"
	case p.Mergeable == "CONFLICTING":
		state = "conflict"
	default:
		for _, c := range p.Checks {
			if ciRank("0 "+c.Result) == 0 {
				state = "checks failing"
				break
			}
		}
	}
	return fmt.Sprintf("#%d %s", p.Number, state)
}

// Phase is the one phase the pull request is in, recorded when it changes (MIT-399): merged, closed,
// conflicted, checks failed, checks running, ready to merge, or open (nothing known yet).
func (p CIPR) Phase() string {
	switch {
	case p.State == "MERGED":
		return "merged"
	case p.State == "CLOSED":
		return "closed"
	case p.Mergeable == "CONFLICTING":
		return "conflicted"
	}
	running := false
	for _, c := range p.Checks {
		switch ciRank("0 " + c.Result) {
		case 0:
			return "checks failed"
		case 1:
			running = true
		}
	}
	switch {
	case running:
		return "checks running"
	case p.Mergeable == "MERGEABLE":
		return "ready to merge"
	}
	return "open"
}

// ciRank puts failures first, then what is still going, then success.
func ciRank(part string) int {
	_, word, _ := strings.Cut(part, " ")
	switch {
	case strings.HasPrefix(word, "fail"), word == "timed_out", word == "error":
		return 0
	case word == "running", word == "pending", word == "queued":
		return 1
	case word == "success":
		return 3
	}
	return 2
}

// FetchCI reads t's pull request and checks through gh, read-only and bounded. It never fails: a task
// without a branch, a missing or logged-out gh, or no pull request is one line in Note.
func FetchCI(ctx context.Context, t model.Task, now time.Time) CIResult {
	return FetchCIWithin(ctx, t, now, ciGHLimit)
}

// FetchCIWithin is FetchCI with its own limit for the gh call; a limit that passes sets Slow.
func FetchCIWithin(ctx context.Context, t model.Task, now time.Time, limit time.Duration) CIResult {
	if t.Branch == "" {
		return CIResult{Note: "the task has no branch (never spawned, or cleaned)"}
	}
	gctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out, err := GH(gctx, t.Repo, "pr", "view", t.Branch, "--json", ciFields)
	if err != nil {
		return CIResult{Note: ciNote(t, err), Slow: gctx.Err() != nil}
	}
	pr, err := ParseCI(out, now)
	if err != nil {
		return CIResult{Note: sanitize.Line(err.Error(), gitops.ErrMax)}
	}
	return CIResult{PR: &pr}
}

func ciNote(t model.Task, err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, exec.ErrNotFound) || strings.Contains(msg, "executable file not found"):
		return "gh is not installed, so there is no pull request or CI state"
	case strings.Contains(msg, "gh auth login") || strings.Contains(msg, "not logged in"):
		return "gh is not logged in (run gh auth login), so there is no pull request or CI state"
	case strings.Contains(msg, "no pull requests found"):
		return "no pull request for branch " + sanitize.Line(t.Branch, 100)
	case errors.Is(err, context.DeadlineExceeded):
		return "gh took too long reading the pull request"
	}
	return "gh failed: " + sanitize.Line(msg, gitops.ErrMax)
}
