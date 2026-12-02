package main

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/sanitize"
	"github.com/ZachFara/curia/internal/store"
)

// Done on merge (MIT-642): the owner merges to local main without a PR, so no review ever closes the task.
// This monitor job reads the new commits of each repo's base branch and marks done the open tasks they name.

const (
	mergeGitLimit  = 10 * time.Second
	mergeMaxCommit = 500 // most commits read in one pass
)

// mergeRefRe is the only thing taken from a commit message: a ticket key or task id such as MIT-641 or T-148.
var mergeRefRe = regexp.MustCompile(`\b[A-Z][A-Z0-9]{0,9}-[0-9]{1,7}\b`)

// mergeRefs returns the set of keys named in the commit messages. Commit text is untrusted: nothing else is read.
func mergeRefs(messages []string) map[string]bool {
	refs := map[string]bool{}
	for _, m := range messages {
		for _, r := range mergeRefRe.FindAllString(m, -1) {
			refs[r] = true
		}
	}
	return refs
}

// doneOnMerge is the monitor job. The first sight of a repo only records its head; a failure is logged and tried again.
func (e *monitorEnv) doneOnMerge(ctx context.Context) error {
	open, err := e.st.ListTasks(ctx, store.TaskFilter{Statuses: []model.TaskStatus{model.TaskBacklog, model.TaskReady}})
	if err != nil {
		return err
	}
	groups := map[[2]string][]model.Task{} // by repo and base branch
	for _, t := range open {
		if t.Repo != "" && t.BaseBranch != "" {
			k := [2]string{t.Repo, t.BaseBranch}
			groups[k] = append(groups[k], t)
		}
	}
	for k, tasks := range groups {
		if err := e.doneOnMergeRepo(ctx, k[0], k[1], tasks); err != nil {
			e.log.Warn("done on merge failed", "repo", sanitize.Line(k[0], 200), "err", sanitize.Line(err.Error(), 300))
		}
	}
	return nil
}

func (e *monitorEnv) doneOnMergeRepo(ctx context.Context, repo, base string, tasks []model.Task) error {
	out, err := gitops.Output(ctx, mergeGitLimit, repo, "rev-parse", "--verify", "refs/heads/"+base)
	if err != nil {
		return err
	}
	head := strings.TrimSpace(out)
	key := repo + "@" + base
	seen, err := e.st.RepoHead(ctx, key)
	if err != nil || seen == head {
		return err
	}
	refs := mergedRefs(ctx, repo, seen, head)
	for _, t := range tasks {
		if refs[t.ID] || (t.Source == model.SourceCairn && refs[t.SourceRef]) {
			if err := e.markMerged(ctx, t, head); err != nil {
				return err
			}
		}
	}
	return e.st.SetRepoHead(ctx, key, head)
}

// markMerged sets t done; the Cairn write-back carries it to Cairn.
func (e *monitorEnv) markMerged(ctx context.Context, t model.Task, head string) error {
	now := e.now()
	_, err := e.st.UpdateTask(ctx, t.ID, func(x model.Task) (model.Task, error) {
		if x.Status != model.TaskBacklog && x.Status != model.TaskReady {
			return x, nil // changed since the list was read
		}
		x.Notes = cairnNote(x.Notes, now, "merged to "+x.BaseBranch+" at "+gitops.Short(head)+": done")
		x.Status, x.UpdatedAt = model.TaskDone, now
		return x, nil
	})
	return err
}

// mergedRefs is the keys named by the commits seen..head. None for a first sight, or when seen is no longer an
// ancestor (a rewritten branch): the caller records head and moves on.
func mergedRefs(ctx context.Context, repo, seen, head string) map[string]bool {
	if seen == "" {
		return nil
	}
	log, err := gitops.Output(ctx, mergeGitLimit, repo, "log", "--format=%B%x00", "--max-count="+strconv.Itoa(mergeMaxCommit), seen+".."+head)
	if err != nil {
		return nil
	}
	return mergeRefs(strings.Split(log, "\x00"))
}
