package main

import (
	"context"
	"os"
	"strconv"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/mcp"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/review"
	"github.com/ZachFara/curia/internal/store"
)

// mcpSkillGate is mcp.Deps.SkillGate (MIT-510): the review skills the user requires for the caller's
// repository (review.auto_skills in the user file as it is now), and those with no run in the caller's
// session after its head commit. Sub-agent tool calls fire hooks under the parent session id and the
// event store keeps every payload, so a skill an agent ran in a sub-agent counts as the session's.
// A head that cannot be read counts every required skill as missing: the agent can still give a reason.
func mcpSkillGate(st *store.Store) func(context.Context, mcp.Caller) ([]string, []string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return func(ctx context.Context, c mcp.Caller) ([]string, []string, error) {
		cfg, _, err := config.Resolve(config.Options{UserPath: configFile(home)})
		if err != nil {
			return nil, nil, err
		}
		required := cfg.Review.AutoSkillsFor(c.Repo)
		if len(required) == 0 {
			return nil, nil, nil
		}
		dir := c.Cwd
		if dir == "" {
			dir = c.Repo
		}
		head, at, ok := skillGateHead(ctx, dir)
		if !ok {
			return required, required, nil
		}
		runs, err := review.SkillRuns(ctx, st, model.Review{SessionID: c.SessionID, Head: head}, at, required)
		if err != nil {
			return nil, nil, err
		}
		var missing []string
		for _, r := range runs {
			if r.State != review.SkillRan {
				missing = append(missing, r.Name)
			}
		}
		return required, missing, nil
	}
}

// skillGateHead is the commit checked out in dir and its commit time; ok is false when it cannot be read.
func skillGateHead(ctx context.Context, dir string) (head string, at time.Time, ok bool) {
	head, err := gitops.Output(ctx, gitops.GitLimit, dir, "rev-parse", "HEAD")
	if err != nil || !gitops.HeadPattern.MatchString(head) {
		return "", time.Time{}, false
	}
	out, err := gitops.Output(ctx, gitops.GitLimit, dir, "show", "-s", "--format=%ct", head, "--")
	if err != nil {
		return "", time.Time{}, false
	}
	sec, err := strconv.ParseInt(out, 10, 64)
	return head, time.Unix(sec, 0), err == nil
}
