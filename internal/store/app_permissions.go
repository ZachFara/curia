package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AppPermission is one permission prompt of an app session. Status is
// pending, allow, deny or timeout.
type AppPermission struct {
	ID                                    int64
	SessionID, ToolName, Input, ToolUseID string
	Status, Message, UpdatedInput         string
	CreatedAt                             time.Time
}

const appPermCols = `id, session_id, tool_name, input, tool_use_id, status, message, updated_input, created_at`

func scanAppPermission(r interface{ Scan(...any) error }) (AppPermission, error) {
	var p AppPermission
	var at sql.NullString
	err := r.Scan(&p.ID, &p.SessionID, &p.ToolName, &p.Input, &p.ToolUseID, &p.Status, &p.Message, &p.UpdatedInput, &at)
	if err != nil {
		return p, err
	}
	p.CreatedAt, err = parseTime(at)
	return p, err
}

// AddAppPermission stores a pending prompt and returns its id.
func (s *Store) AddAppPermission(ctx context.Context, p AppPermission, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO app_permissions (session_id, tool_name, input, tool_use_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		p.SessionID, p.ToolName, p.Input, p.ToolUseID, formatTime(now))
	if err != nil {
		return 0, fmt.Errorf("store: add app permission: %w", err)
	}
	return res.LastInsertId()
}

// GetAppPermission reads one prompt; found is false when there is none.
func (s *Store) GetAppPermission(ctx context.Context, id int64) (p AppPermission, found bool, err error) {
	p, err = scanAppPermission(s.db.QueryRowContext(ctx, `SELECT `+appPermCols+` FROM app_permissions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	if err != nil {
		return p, false, fmt.Errorf("store: get app permission: %w", err)
	}
	return p, true, nil
}

// PendingAppPermissions lists the unanswered prompts of a session (all
// sessions when sessionID is empty), oldest first.
func (s *Store) PendingAppPermissions(ctx context.Context, sessionID string) ([]AppPermission, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+appPermCols+` FROM app_permissions
		WHERE status = 'pending' AND (? = '' OR session_id = ?) ORDER BY id LIMIT 200`, sessionID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("store: pending app permissions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []AppPermission
	for rows.Next() {
		p, err := scanAppPermission(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan app permission: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AnswerAppPermission records the answer (status allow, deny or timeout) of a
// pending prompt; false when it was already answered. updatedInput is the
// JSON that replaces the tool input on allow, "" for the original.
func (s *Store) AnswerAppPermission(ctx context.Context, id int64, status, message, updatedInput string, now time.Time) (bool, error) {
	if status != "allow" && status != "deny" && status != "timeout" {
		return false, fmt.Errorf("store: answer app permission: bad status %q", status)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE app_permissions SET status = ?, message = ?, updated_input = ?, answered_at = ?
		WHERE id = ? AND status = 'pending'`, status, message, updatedInput, formatTime(now), id)
	if err != nil {
		return false, fmt.Errorf("store: answer app permission: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
