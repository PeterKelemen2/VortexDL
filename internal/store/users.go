package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Role names. The roles table holds exactly these two rows.
const (
	RoleAdmin = "admin"
	RoleUser  = "user"
)

// User is a row of users joined with its role name.
type User struct {
	ID            int64
	Username      string
	Email         sql.NullString
	PasswordHash  string
	Role          string
	EmailVerified bool
	CreatedAt     Time
	UpdatedAt     Time
}

const userSelect = `SELECT u.id, u.username, u.email, u.hashed_password, r.name, u.is_verified, u.created_at, u.updated_at
FROM users u JOIN roles r ON r.id = u.role_id`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.Role, &u.EmailVerified, &u.CreatedAt, &u.UpdatedAt)
	return u, err
}

func getUser(ctx context.Context, q Querier, where string, arg any) (User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, userSelect+" WHERE "+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("load user: %w", err)
	}
	return u, nil
}

// GetUserByUsername finds a user by exact username.
func GetUserByUsername(ctx context.Context, q Querier, username string) (User, error) {
	return getUser(ctx, q, "u.username = ?", username)
}

// GetUserByEmail finds a user by email. Emails are stored lowercase.
func GetUserByEmail(ctx context.Context, q Querier, email string) (User, error) {
	return getUser(ctx, q, "u.email = ?", email)
}

// GetUserByID finds a user by ID.
func GetUserByID(ctx context.Context, q Querier, id int64) (User, error) {
	return getUser(ctx, q, "u.id = ?", id)
}

// ListUsers returns all users ordered by ID.
func ListUsers(ctx context.Context, q Querier) ([]User, error) {
	rows, err := q.QueryContext(ctx, userSelect+" ORDER BY u.id")
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("list users: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountUsers returns the number of users.
func CountUsers(ctx context.Context, q Querier) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// CountAdmins returns the number of admins other than excludeID (0 excludes nobody).
func CountAdmins(ctx context.Context, q Querier, excludeID int64) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx,
		`SELECT count(*) FROM users u JOIN roles r ON r.id = u.role_id WHERE r.name = ? AND u.id != ?`,
		RoleAdmin, excludeID).Scan(&n)
	return n, err
}

// NewUser holds the fields of a user to insert.
type NewUser struct {
	Username      string
	Email         sql.NullString
	PasswordHash  string
	Role          string
	EmailVerified bool
	Now           Time
}

// InsertUser inserts a user and returns its ID.
func InsertUser(ctx context.Context, q Querier, u NewUser) (int64, error) {
	res, err := q.ExecContext(ctx, `INSERT INTO users
		(username, email, hashed_password, role_id, is_verified, totp_enabled, created_at, updated_at)
		VALUES (?, ?, ?, (SELECT id FROM roles WHERE name = ?), ?, 0, ?, ?)`,
		u.Username, u.Email, u.PasswordHash, u.Role, u.EmailVerified, u.Now, u.Now)
	if err != nil {
		return 0, fmt.Errorf("insert user: %w", err)
	}
	return res.LastInsertId()
}

// UpdatePasswordHash sets a user's password hash.
func UpdatePasswordHash(ctx context.Context, q Querier, userID int64, hash string, now Time) error {
	return execOne(ctx, q, `UPDATE users SET hashed_password = ?, updated_at = ? WHERE id = ?`, hash, now, userID)
}

// UpdateRole sets a user's role.
func UpdateRole(ctx context.Context, q Querier, userID int64, role string, now Time) error {
	return execOne(ctx, q,
		`UPDATE users SET role_id = (SELECT id FROM roles WHERE name = ?), updated_at = ? WHERE id = ?`,
		role, now, userID)
}

func execOne(ctx context.Context, q Querier, query string, args ...any) error {
	res, err := q.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeUserSessions revokes every active session of a user and returns how
// many were revoked.
func RevokeUserSessions(ctx context.Context, q Querier, userID int64, now Time) (int64, error) {
	res, err := q.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, now, userID)
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	return res.RowsAffected()
}
