package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Session is a sessions row.
type Session struct {
	ID                int64
	UserID            int64
	UserAgent         sql.NullString
	DeviceName        sql.NullString
	DeviceOS          sql.NullString
	IPAddress         sql.NullString
	CreatedAt         Time
	LastSeenAt        Time
	IdleExpiresAt     Time
	AbsoluteExpiresAt Time
}

// NewSession holds the fields of a session to insert.
type NewSession struct {
	UserID            int64
	TokenHash         []byte
	UserAgent         string
	DeviceName        string
	DeviceOS          string
	IPAddress         string
	Now               Time
	IdleExpiresAt     Time
	AbsoluteExpiresAt Time
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// InsertSession inserts a session and returns its ID.
func InsertSession(ctx context.Context, q Querier, s NewSession) (int64, error) {
	res, err := q.ExecContext(ctx, `INSERT INTO sessions
		(user_id, token_hash, user_agent, device_name, device_os, ip_address, created_at, last_seen_at, idle_expires_at, absolute_expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.UserID, s.TokenHash, nullString(s.UserAgent), nullString(s.DeviceName), nullString(s.DeviceOS),
		nullString(s.IPAddress), s.Now, s.Now, s.IdleExpiresAt, s.AbsoluteExpiresAt)
	if err != nil {
		return 0, fmt.Errorf("insert session: %w", err)
	}
	return res.LastInsertId()
}

const sessionCols = `s.id, s.user_id, s.user_agent, s.device_name, s.device_os, s.ip_address,
	s.created_at, s.last_seen_at, s.idle_expires_at, s.absolute_expires_at`

func sessionDest(s *Session) []any {
	return []any{&s.ID, &s.UserID, &s.UserAgent, &s.DeviceName, &s.DeviceOS, &s.IPAddress,
		&s.CreatedAt, &s.LastSeenAt, &s.IdleExpiresAt, &s.AbsoluteExpiresAt}
}

// activeSession is the condition for a usable session. Timestamps compare
// as text, which works because every value uses the same fixed-width format.
const activeSession = `s.revoked_at IS NULL AND s.idle_expires_at > ? AND s.absolute_expires_at > ?`

// GetActiveSession finds the usable session with this token hash and its user.
// This is the one query the auth middleware runs per request.
func GetActiveSession(ctx context.Context, q Querier, tokenHash []byte, now Time) (Session, User, error) {
	var s Session
	var u User
	dest := append(sessionDest(&s), &u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.Role, &u.EmailVerified, &u.CreatedAt, &u.UpdatedAt)
	err := q.QueryRowContext(ctx, `SELECT `+sessionCols+`,
		u.id, u.username, u.email, u.hashed_password, r.name, u.is_verified, u.created_at, u.updated_at
		FROM sessions s JOIN users u ON u.id = s.user_id JOIN roles r ON r.id = u.role_id
		WHERE s.token_hash = ? AND `+activeSession, tokenHash, now, now).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, User{}, ErrNotFound
	}
	if err != nil {
		return Session{}, User{}, fmt.Errorf("load session: %w", err)
	}
	return s, u, nil
}

// TouchSession records activity and extends the idle expiry.
func TouchSession(ctx context.Context, q Querier, id int64, now, idleExpiresAt Time) error {
	_, err := q.ExecContext(ctx,
		`UPDATE sessions SET last_seen_at = ?, idle_expires_at = ? WHERE id = ? AND revoked_at IS NULL`,
		now, idleExpiresAt, id)
	return err
}

// ListActiveSessions returns a user's usable sessions, newest first.
func ListActiveSessions(ctx context.Context, q Querier, userID int64, now Time) ([]Session, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s
		WHERE s.user_id = ? AND `+activeSession+` ORDER BY s.created_at DESC, s.id DESC`, userID, now, now)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		if err := rows.Scan(sessionDest(&s)...); err != nil {
			return nil, fmt.Errorf("list sessions: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// RevokeSession revokes one usable session of a user. It returns ErrNotFound
// if the session doesn't exist, belongs to someone else, or is already unusable.
func RevokeSession(ctx context.Context, q Querier, userID, sessionID int64, now Time) error {
	return execOne(ctx, q, `UPDATE sessions SET revoked_at = ?
		WHERE id = ? AND user_id = ? AND revoked_at IS NULL AND idle_expires_at > ? AND absolute_expires_at > ?`,
		now, sessionID, userID, now, now)
}

// RevokeOtherSessions revokes all of a user's sessions except keepID.
func RevokeOtherSessions(ctx context.Context, q Querier, userID, keepID int64, now Time) (int64, error) {
	res, err := q.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND id != ? AND revoked_at IS NULL`, now, userID, keepID)
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	return res.RowsAffected()
}

// CountActiveSessions returns how many usable sessions a user has.
func CountActiveSessions(ctx context.Context, q Querier, userID int64, now Time) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM sessions s WHERE s.user_id = ? AND `+activeSession,
		userID, now, now).Scan(&n)
	return n, err
}

// DeleteStaleSessions removes sessions that expired, or were revoked before
// revokedBefore, and returns how many it removed.
func DeleteStaleSessions(ctx context.Context, q Querier, now, revokedBefore Time) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM sessions
		WHERE idle_expires_at <= ? OR absolute_expires_at <= ? OR (revoked_at IS NOT NULL AND revoked_at < ?)`,
		now, now, revokedBefore)
	if err != nil {
		return 0, fmt.Errorf("delete stale sessions: %w", err)
	}
	return res.RowsAffected()
}
