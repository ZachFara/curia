package main

import (
	"context"
	"time"

	"github.com/ZachFara/curia/internal/store"
)

// The calls the Plan screen makes into the project store (MIT-507/508).

// planDescription is the project description the planning agent saved for repo, "" before it has.
func planDescription(ctx context.Context, st *store.Store, repo string) (string, error) {
	p, _, err := st.GetProject(ctx, repo)
	return p.Description, err
}

// planMarkSession flags session id as a plan session, so its file_tasks and
// save_project_description calls are allowed. Marking twice is harmless.
func planMarkSession(ctx context.Context, st *store.Store, id string, now time.Time) error {
	return st.MarkPlanSession(ctx, id, now)
}

// planLinkCairn records repo's project with its Cairn key, so file_tasks files the
// plan's tasks in Cairn and they import back (D-25, D-36). A project that already
// has a description keeps it.
func planLinkCairn(ctx context.Context, st *store.Store, repo, name, key string, now time.Time) error {
	p, _, err := st.GetProject(ctx, repo)
	if err != nil {
		return err
	}
	p.Repo, p.Name, p.Tracker, p.TrackerKey, p.UpdatedAt = repo, name, "cairn", key, now
	return st.SaveProject(ctx, p)
}
