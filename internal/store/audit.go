package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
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
