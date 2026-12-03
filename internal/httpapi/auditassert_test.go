package httpapi

import (
	"encoding/json"
	"sync"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
)

// auditCovered holds the operationIds (api/openapi.yaml) of mutating
// endpoints whose audit row some test asserted with expectAudit. The
// coverage check in TestMain compares it with the spec.
var auditCovered sync.Map

// expectedAudit is one audit_logs row as tests see it.
type expectedAudit struct {
	ActorType string
	ActorID   int64 // 0 when no signed-in user acted
	Target    audit.Target
	Details   map[string]any
	IP        string
}

// expectAudit asserts that the newest audit row with action was written by
// actorID (0: no user) about target (zero: none), marks operationID as
// covered and returns the row for further checks.
func (s *stack) expectAudit(operationID string, action audit.Action, actorID int64, target audit.Target) expectedAudit {
	s.t.Helper()
	var r expectedAudit
	var details string
	err := s.st.R.QueryRow(`SELECT actor_type, COALESCE(user_id, 0), COALESCE(target_type, ''), COALESCE(target_id, ''),
			COALESCE(details, '{}'), COALESCE(ip_address, '')
		FROM audit_logs WHERE action = ? ORDER BY id DESC LIMIT 1`, string(action)).
		Scan(&r.ActorType, &r.ActorID, &r.Target.Type, &r.Target.ID, &details, &r.IP)
	if err != nil {
		s.t.Fatalf("%s: no %s audit row: %v", operationID, action, err)
	}
	if err := json.Unmarshal([]byte(details), &r.Details); err != nil {
		s.t.Fatalf("%s: audit details: %v", operationID, err)
	}
	if r.ActorID != actorID || r.Target != target {
		s.t.Fatalf("%s: %s audit row has actor %d, target %+v; want actor %d, target %+v",
			operationID, action, r.ActorID, r.Target, actorID, target)
	}
	auditCovered.Store(operationID, true)
	return r
}

// auditCount returns how many rows with action exist, for asserting that a
// refused request wrote none.
func (s *stack) auditCount(action audit.Action) int {
	s.t.Helper()
	var n int
	if err := s.st.R.QueryRow(`SELECT count(*) FROM audit_logs WHERE action = ?`, string(action)).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}
