package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/config"
	"github.com/ZachFara/curia/internal/gitops"
	"github.com/ZachFara/curia/internal/store"
)

// pushLimit bounds one git push.
const pushLimit = 2 * time.Minute

// PushTask pushes task id's branch to review.remote, never forced and never
// the base branch (the push action of decision 0046). It returns the
// outcome line.
func PushTask(ctx context.Context, st *store.Store, cfg config.Config, id string) (string, error) {
	t, err := lifecycleLoad(ctx, st, id)
	if err != nil {
		return "", err
	}
	if err = gitops.CheckNames(t); err != nil {
		return "", err
	}
	if t.Branch == "" || t.Branch == t.BaseBranch {
		return "", errors.New(id + " has no branch of its own to push")
	}
	if err = gitops.Change(ctx, pushLimit, t.Repo, "push", cfg.Review.Remote, t.Branch+":refs/heads/"+t.Branch); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s pushed to %s", t.Branch, cfg.Review.Remote), nil
}
