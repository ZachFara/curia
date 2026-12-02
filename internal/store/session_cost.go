package store

import (
	"context"
	"fmt"
	"time"
)

// SessionCostBetween is what a session's cost grew by from from to to. Cost samples are cumulative, and each session
// keeps its newest sample past the age limit, so the baseline before from is always there (MIT-636).
func (s *Store) SessionCostBetween(ctx context.Context, id string, from, to time.Time) (float64, error) {
	var c float64
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(MAX(CASE WHEN at <= ?2 THEN cost_usd END), 0) - COALESCE(MAX(CASE WHEN at < ?1 THEN cost_usd END), 0)
FROM cost_samples WHERE session_id = ?3`, formatTime(from), formatTime(to), id).Scan(&c)
	if err != nil {
		return 0, fmt.Errorf("store: session cost of %s: %w", id, err)
	}
	return max(c, 0), nil
}
