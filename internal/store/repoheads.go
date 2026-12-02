package store

import (
	"context"
	"database/sql"
	"errors"
)

// RepoHead returns the last commit recorded for repo, "" when there is none.
func (s *Store) RepoHead(ctx context.Context, repo string) (string, error) {
	var head string
	err := s.db.QueryRowContext(ctx, `SELECT head FROM repo_heads WHERE repo = ?`, repo).Scan(&head)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fail("get repo head", repo, err)
	}
	return head, nil
}

// SetRepoHead records head as the last commit read of repo.
func (s *Store) SetRepoHead(ctx context.Context, repo, head string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO repo_heads (repo, head) VALUES (?, ?) ON CONFLICT(repo) DO UPDATE SET head = excluded.head`, repo, head)
	if err != nil {
		return fail("set repo head", repo, err)
	}
	return nil
}
