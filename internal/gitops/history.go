package gitops

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Commit is one first-parent commit of a repository's main line: when it
// landed, its subject (untrusted: match it, never print it) and the files it changed.
type Commit struct {
	At      time.Time
	Subject string
	Files   []string
}

// MainLog returns the first-parent commits of main (or HEAD when the repo has no main) since
// since, newest first. A merge lists the files its side brought in.
func MainLog(ctx context.Context, repo string, since time.Time) ([]Commit, error) {
	ref := "HEAD"
	if ok, _ := RefExists(ctx, repo, "main"); ok {
		ref = "main"
	}
	out, err := Output(ctx, GitLimit, repo, "log", ref, "--first-parent", "--diff-merges=first-parent", "--name-only",
		"--since="+since.UTC().Format(time.RFC3339), "--format=%x01%ct%x02%s")
	if err != nil {
		return nil, err
	}
	var cs []Commit
	for _, rec := range strings.Split(out, "\x01")[1:] {
		head, files, _ := strings.Cut(rec, "\n")
		ts, subject, _ := strings.Cut(head, "\x02")
		sec, _ := strconv.ParseInt(ts, 10, 64)
		c := Commit{At: time.Unix(sec, 0), Subject: subject}
		for f := range strings.SplitSeq(files, "\n") {
			if f != "" {
				c.Files = append(c.Files, f)
			}
		}
		cs = append(cs, c)
	}
	return cs, nil
}

// ReworkWindow is how long after a change a fix or revert of the same files counts as rework.
const ReworkWindow = 14 * 24 * time.Hour

var fixSubject = regexp.MustCompile(`(?i)^(fix|revert)\b`)

// Rework counts the commits (newest first, as MainLog returns them) that are a fix or revert
// touching a file an earlier commit changed within ReworkWindow.
func Rework(cs []Commit) (n int) {
	for i, c := range cs {
		if !fixSubject.MatchString(c.Subject) {
			continue
		}
		for _, o := range cs[i+1:] {
			if c.At.Sub(o.At) > ReworkWindow {
				break
			}
			if slices.ContainsFunc(c.Files, func(f string) bool { return slices.Contains(o.Files, f) }) {
				n++
				break
			}
		}
	}
	return n
}
