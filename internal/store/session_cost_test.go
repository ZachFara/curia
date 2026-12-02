package store_test

import (
	"context"
	"testing"
	"time"
)

// SessionCostBetween is the cumulative cost's growth between two times (MIT-636).
func TestSessionCostBetween(t *testing.T) {
	t.Parallel()
	path := dbPath(t)
	st := open(t, path)
	db := rawDB(t, path)
	for at, v := range map[string]float64{
		"2026-11-15T09:00:00.000000000Z": 1,
		"2026-11-15T09:30:00.000000000Z": 3,
		"2026-11-15T10:00:00.000000000Z": 4,
	} {
		if _, err := db.Exec(`INSERT INTO cost_samples (at, session_id, cost_usd) VALUES (?, 's1', ?)`, at, v); err != nil {
			t.Fatal(err)
		}
	}
	from := time.Date(2026, 11, 15, 9, 15, 0, 0, time.UTC)
	to := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	got, err := st.SessionCostBetween(context.Background(), "s1", from, to)
	if err != nil || got != 3 {
		t.Errorf("SessionCostBetween = %v, %v, want 3 (cost 4 at the end less 1 before the start)", got, err)
	}
	if got, _ := st.SessionCostBetween(context.Background(), "nobody", from, to); got != 0 {
		t.Errorf("SessionCostBetween of an unknown session = %v, want 0", got)
	}
}
