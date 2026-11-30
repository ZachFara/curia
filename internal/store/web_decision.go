package store

import (
	"context"
	"database/sql"
	"time"
)

// DecisionUse is how often ticket id was reused as precedent (decisions whose
// precedent_of is id), when it was last reused, and how often it was asked
// again as a near match. It is the web decision page's reuse line.
func (s *Store) DecisionUse(ctx context.Context, id string) (reuse int, last time.Time, askedAgain int, err error) {
	var lastText sql.NullString
	err = s.db.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM decisions r WHERE r.precedent_of != '' AND r.precedent_of = ?),
  (SELECT max(COALESCE(r.closed_at, r.created_at)) FROM decisions r WHERE r.precedent_of != '' AND r.precedent_of = ?),
  (SELECT count(*) FROM decisions a WHERE a.near_match = ?)`, id, id, id).Scan(&reuse, &lastText, &askedAgain)
	if err != nil {
		return 0, time.Time{}, 0, fail("decision use", id, err)
	}
	last, err = parseTime(lastText)
	if err != nil {
		return 0, time.Time{}, 0, fail("decision use", id, err)
	}
	return reuse, last, askedAgain, nil
}
