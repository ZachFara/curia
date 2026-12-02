package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/sanitize"
)

// Retention audit for the Charts section (2026-12-01): what is pruned, and when.
//
//	events           7 days (cmd/curia mcp.go mcpPruneAge, Store.PruneEvents, run when `curia mcp` starts).
//	                 Past 7 days only day_rollups has the activity, prompts, notifications and failures.
//	sessions         never pruned (no DELETE anywhere): model, effort, repo, task_id, state, times stay.
//	cost_samples     CostKeep 24h, except each session's newest sample (the CostSince baseline), kept
//	                 BaselineKeep 8d; at most CostMaxRows 200k. Not a history: use sessions.cost_usd.
//	usage_samples    UsageKeep 8d, each window's newest kept; at most UsageMaxRows 50k. Plan-limit
//	                 windows past 8 days are gone.
//	resource_samples ResourceKeep 24h, at most ResourceMaxRows 100k (PruneResources, monitor, every minute).
//	pr_phases        PRPhaseKeep 30d (pruned on each RecordPRPhase).
//	config_revisions newest ConfigRevisionsKeep 200 plus every baseline (PruneHistory, monitor).
//	permission_events 30d; auto_spawn_runs 90d; schedule_runs 90d (PruneHistory, monitor).
//	subagents, tasks, reviews, decisions, messages, away_runs, app_permissions, schedules: never pruned.
//	day_rollups      never pruned: one small row per active session-day.
//
// Not a rollup column: sub-agent starts come from subagents (durable), the rest from events.

// DayRollup is one session's day (UTC) of what the Charts read from hook events.
type DayRollup struct {
	Day       time.Time // midnight UTC
	SessionID string
	// Repo, Model, TaskID and Kind (the task type of the branch) are copied from the session for filtering.
	Repo, Model, TaskID, Kind string
	// Seconds is agent time by usage activity class (usage.ClassifyActivity: the session's own, not its sub-agents').
	Seconds map[string]int
	// WaitPermission is the part of "waiting on me" seconds that was a permission prompt.
	WaitPermission int
	// ToolCalls counts PreToolUse; FailedCalls PostToolUseFailure; FailingCommands the distinct Bash
	// commands (200 chars) among those; Interrupts the interrupted calls and failed turns.
	ToolCalls, FailedCalls, FailingCommands, Interrupts int
	// OwnerPrompts are the prompts the owner typed (not system turns); PermissionPrompts and IdlePrompts
	// the Notification events of those types; SubagentsStarted the sub-agent rows that started that day.
	OwnerPrompts, PermissionPrompts, IdlePrompts, SubagentsStarted int
	// CostUSD is what the session spent that day.
	CostUSD float64
}

// Bounds of the untrusted text a rollup row keeps, in runes.
const (
	maxRollupText    = 300 // repo, task id
	maxRollupName    = 64  // model, kind, activity class
	maxRollupClasses = 32
	rollupDay        = "2006-01-02"
)

// RollupKey names a (day, session) pair in the maps SubagentStarts returns.
func RollupKey(day time.Time, sessionID string) string {
	return day.UTC().Format(rollupDay) + "/" + sessionID
}

// Conflict clauses of writeRollups: a stored (day, session) row is replaced, or only its cost is filled in.
const (
	rollupInsert = `
INSERT INTO day_rollups (day, session_id, repo, model, task_id, kind, seconds, wait_permission_s, tool_calls, failed_calls,
  failing_commands, interrupts, owner_prompts, permission_prompts, idle_prompts, subagents_started, cost_usd)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (day, session_id) `
	rollupReplace = `DO UPDATE SET repo = excluded.repo, model = excluded.model, task_id = excluded.task_id,
  kind = excluded.kind, seconds = excluded.seconds, wait_permission_s = excluded.wait_permission_s,
  tool_calls = excluded.tool_calls, failed_calls = excluded.failed_calls, failing_commands = excluded.failing_commands,
  interrupts = excluded.interrupts, owner_prompts = excluded.owner_prompts, permission_prompts = excluded.permission_prompts,
  idle_prompts = excluded.idle_prompts, subagents_started = excluded.subagents_started, cost_usd = excluded.cost_usd`
	rollupFillCost = `DO UPDATE SET cost_usd = excluded.cost_usd WHERE day_rollups.cost_usd = 0`
)

// UpsertRollups writes the rows in one transaction, replacing a stored (day, session) row: running it
// again with the same rows changes nothing.
func (s *Store) UpsertRollups(ctx context.Context, rows []DayRollup) error {
	return s.writeRollups(ctx, rows, rollupInsert+rollupReplace)
}

