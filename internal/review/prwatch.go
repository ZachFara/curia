package review

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
)

// P1 PR watch: reading a pull request's comments, and the pure rule for what is news.

// Comment is a pull request comment or review. Its text is cleaned: gh's JSON is untrusted.
type Comment struct {
	ID, Author, State, Body string // State is a review's state, "" for a comment
}

// ParseComments reads the JSON of `gh pr view --json comments,reviews`. A pending review (the
// reader's own draft) is left out.
func ParseComments(raw []byte) ([]Comment, error) {
	type item struct {
		ID     string
		Author struct{ Login string }
		Body   string
		State  string
	}
	var v struct{ Comments, Reviews []item }
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("gh gave unreadable JSON: %w", err)
	}
	var out []Comment
	for _, i := range append(v.Comments, v.Reviews...) {
		if i.State == "PENDING" {
			continue
		}
		out = append(out, Comment{
			ID: sanitize.Line(i.ID, 100), Author: sanitize.Line(i.Author.Login, 60),
			State: sanitize.Line(i.State, 30), Body: sanitize.Line(i.Body, 300),
		})
	}
	return out, nil
}

// FetchComments reads t's pull request comments through gh, read-only and bounded.
func FetchComments(ctx context.Context, t model.Task) ([]Comment, error) {
	gctx, cancel := context.WithTimeout(ctx, ciGHLimit)
	defer cancel()
	out, err := GH(gctx, t.Repo, "pr", "view", t.Branch, "--json", "comments,reviews")
	if err != nil {
		return nil, err
	}
	return ParseComments(out)
}

// WatchEvent is one thing to tell the agent. Key identifies it for "sent once".
type WatchEvent struct{ Key, Text string }

// WatchDecide is what is new on an open pull request since seen (the keys already sent): a failed
// check run, a conflict, a comment or review. forget lists keys to drop so the event can come
// again (a conflict that was resolved). A pull request that is not open is quiet. The texts name
// kinds only, never a comment body or an author: those are outside text and must not reach an agent.
func WatchDecide(pr CIPR, comments []Comment, seen map[string]bool) (events []WatchEvent, forget []string) {
	if pr.State != "OPEN" {
		return nil, nil
	}
	add := func(key, text string) {
		if !seen[key] {
			events = append(events, WatchEvent{key, text})
		}
	}
	for _, c := range pr.Checks {
		switch c.Result {
		case "failure", "timed_out", "error", "startup_failure":
			add("fail:"+c.Name+"|"+c.URL, fmt.Sprintf("check %q %s", c.Name, c.Result))
		}
	}
	switch {
	case pr.Mergeable == "CONFLICTING":
		add("conflict", "the PR has a merge conflict with its base branch")
	case pr.Mergeable == "MERGEABLE" && seen["conflict"]:
		forget = append(forget, "conflict")
	}
	for _, c := range comments {
		what := "comment"
		if c.State != "" {
			what = "review (" + strings.ToLower(c.State) + ")"
		}
		add("c:"+c.ID, "new "+what) // never the author or the body: anyone can write them
	}
	return events, forget
}
