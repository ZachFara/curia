package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/usage"
)

// ActivityEvents returns the stored hook events at or after since that F27
// activity time reads, per session in order. sessionID "" means every
// session. The tool name and the first 200 characters of a Bash command
// come out of the raw payload (a payload that is not JSON gives neither),
// for a PreToolUse only; the command is returned for classification and
// never stored again. For background commands it also reads, typed and
// bounded, the call's run_in_background and tool_use_id, the PostToolUse's
// backgroundTaskId, a Stop's background_tasks ids, and the first 400 bytes
// of a prompt (a task notification names its id there). Nothing is written.
func (s *Store) ActivityEvents(ctx context.Context, since time.Time, sessionID string) (map[string][]usage.ActivityEvent, error) {
	c := &s.activity
	c.mu.Lock()
	defer c.mu.Unlock()
	var minID int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(min(id), 0) FROM events`).Scan(&minID); err != nil {
		return nil, fmt.Errorf("store: read activity events: %w", err)
	}
	// An earlier since than the cache holds, or a prune (the oldest id moved), starts it over.
	if !c.loaded || since.Before(c.since) || minID > c.minID {
		c.rows, c.lastID, c.since, c.minID, c.loaded = nil, 0, since, minID, true
	}
	if err := s.readActivityEvents(ctx, c); err != nil {
		c.loaded = false
		return nil, err
	}
	out := map[string][]usage.ActivityEvent{}
	for _, r := range c.rows {
		if (sessionID == "" || r.session == sessionID) && !r.ev.At.Before(since) {
			out[r.session] = append(out[r.session], r.ev)
		}
	}
	return out, nil
}

// activityCache is the extracted events a Store has read so far: rows with
// id above lastID are still to read. shortcut: it only grows until a prune
// moves the oldest id, then it is read again.
type activityCache struct {
	mu     sync.Mutex
	loaded bool
	since  time.Time
	minID  int64
	lastID int64
	rows   []activityRow
}

type activityRow struct {
	session string
	ev      usage.ActivityEvent
}

// readActivityEvents appends to c the events newer than c.lastID and not before c.since.
func (s *Store) readActivityEvents(ctx context.Context, c *activityCache) error {
	// p is the payload when it is JSON, else NULL (every json_ call on NULL
	// is NULL). Every field is typed and bounded here: a hostile value of
	// another type or length reads as absent.
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, kind, at,
  CASE WHEN kind = ?1 THEN json_extract(p, '$.tool_name') END,
  CASE WHEN kind = ?1 THEN substr(json_extract(p, '$.tool_input.command'), 1, 200) END,
  CASE WHEN kind = ?1 AND json_type(p, '$.tool_input.run_in_background') = 'true' THEN 1 ELSE 0 END,
  CASE WHEN kind IN (?1, ?2, ?10) AND json_type(p, '$.tool_use_id') = 'text' AND length(json_extract(p, '$.tool_use_id')) <= 100
       THEN json_extract(p, '$.tool_use_id') END,
  CASE WHEN kind = ?2 AND json_type(p, '$.tool_response.backgroundTaskId') = 'text' AND length(json_extract(p, '$.tool_response.backgroundTaskId')) <= 64
       THEN json_extract(p, '$.tool_response.backgroundTaskId') END,
  CASE WHEN kind = ?3 AND json_type(p, '$.background_tasks') = 'array' THEN
       COALESCE((SELECT group_concat(id, char(31)) FROM (
         SELECT json_extract(j.value, '$.id') AS id FROM json_each(p, '$.background_tasks') j
         WHERE j.type = 'object' AND json_type(j.value, '$.id') = 'text' AND length(json_extract(j.value, '$.id')) <= 64 LIMIT 64)), '') END,
  CASE WHEN kind = ?4 AND json_type(p, '$.prompt') = 'text' THEN substr(json_extract(p, '$.prompt'), 1, 400) END,
  CASE WHEN kind = ?11 OR (kind = ?10 AND COALESCE(json_extract(p, '$.reason'), '') NOT LIKE 'Exit code %') OR (kind = ?2 AND json_type(p, '$.tool_response.interrupted') = 'true') THEN 1 ELSE 0 END,
  CASE WHEN json_type(p, '$.agent_id') = 'text' AND length(json_extract(p, '$.agent_id')) <= 64 THEN json_extract(p, '$.agent_id') END,
  COALESCE(CASE WHEN kind = ?7 AND json_type(p, '$.notification_type') = 'text' THEN substr(json_extract(p, '$.notification_type'), 1, 40) END, CASE WHEN kind = ?10 AND json_type(p, '$.reason') = 'text' THEN substr(json_extract(p, '$.reason'), 1, 100) END),
  id
FROM (SELECT session_id, kind, at, id, CASE WHEN json_valid(payload) THEN payload END AS p FROM events
      WHERE id > ?9 AND at >= ?5 AND kind IN (?6, ?4, ?1, ?2, ?7, ?3, ?8, ?10, ?11))
ORDER BY id`,
		model.PreToolUse, model.PostToolUse, model.Stop, model.UserPromptSubmit, formatTime(c.since),
		model.SessionStart, model.Notification, model.SessionEnd, c.lastID,
		model.PostToolUseFailure, model.StopFailure)
	if err != nil {
		return fmt.Errorf("store: read activity events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, kind, at string
		var rowID int64
		var tool, cmd, use, task, listed, prompt any
		var bg, intr int
		var agent, note any
		if err = rows.Scan(&id, &kind, &at, &tool, &cmd, &bg, &use, &task, &listed, &prompt, &intr, &agent, &note, &rowID); err != nil {
			return fmt.Errorf("store: read activity events: %w", err)
		}
		t, perr := time.Parse(timeLayout, at)
		if perr != nil {
			return fmt.Errorf("store: read activity events: %w", perr)
		}
		ev := usage.ActivityEvent{Kind: model.EventKind(kind), At: t, Background: bg == 1, Interrupted: intr == 1}
		ev.Tool, _ = tool.(string)
		ev.Command, _ = cmd.(string)
		ev.ToolUseID, _ = use.(string)
		ev.TaskID, _ = task.(string)
		ev.Prompt, _ = prompt.(string)
		ev.Agent, _ = agent.(string)
		ev.Note, _ = note.(string)
		if l, ok := listed.(string); ok {
			ev.HasList = true
			if l != "" {
				ev.Listed = strings.Split(l, "\x1f")
			}
		}
		c.rows, c.lastID = append(c.rows, activityRow{id, ev}), rowID
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("store: read activity events: %w", err)
	}
	return nil
}

