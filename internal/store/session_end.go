package store

import (
	"context"
	"errors"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

var errNoSessionToEnd = errors.New("no such session")

// MarkSessionEnded sets a session ended with a reason (stored as endReason
// normalises it). It reports false when it was already ended or is not
// there, so a caller can say what it did.
func (s *Store) MarkSessionEnded(ctx context.Context, id, reason string, now time.Time) (bool, error) {
	changed := false
	err := s.UpdateSessionTx(ctx, id, func(_ *Tx, cur model.Session, found bool) (model.Session, error) {
		if !found {
			return cur, errNoSessionToEnd
		}
		if cur.State != model.StateEnded {
			changed = true
			cur.State, cur.EndReason, cur.UpdatedAt = model.StateEnded, reason, now
		}
		return cur, nil
	})
	if errors.Is(err, errNoSessionToEnd) {
		return false, nil
	}
	return changed, err
}