// BackfillRollups adds the rows whose (day, session) is not stored yet and, on a stored row that has no
// cost yet, sets only the cost. Measured rows are never replaced, so running it again changes nothing.
func (s *Store) BackfillRollups(ctx context.Context, rows []DayRollup) error {
	return s.writeRollups(ctx, rows, rollupInsert+rollupFillCost)
}

func (s *Store) writeRollups(ctx context.Context, rows []DayRollup, stmt string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: write rollups: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range rows {
		secs := map[string]int{}
		for c, n := range r.Seconds {
			if len(secs) < maxRollupClasses {
				secs[sanitize.Line(c, maxRollupName)] += n
			}
		}
		js, _ := json.Marshal(secs) // a map of ints always marshals
		if _, err = tx.ExecContext(ctx, stmt,
			r.Day.UTC().Format(rollupDay), r.SessionID, sanitize.Line(r.Repo, maxRollupText),
			sanitize.Line(r.Model, maxRollupName), sanitize.Line(r.TaskID, maxRollupText), sanitize.Line(r.Kind, maxRollupName), string(js),
			r.WaitPermission, r.ToolCalls, r.FailedCalls, r.FailingCommands, r.Interrupts,
			r.OwnerPrompts, r.PermissionPrompts, r.IdlePrompts, r.SubagentsStarted, r.CostUSD); err != nil {
			return fmt.Errorf("store: write rollups: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: write rollups: commit: %w", err)
	}
	return nil
}

// Rollups returns the stored days from the UTC date of since up to, not including, the UTC date of until
// (today's partial day is the caller's to compute live), by day then session.
func (s *Store) Rollups(ctx context.Context, since, until time.Time) ([]DayRollup, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT day, session_id, repo, model, task_id, kind, seconds, wait_permission_s, tool_calls, failed_calls, failing_commands,
  interrupts, owner_prompts, permission_prompts, idle_prompts, subagents_started, cost_usd
FROM day_rollups WHERE day >= ? AND day < ? ORDER BY day, session_id`,
		since.UTC().Format(rollupDay), until.UTC().Format(rollupDay))
	if err != nil {
		return nil, fmt.Errorf("store: read rollups: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []DayRollup
	for rows.Next() {
		var r DayRollup
		var day, secs string
		if err = rows.Scan(&day, &r.SessionID, &r.Repo, &r.Model, &r.TaskID, &r.Kind, &secs, &r.WaitPermission, &r.ToolCalls,
			&r.FailedCalls, &r.FailingCommands, &r.Interrupts, &r.OwnerPrompts, &r.PermissionPrompts, &r.IdlePrompts, &r.SubagentsStarted, &r.CostUSD); err != nil {
			return nil, fmt.Errorf("store: read rollups: %w", err)
		}
		if r.Day, err = time.Parse(rollupDay, day); err == nil {
			err = json.Unmarshal([]byte(secs), &r.Seconds)
		}
		if err != nil {
			return nil, fmt.Errorf("store: read rollups: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RollupFrom is the first UTC day to roll up: the day after the oldest event (a prune may have cut into it).
// It does not skip stored days, so a day whose events are still kept is recomputed with the current rules
// (MIT-636); a day whose events are gone is never reached, so a backfilled row there stays. ok is false
// with no events at all.
func (s *Store) RollupFrom(ctx context.Context) (from time.Time, ok bool, err error) {
	var oldest *string
	if err = s.db.QueryRowContext(ctx, `SELECT at FROM events ORDER BY id LIMIT 1`).Scan(&oldest); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return from, false, fmt.Errorf("store: rollup bounds: %w", err)
	}
	if oldest == nil {
		return from, false, nil
	}
	t, err := time.Parse(timeLayout, *oldest)
	if err != nil {
		return from, false, fmt.Errorf("store: rollup bounds: %w", err)
	}
	return t.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour), true, nil
}

// SubagentStarts counts the sub-agent rows that started in [from, to), by RollupKey.
func (s *Store) SubagentStarts(ctx context.Context, from, to time.Time) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT substr(started_at, 1, 10), session_id, count(*) FROM subagents
WHERE started_at >= ? AND started_at < ? GROUP BY 1, 2`, formatTime(from), formatTime(to))
	if err != nil {
		return nil, fmt.Errorf("store: sub-agent starts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var day, id string
		var n int
		if err = rows.Scan(&day, &id, &n); err != nil {
			return nil, fmt.Errorf("store: sub-agent starts: %w", err)
		}
		out[day+"/"+id] = n // the same text as RollupKey
	}
	return out, rows.Err()
}
