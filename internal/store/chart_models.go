package store

import (
	"context"
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// SessionEfforts is each session's effort level: sessions.effort where Curia
// set it, else the level the hook payloads of tool calls since carry (older and
// terminal sessions leave the column empty). A session with neither is absent.
func (s *Store) SessionEfforts(ctx context.Context, since time.Time) (map[string]string, error) {
	out := map[string]string{}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{
			`SELECT session_id, max(json_extract(payload, '$.effort.level')) FROM events
		  WHERE kind = ? AND at >= ? AND json_valid(payload) AND json_type(payload, '$.effort.level') = 'text' GROUP BY session_id`,
			[]any{model.PreToolUse, formatTime(since)},
		},
		{`SELECT id, effort FROM sessions WHERE effort != ''`, nil}, // the column wins
	} {
		if err := s.readEfforts(ctx, out, q.sql, q.args...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SkillUse is one Skill call (Name is the skill) or one file edit (Name is
// the path, at most 200 bytes) by a session.
type SkillUse struct {
	Session, Tool, Name string
}

// SkillUses lists the Skill, Edit, Write and MultiEdit calls since the given
// time, which the activity events leave out (they keep only Bash commands).
func (s *Store) SkillUses(ctx context.Context, since time.Time) ([]SkillUse, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, tool, name FROM (
  SELECT session_id, json_extract(payload, '$.tool_name') AS tool,
         substr(COALESCE(json_extract(payload, '$.tool_input.skill'), json_extract(payload, '$.tool_input.file_path'), ''), 1, 200) AS name
  FROM events WHERE kind = ? AND at >= ? AND json_valid(payload)) WHERE tool IN ('Skill', 'Edit', 'Write', 'MultiEdit') AND name != ''`,
		model.PreToolUse, formatTime(since))
	if err != nil {
		return nil, fmt.Errorf("store: skill uses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []SkillUse
	for rows.Next() {
		var u SkillUse
		if err = rows.Scan(&u.Session, &u.Tool, &u.Name); err != nil {
			return nil, fmt.Errorf("store: skill uses: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) readEfforts(ctx context.Context, out map[string]string, query string, args ...any) error {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("store: session efforts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, e string
		if err = rows.Scan(&id, &e); err != nil {
			return fmt.Errorf("store: session efforts: %w", err)
		}
		out[id] = e
	}
	return rows.Err()
}
