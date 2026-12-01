package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"
)

// Project is a repository's description and its tracker link (migration 0038). Tracker is "cairn",
// "linear" or "none"; TrackerKey is the tracker's project slug or key.
type Project struct {
	Repo, Name, Description, Tracker, TrackerKey string
	UpdatedAt                                    time.Time
}

// GetProject returns the project of repo; ok is false when none was saved.
func (s *Store) GetProject(ctx context.Context, repo string) (p Project, ok bool, err error) {
	var at string
	err = s.db.QueryRowContext(ctx, `SELECT repo, name, description, tracker, tracker_key, updated_at FROM projects WHERE repo = ?`, repo).
		Scan(&p.Repo, &p.Name, &p.Description, &p.Tracker, &p.TrackerKey, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, false, nil
	}
	if err != nil {
		return Project{}, false, fail("read project", "", err)
	}
	p.UpdatedAt, err = time.Parse(timeLayout, at)
	return p, err == nil, err
}

// SaveProject stores p whole, replacing any project of the same repository.
func (s *Store) SaveProject(ctx context.Context, p Project) error {
	if p.Tracker == "" {
		p.Tracker = "none"
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO projects (repo, name, description, tracker, tracker_key, updated_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(repo) DO UPDATE SET name = excluded.name, description = excluded.description,
  tracker = excluded.tracker, tracker_key = excluded.tracker_key, updated_at = excluded.updated_at`,
		p.Repo, p.Name, p.Description, p.Tracker, p.TrackerKey, formatTime(p.UpdatedAt))
	if err != nil {
		return fail("save project", "", err)
	}
	return nil
}

// SetProjectDescription saves the description of repo, keeping its name and tracker link; a repository
// with no project yet gets one named after its directory, with no tracker.
func (s *Store) SetProjectDescription(ctx context.Context, repo, text string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO projects (repo, name, description, updated_at) VALUES (?, ?, ?, ?)
ON CONFLICT(repo) DO UPDATE SET description = excluded.description, updated_at = excluded.updated_at`,
		repo, filepath.Base(repo), text, formatTime(now))
	if err != nil {
		return fail("save project description", "", err)
	}
	return nil
}

// MarkPlanSession records that session was started from the Plan tab.
func (s *Store) MarkPlanSession(ctx context.Context, session string, now time.Time) error {
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO plan_sessions (session_id, created_at) VALUES (?, ?)`, session, formatTime(now)); err != nil {
		return fail("mark plan session", session, err)
	}
	return nil
}

// IsPlanSession reports whether session was marked by MarkPlanSession.
func (s *Store) IsPlanSession(ctx context.Context, session string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM plan_sessions WHERE session_id = ?`, session).Scan(&n); err != nil {
		return false, fail("read plan session", session, err)
	}
	return n > 0, nil
}
