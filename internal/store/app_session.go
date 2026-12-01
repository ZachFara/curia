package store

import (
	"context"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// SetSessionKind records how session id is driven (model.SessionKindApp or SessionKindTerminal).
// The hook's upsert never writes it, so it survives every hook event.
func (s *Store) SetSessionKind(ctx context.Context, id, kind string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET kind = ? WHERE id = ?`, kind, id); err != nil {
		return fail("set kind of", id, err)
	}
	return nil
}

// DeliverApp claims the queued instruction or command id for an app session in one UPDATE, before
// the caller writes it to the child's stdin; false means nothing was claimed (taken, canceled).
func (s *Store) DeliverApp(ctx context.Context, id string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
UPDATE messages SET status = 'delivered', delivered_via = 'app', delivered_at = ?, confirmed_at = ?
WHERE id = ? AND status = 'queued' AND kind IN ('instruction','command')`, formatTime(now), formatTime(now), id)
	if err != nil {
		return false, failMessage("claim app delivery of", id, err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RequeueApp undoes DeliverApp when the write to the child failed.
func (s *Store) RequeueApp(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE messages SET status = 'queued', delivered_via = '', delivered_at = NULL, confirmed_at = NULL
WHERE id = ? AND status = 'delivered' AND delivered_via = 'app' AND confirmed_at IS NOT NULL`, id)
	if err != nil {
		return failMessage("requeue app message", id, err)
	}
	return nil
}

// SetAppIdle marks app session id idle when it is recorded as working: its turn or its process
// is over, and no Stop hook will come to say so.
func (s *Store) SetAppIdle(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET state = ? WHERE id = ? AND kind = 'app' AND state = ?`,
		model.StateIdle, id, model.StateWorking); err != nil {
		return fail("mark idle", id, err)
	}
	return nil
}
