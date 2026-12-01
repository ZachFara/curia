package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

// LastSkillRun returns when session sessionID last ran skill name: a Skill
// tool call whose input.skill is name (or "plugin:name"), or a typed prompt
// "/name" alone or followed by a space. ok is false when it never did. It
// reads the raw payloads of events already stored; nothing is written.
func (s *Store) LastSkillRun(ctx context.Context, sessionID, name string) (at time.Time, ok bool, err error) {
	var v sql.NullString
	err = s.db.QueryRowContext(ctx, `SELECT max(at) FROM events WHERE session_id = ?1 AND json_valid(payload) AND (
  (kind = ?2 AND json_extract(payload, '$.tool_name') = 'Skill' AND (json_extract(payload, '$.tool_input.skill') = ?4
     OR substr(json_extract(payload, '$.tool_input.skill'), -length(?4) - 1) = ':' || ?4))
  OR (kind = ?3 AND (json_extract(payload, '$.prompt') = '/' || ?4
     OR substr(json_extract(payload, '$.prompt'), 1, length(?4) + 2) = '/' || ?4 || ' ')))`,
		sessionID, model.PreToolUse, model.UserPromptSubmit, name).Scan(&v)
	if err == nil && v.Valid {
		at, err = parseTime(v)
		ok = err == nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: read skill run: %w", err)
	}
	return at, ok, nil
}