// ActivityAsks returns each session's blocking decisions and pending reviews
// that were open at or after since, as spans (a zero end is still open):
// the time its turn-end wait is a wait on a decision or a review.
func (s *Store) ActivityAsks(ctx context.Context, since time.Time) (map[string][]usage.Span, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT session_id, ?1, created_at, CASE WHEN status = 'open' THEN NULL ELSE COALESCE(answered_at, closed_at, created_at) END
FROM decisions WHERE mode = 'blocking' AND session_id != '' AND (status = 'open' OR COALESCE(answered_at, closed_at, created_at) >= ?3)
UNION ALL
SELECT session_id, ?2, created_at, CASE WHEN status = 'pending' THEN NULL ELSE COALESCE(closed_at, updated_at) END
FROM reviews WHERE session_id != '' AND (status = 'pending' OR COALESCE(closed_at, updated_at) >= ?3)`,
		usage.WaitDecision, usage.WaitReview, formatTime(since))
	if err != nil {
		return nil, fmt.Errorf("store: read asks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]usage.Span{}
	for rows.Next() {
		var id, why, started string
		var ended sql.NullString
		if err = rows.Scan(&id, &why, &started, &ended); err != nil {
			return nil, fmt.Errorf("store: read asks: %w", err)
		}
		sp := usage.Span{Why: why}
		if sp.Start, err = parseTime(sql.NullString{String: started, Valid: true}); err == nil {
			sp.End, err = parseTime(ended)
		}
		if err != nil {
			return nil, fmt.Errorf("store: read asks: %w", err)
		}
		out[id] = append(out[id], sp)
	}
	return out, rows.Err()
}

// ActivitySubagents returns each session's sub-agent runs that are running
// or ended at or after since, as spans (a running one has a zero end): the
// time its turn-end wait is a wait on a task (F27).
func (s *Store) ActivitySubagents(ctx context.Context, since time.Time) (map[string][]usage.Span, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, started_at, ended_at FROM subagents
WHERE state = 'running' OR ended_at >= ?`, formatTime(since))
	if err != nil {
		return nil, fmt.Errorf("store: read sub-agent spans: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]usage.Span{}
	for rows.Next() {
		var id, started string
		var ended sql.NullString
		if err = rows.Scan(&id, &started, &ended); err != nil {
			return nil, fmt.Errorf("store: read sub-agent spans: %w", err)
		}
		var sp usage.Span
		if sp.Start, err = parseTime(sql.NullString{String: started, Valid: true}); err == nil {
			sp.End, err = parseTime(ended)
		}
		if err != nil {
			return nil, fmt.Errorf("store: read sub-agent spans: %w", err)
		}
		out[id] = append(out[id], sp)
	}
	return out, rows.Err()
}
