package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// AdminUser is a user as the admin API lists it: the users row plus session
// activity and the active profile image.
type AdminUser struct {
	User
	// ActiveSessions counts sessions that are neither revoked nor expired.
	ActiveSessions int64
	// LastSeenAt is the newest last_seen_at of any of the user's sessions.
	LastSeenAt sql.Null[Time]
	// AvatarID and AvatarUpdatedAt describe the active re-encoded image
	// (storage_version 2), if any.
	AvatarID        sql.NullInt64
	AvatarUpdatedAt sql.Null[Time]
}

// adminUserSelect is one query for the whole page: the session figures are
// correlated subqueries and the image is a join (a user has at most one
// active image, ux_user_images_active), so there is no query per user.
const adminUserSelect = `SELECT u.id, u.username, u.email, u.hashed_password, r.name, u.is_verified, u.created_at, u.updated_at,
	(SELECT count(*) FROM sessions s WHERE s.user_id = u.id AND ` + activeSession + `),
	(SELECT max(s.last_seen_at) FROM sessions s WHERE s.user_id = u.id),
	i.id, i.updated_at
FROM users u JOIN roles r ON r.id = u.role_id
LEFT JOIN user_images i ON i.user_id = u.id AND i.is_active = 1 AND i.storage_version = 2`

func scanAdminUser(row interface{ Scan(...any) error }) (AdminUser, error) {
	var a AdminUser
	err := row.Scan(&a.ID, &a.Username, &a.Email, &a.PasswordHash, &a.Role, &a.EmailVerified, &a.CreatedAt, &a.UpdatedAt,
		&a.ActiveSessions, &a.LastSeenAt, &a.AvatarID, &a.AvatarUpdatedAt)
	return a, err
}

// likeEscaper escapes LIKE wildcards; queries use ESCAPE '\'.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// ListAdminUsers returns a page of users ordered by ID, and how many users
// match. search, if not empty, is a case-insensitive substring of the
// username or the email.
func ListAdminUsers(ctx context.Context, q Querier, search string, now Time, limit, offset int) ([]AdminUser, int, error) {
	where, args := `1 = 1`, []any{}
	if search != "" {
		pat := "%" + likeEscaper.Replace(strings.ToLower(search)) + "%"
		where = `(lower(u.username) LIKE ? ESCAPE '\' OR lower(coalesce(u.email, '')) LIKE ? ESCAPE '\')`
		args = append(args, pat, pat)
	}
	var total int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM users u WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count users: %w", err)
	}
	rows, err := q.QueryContext(ctx, adminUserSelect+` WHERE `+where+` ORDER BY u.id LIMIT ? OFFSET ?`,
		append([]any{now, now}, append(args, limit, offset)...)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	out := []AdminUser{}
	for rows.Next() {
		a, err := scanAdminUser(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("list users: %w", err)
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// GetAdminUser returns one user as the admin API shows it.
func GetAdminUser(ctx context.Context, q Querier, id int64, now Time) (AdminUser, error) {
	a, err := scanAdminUser(q.QueryRowContext(ctx, adminUserSelect+` WHERE u.id = ?`, now, now, id))
	if errors.Is(err, sql.ErrNoRows) {
		return AdminUser{}, ErrNotFound
	}
	if err != nil {
		return AdminUser{}, fmt.Errorf("load user: %w", err)
	}
	return a, nil
}

// UserOwnedTables lists every table with a foreign key to users, with the
// column, in the order DeleteUserData empties them. audit_logs is not here:
// its rows are kept and lose only the link (ON DELETE SET NULL).
//
// Several legacy foreign keys have no ON DELETE CASCADE, and a database the
// Python version created may differ from the reconstructed baseline, so
// every table is emptied explicitly instead of relying on cascades.
var UserOwnedTables = []struct{ Table, Column string }{
	{"sessions", "user_id"},
	{"refresh_tokens", "user_id"},
	{"api_keys", "user_id"},
	{"user_remote_machines", "user_id"},
	{"user_images", "user_id"},
	{"jobs", "user_id"},
}

// DismissedSettingKey is the per-user settings row of the yt-dlp update
// notice (internal/ytdlp/manager).
func DismissedSettingKey(userID int64) string {
	return "ytdlp.dismissed." + strconv.FormatInt(userID, 10)
}

// DeleteUserData deletes a user and every row that belongs to them. Audit
// rows stay; the ones the user wrote lose their user_id but keep the
// username. Run it inside a transaction.
func DeleteUserData(ctx context.Context, q Querier, userID int64) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM job_files WHERE job_id IN (SELECT id FROM jobs WHERE user_id = ?)`, userID); err != nil {
		return fmt.Errorf("delete job files: %w", err)
	}
	for _, t := range UserOwnedTables {
		// Table and column names come from the fixed list above.
		if _, err := q.ExecContext(ctx, `DELETE FROM `+t.Table+` WHERE `+t.Column+` = ?`, userID); err != nil {
			return fmt.Errorf("delete %s: %w", t.Table, err)
		}
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, DismissedSettingKey(userID)); err != nil {
		return fmt.Errorf("delete settings: %w", err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE audit_logs SET user_id = NULL WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("unlink audit log: %w", err)
	}
	return execOne(ctx, q, `DELETE FROM users WHERE id = ?`, userID)
}

// CancelUserJobs cancels every queued or running job of a user and returns
// their IDs. Jobs already moving files into a host destination can't be
// canceled and are left alone (they finish on their own shortly).
func CancelUserJobs(ctx context.Context, q Querier, userID int64, now Time) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `UPDATE jobs SET status = 'canceled', finished_at = ?
		WHERE user_id = ? AND status IN ('queued', 'running') AND stage IS NULL RETURNING id`, now, userID)
	if err != nil {
		return nil, fmt.Errorf("cancel jobs: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
