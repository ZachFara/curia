package store

import (
	"context"
	"time"
)

// P1 PR watch (migration 0027): the events already sent to a task's agent.

// PRWatchClaim records that event key of task was sent, and reports whether it was new: the one
// INSERT the monitor makes before it sends, so a second claimer or a restart finds it taken.
func (s *Store) PRWatchClaim(ctx context.Context, task, key string, at time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO pr_watch_seen (task_id, key, at) VALUES (?, ?, ?)`, task, key, formatTime(at))
	if err != nil {
		return false, fail("claim pr watch", task, err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// PRWatchSeen returns the keys already sent for task.
func (s *Store) PRWatchSeen(ctx context.Context, task string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM pr_watch_seen WHERE task_id = ?`, task)
	if err != nil {
		return nil, fail("read pr watch", task, err)
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]bool{}
	for rows.Next() {
		var k string
		if err = rows.Scan(&k); err != nil {
			return nil, fail("read pr watch", task, err)
		}
		seen[k] = true
	}
	return seen, rows.Err()
}

// PRWatchForget lets key of task be sent again (a conflict that was resolved and came back).
func (s *Store) PRWatchForget(ctx context.Context, task, key string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM pr_watch_seen WHERE task_id = ? AND key = ?`, task, key); err != nil {
		return fail("forget pr watch", task, err)
	}
	return nil
}
