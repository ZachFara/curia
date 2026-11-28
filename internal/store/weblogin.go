package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AddWebLogin stores the hash of a one-time login link for device, valid until expires.
// Spent and expired links are dropped as it goes.
func (s *Store) AddWebLogin(ctx context.Context, device, tokenHash string, now, expires time.Time) error {
	if !validTokenHash(tokenHash) {
		return errors.New("store: add web login: malformed token hash")
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return fmt.Errorf("store: add web login: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `DELETE FROM web_logins WHERE used_at IS NOT NULL OR expires_at <= ?`, formatTime(now)); err != nil {
		return fmt.Errorf("store: add web login: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO web_logins (token_sha256, device, expires_at) VALUES (?, ?, ?)`, tokenHash, device, formatTime(expires)); err != nil {
		return fmt.Errorf("store: add web login: %w", err)
	}
	return tx.Commit()
}

// UseWebLogin spends the link whose hash is tokenHash and returns its device. It succeeds once, before
// the link expires and while the device exists; every other case is ErrBadToken itself.
func (s *Store) UseWebLogin(ctx context.Context, tokenHash string, now time.Time) (Device, error) {
	var d Device
	err := s.db.QueryRowContext(ctx, `
UPDATE web_logins SET used_at = ?
WHERE token_sha256 = ? AND used_at IS NULL AND expires_at > ?
  AND device IN (SELECT name FROM web_devices)
RETURNING device, (SELECT token_sha256 FROM web_devices WHERE name = device)`,
		formatTime(now), tokenHash, formatTime(now)).Scan(&d.Name, &d.TokenSHA256)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrBadToken
	}
	if err != nil {
		return Device{}, fmt.Errorf("store: use web login: %w", err)
	}
	return d, nil
}
