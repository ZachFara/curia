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

// SessionPermMode is how app session id answers prompts: "ask" (also for an unknown session), "edits" or "all".
func (s *Store) SessionPermMode(ctx context.Context, id string) (string, error) {
	var m string
	err := s.db.QueryRowContext(ctx, `SELECT perm_mode FROM sessions WHERE id = ?`, id).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) {
		return "ask", nil
	}
	if err != nil {
		return "ask", fmt.Errorf("store: session perm mode: %w", err)
	}
	return m, nil
}

// SetSessionPermMode sets the mode of session id to ask, edits or all.
func (s *Store) SetSessionPermMode(ctx context.Context, id, mode string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET perm_mode = ? WHERE id = ?`, mode, id); err != nil {
		return fmt.Errorf("store: set perm mode of %s: %w", id, err)
	}
	return nil
}

// AllowPendingAppPermissions allows every pending prompt of a session.
func (s *Store) AllowPendingAppPermissions(ctx context.Context, sessionID string, now time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE app_permissions SET status = 'allow', answered_at = ?
		WHERE session_id = ? AND status = 'pending'`, formatTime(now), sessionID); err != nil {
		return fmt.Errorf("store: allow pending app permissions: %w", err)
	}
	return nil
}

// AppPermWait is an answered app-session prompt: how long the owner took.
type AppPermWait struct {
	ID, SessionID, Tool, Status string
	Asked, Answered             time.Time
}

// AppPermWaits lists the prompts asked at or after since that the owner (or a timeout) answered.
func (s *Store) AppPermWaits(ctx context.Context, since time.Time) ([]AppPermWait, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, session_id, tool_name, status, created_at, answered_at FROM app_permissions
		WHERE status != 'pending' AND answered_at IS NOT NULL AND created_at >= ? ORDER BY id`, formatTime(since))
	if err != nil {
		return nil, fmt.Errorf("store: app permission waits: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []AppPermWait
	for rows.Next() {
		var p AppPermWait
		var id int64
		var asked, answered sql.NullString
		if err = rows.Scan(&id, &p.SessionID, &p.Tool, &p.Status, &asked, &answered); err != nil {
			return nil, fmt.Errorf("store: scan app permission wait: %w", err)
		}
		p.ID = fmt.Sprint(id)
		if p.Asked, err = parseTime(asked); err == nil {
			p.Answered, err = parseTime(answered)
		}
		if err != nil {
			return nil, fmt.Errorf("store: scan app permission wait: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AppPermissionsSince lists the prompts of app sessions asked at or after since, newest first (at most 20000).
func (s *Store) AppPermissionsSince(ctx context.Context, since time.Time) ([]AppPermission, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+appPermCols+` FROM app_permissions WHERE created_at >= ? ORDER BY created_at DESC, id DESC LIMIT 20000`, sinceText(since))
	if err != nil {
		return nil, fmt.Errorf("store: app permissions since: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []AppPermission
	for rows.Next() {
		p, err := scanAppPermission(rows)
		if err != nil {
			return nil, fmt.Errorf("store: app permissions since: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
