package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
)

// AuditRow is one audit_logs row. ActorID and ActorUsername fill the legacy
// user_id and username columns.
type AuditRow struct {
	Action        string
	ActorType     string
	ActorID       sql.NullInt64
	ActorUsername sql.NullString
	TargetType    sql.NullString
	TargetID      sql.NullString
	Details       map[string]any
	IPAddress     sql.NullString
	CreatedAt     Time
}

// InsertAudit appends an audit row. Call it inside the same transaction as
// the change it records.
func InsertAudit(ctx context.Context, q Querier, a AuditRow) error {
	var details sql.NullString
	if len(a.Details) > 0 {
		b, err := json.Marshal(a.Details)
		if err != nil {
			return fmt.Errorf("encode audit details: %w", err)
		}
		details = sql.NullString{String: string(b), Valid: true}
	}
	_, err := q.ExecContext(ctx, `INSERT INTO audit_logs
		(user_id, username, action, ip_address, created_at, actor_type, target_type, target_id, details)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ActorID, a.ActorUsername, a.Action, a.IPAddress, a.CreatedAt,
		a.ActorType, a.TargetType, a.TargetID, details)
	if err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}
	return nil
}

// AuditEntry is one audit_logs row as the admin API lists it.
type AuditEntry struct {
	ID            int64
	Action        string
	ActorType     string
	ActorID       sql.NullInt64
	ActorUsername sql.NullString
	TargetType    sql.NullString
	TargetID      sql.NullString
	// Details is the JSON text of the details column (NULL when the event
	// had none, and on every row the Python version wrote).
	Details sql.NullString
	// LegacyDetail is the Python version's free-form detail column.
	LegacyDetail sql.NullString
	IPAddress    sql.NullString
	CreatedAt    Time
}

// AuditFilter narrows ListAudit. Zero values match everything.
type AuditFilter struct {
	Action string
	// UserID matches events the user performed (the legacy user_id column)
	// or that were about the user (target_type 'user').
	UserID int64
}

// ListAudit returns a page of audit rows, newest first, and the number of
// rows that match f.
func ListAudit(ctx context.Context, q Querier, f AuditFilter, limit, offset int) ([]AuditEntry, int, error) {
	where, args := `1 = 1`, []any{}
	if f.Action != "" {
		where += ` AND action = ?`
		args = append(args, f.Action)
	}
	if f.UserID != 0 {
		where += ` AND (user_id = ? OR (target_type = 'user' AND target_id = ?))`
		args = append(args, f.UserID, strconv.FormatInt(f.UserID, 10))
	}
	var total int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM audit_logs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count audit log: %w", err)
	}
	rows, err := q.QueryContext(ctx, `SELECT id, action, actor_type, user_id, username, target_type, target_id,
			details, detail, ip_address, created_at
		FROM audit_logs WHERE `+where+` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list audit log: %w", err)
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.Action, &e.ActorType, &e.ActorID, &e.ActorUsername, &e.TargetType, &e.TargetID,
			&e.Details, &e.LegacyDetail, &e.IPAddress, &e.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("read audit log: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("read audit log: %w", err)
	}
	return out, total, nil
}
