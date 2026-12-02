package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

var ticketRe = regexp.MustCompile(`\b(?:MIT|T)-[0-9]{1,7}\b`)

// SessionTickets links each session to the first ticket (MIT-### or T-###) its prompts since
// since mention. Computed on read from the stored hook events; nothing is written. Only the
// key leaves the prompt, so the untrusted text goes no further.
func (s *Store) SessionTickets(ctx context.Context, since time.Time) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, json_extract(payload, '$.prompt') FROM events
WHERE kind = ? AND at >= ? AND json_valid(payload) AND json_extract(payload, '$.prompt') LIKE '%-%' ORDER BY at, id`,
		model.UserPromptSubmit, formatTime(since))
	if err != nil {
		return nil, fmt.Errorf("store: read session tickets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id string
		var prompt sql.NullString
		if err := rows.Scan(&id, &prompt); err != nil {
			return nil, fmt.Errorf("store: read session tickets: %w", err)
		}
		if _, seen := out[id]; !seen {
			if k := ticketRe.FindString(prompt.String); k != "" {
				out[id] = k
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read session tickets: %w", err)
	}
	return out, nil
}
