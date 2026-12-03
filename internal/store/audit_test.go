package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/store"
)

func TestListAudit(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "audit.db"))
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var alice, bob int64
	for _, u := range []struct {
		name string
		id   *int64
	}{{"alice", &alice}, {"bob", &bob}} {
		id, err := store.InsertUser(ctx, st.W, store.NewUser{Username: u.name, PasswordHash: "x", Role: store.RoleUser, Now: store.NewTime(base)})
		if err != nil {
			t.Fatal(err)
		}
		*u.id = id
	}
	str := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	id := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	itoa := func(n int64) string { return strconv.FormatInt(n, 10) }

	// A row the Python version wrote: legacy columns only.
	if _, err := st.W.ExecContext(ctx, `INSERT INTO audit_logs (user_id, username, action, detail, ip_address, created_at)
		VALUES (?, 'alice', 'user.api_key_created', 'name=cli, prefix=vdl_ab', '10.0.0.1', ?)`, alice, store.NewTime(base)); err != nil {
		t.Fatal(err)
	}
	rows := []store.AuditRow{
		// 2: alice acts on herself, one minute later.
		{Action: "user.login", ActorType: "user", ActorID: id(alice), ActorUsername: str("alice"),
			TargetType: str("user"), TargetID: str(itoa(alice)), Details: map[string]any{"session_id": 7}, CreatedAt: store.NewTime(base.Add(time.Minute))},
		// 3: the CLI acts on bob, same instant as 2 (the ID breaks the tie).
		{Action: "admin.user_role_changed", ActorType: "cli",
			TargetType: str("user"), TargetID: str(itoa(bob)), CreatedAt: store.NewTime(base.Add(time.Minute))},
		// 4: bob acts on a job whose ID equals alice's user ID: not about alice.
		{Action: "job.completed_to_destination", ActorType: "user", ActorID: id(bob), ActorUsername: str("bob"),
			TargetType: str("job"), TargetID: str(itoa(alice)), CreatedAt: store.NewTime(base.Add(2 * time.Minute))},
		// 5: written earlier than everything else but inserted last.
		{Action: "user.login", ActorType: "user", ActorID: id(bob), ActorUsername: str("bob"),
			TargetType: str("user"), TargetID: str(itoa(bob)), CreatedAt: store.NewTime(base.Add(-time.Hour))},
	}
	for _, r := range rows {
		if err := store.InsertAudit(ctx, st.W, r); err != nil {
			t.Fatal(err)
		}
	}

	ids := func(es []store.AuditEntry) []int64 {
		out := make([]int64, len(es))
		for i, e := range es {
			out[i] = e.ID
		}
		return out
	}
	for _, tc := range []struct {
		name          string
		f             store.AuditFilter
		limit, offset int
		want          []int64
		total         int
	}{
		{"all, newest first", store.AuditFilter{}, 50, 0, []int64{4, 3, 2, 1, 5}, 5},
		{"page 2", store.AuditFilter{}, 2, 2, []int64{2, 1}, 5},
		{"past the end", store.AuditFilter{}, 2, 10, []int64{}, 5},
		{"action", store.AuditFilter{Action: "user.login"}, 50, 0, []int64{2, 5}, 2},
		{"alice as actor or target", store.AuditFilter{UserID: alice}, 50, 0, []int64{2, 1}, 2},
		{"bob as actor or target", store.AuditFilter{UserID: bob}, 50, 0, []int64{4, 3, 5}, 3},
		{"both filters", store.AuditFilter{UserID: bob, Action: "user.login"}, 50, 0, []int64{5}, 1},
		{"no match", store.AuditFilter{Action: "user.logout"}, 50, 0, []int64{}, 0},
	} {
		got, total, err := store.ListAudit(ctx, st.R, tc.f, tc.limit, tc.offset)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if total != tc.total || len(got) != len(tc.want) {
			t.Errorf("%s: %v (total %d), want %v (total %d)", tc.name, ids(got), total, tc.want, tc.total)
			continue
		}
		for i := range got {
			if got[i].ID != tc.want[i] {
				t.Errorf("%s: %v, want %v", tc.name, ids(got), tc.want)
				break
			}
		}
	}

	all, _, err := store.ListAudit(ctx, st.R, store.AuditFilter{}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]store.AuditEntry{}
	for _, e := range all {
		byID[e.ID] = e
	}
	legacy := byID[1]
	if legacy.Action != "user.api_key_created" || legacy.ActorType != "user" || legacy.ActorID != id(alice) ||
		legacy.ActorUsername != str("alice") || legacy.TargetType.Valid || legacy.TargetID.Valid || legacy.Details.Valid ||
		legacy.LegacyDetail != str("name=cli, prefix=vdl_ab") || legacy.IPAddress != str("10.0.0.1") || !legacy.CreatedAt.Equal(base) {
		t.Errorf("legacy row: %+v", legacy)
	}
	login := byID[2]
	if login.Details != str(`{"session_id":7}`) || login.LegacyDetail.Valid || login.TargetType != str("user") ||
		login.TargetID != str(itoa(alice)) || login.IPAddress.Valid || !login.CreatedAt.Equal(base.Add(time.Minute)) {
		t.Errorf("login row: %+v", login)
	}
	if cli := byID[3]; cli.ActorType != "cli" || cli.ActorID.Valid || cli.ActorUsername.Valid {
		t.Errorf("cli row: %+v", cli)
	}
}
