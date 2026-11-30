package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// MIT-399 (migration 0036): the phases a pull request has been in.

// PRPhaseKeep is how long a finished phase is kept.
const PRPhaseKeep = 30 * 24 * time.Hour

// PRPhase is one stretch of a pull request in one phase; End is zero while it is the current one.
type PRPhase struct {
	Repo, Phase string
	Number      int
	Start, End  time.Time
}

// RecordPRPhase notes that pull request number of repo is in phase at at. The same phase as the
// current one changes nothing; a new one ends the current row and starts its own. Rows older than
// PRPhaseKeep are deleted in the same transaction, so the table stays bounded.
func (s *Store) RecordPRPhase(ctx context.Context, repo string, number int, phase string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail("record pr phase", repo, err)
	}
	defer func() { _ = tx.Rollback() }()
	var cur string
	err = tx.QueryRowContext(ctx, `SELECT phase FROM pr_phases WHERE repo = ? AND number = ? AND ended_at IS NULL`, repo, number).Scan(&cur)
	if err == nil && cur == phase {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fail("record pr phase", repo, err)
	}
	stmts := []struct {
		q    string
		args []any
	}{
		{`UPDATE pr_phases SET ended_at = ? WHERE repo = ? AND number = ? AND ended_at IS NULL`, []any{formatTime(at), repo, number}},
		{`INSERT INTO pr_phases (repo, number, phase, started_at) VALUES (?, ?, ?, ?)`, []any{repo, number, phase, formatTime(at)}},
		{`DELETE FROM pr_phases WHERE COALESCE(ended_at, started_at) < ?`, []any{formatTime(at.Add(-PRPhaseKeep))}},
	}
	for _, st := range stmts {
		if _, err = tx.ExecContext(ctx, st.q, st.args...); err != nil {
			return fail("record pr phase", repo, err)
		}
	}
	return tx.Commit()
}

// PRPhases returns every kept phase of repo, by pull request then start.
func (s *Store) PRPhases(ctx context.Context, repo string) ([]PRPhase, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT number, phase, started_at, ended_at FROM pr_phases WHERE repo = ? ORDER BY number, started_at`, repo)
	if err != nil {
		return nil, fail("read pr phases", repo, err)
	}
	defer func() { _ = rows.Close() }()
	var out []PRPhase
	for rows.Next() {
		p := PRPhase{Repo: repo}
		var start string
		var end sql.NullString
		if err = rows.Scan(&p.Number, &p.Phase, &start, &end); err != nil {
			return nil, fail("read pr phases", repo, err)
		}
		if p.Start, err = time.Parse(timeLayout, start); err != nil {
			return nil, fail("read pr phases", repo, err)
		}
		if p.End, err = parseTime(end); err != nil {
			return nil, fail("read pr phases", repo, err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
