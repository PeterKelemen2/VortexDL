package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/store/storetest"
)

func open(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func count(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.R.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func TestFreshDatabaseMigrates(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "fresh.db"))

	applied, err := st.Migrate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 8 {
		t.Fatalf("applied %d migrations, want 8", len(applied))
	}
	if n := count(t, st, `SELECT count(*) FROM roles WHERE name IN ('admin','user')`); n != 2 {
		t.Fatalf("roles seeded: %d, want 2", n)
	}
	if n := count(t, st, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='sessions'`); n != 1 {
		t.Fatal("sessions table missing")
	}

	again, err := st.Migrate(ctx)
	if err != nil || len(again) != 0 {
		t.Fatalf("second Migrate: applied=%d err=%v, want 0 and nil", len(again), err)
	}
	pending, err := st.HasPendingMigrations(ctx)
	if err != nil || pending {
		t.Fatalf("HasPendingMigrations = %v, %v", pending, err)
	}
}

// The history stays in goose's table and format, so databases that goose
// migrated keep working, and an older build that still uses goose reads the
// history the migrator writes.
func TestMigrationHistoryKeepsGooseFormat(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "h.db"))
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := st.R.QueryContext(ctx, `SELECT version_id, is_applied, typeof(tstamp) FROM goose_db_version ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for rows.Next() {
		var v, applied int64
		var tstampType string
		if err := rows.Scan(&v, &applied, &tstampType); err != nil {
			t.Fatal(err)
		}
		if applied != 1 || tstampType != "text" {
			t.Fatalf("version %d: is_applied = %d, tstamp is %s; want 1 and text", v, applied, tstampType)
		}
		got = append(got, v)
	}
	rows.Close()
	if fmt.Sprint(got) != "[0 1 2 3 4 5 6 7 8]" {
		t.Fatalf("history versions = %v, want goose's 0 row, then 1..8", got)
	}

	states, err := st.MigrationStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range states {
		if !m.Applied || time.Since(m.AppliedAt) > time.Hour || time.Since(m.AppliedAt) < -time.Minute {
			t.Fatalf("status of %s = applied %v at %v", m.Name, m.Applied, m.AppliedAt)
		}
	}

	// Older goose versions recorded a down migration as a row with
	// is_applied = 0; the latest row for a version decides.
	if _, err := st.W.ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (8, 0)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := st.HasPendingMigrations(ctx); err != nil || !pending {
		t.Fatalf("after a down row for 8: HasPendingMigrations = %v, %v; want true", pending, err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (8, 1)`); err != nil {
		t.Fatal(err)
	}
	if pending, err := st.HasPendingMigrations(ctx); err != nil || pending {
		t.Fatalf("after 8 is applied again: HasPendingMigrations = %v, %v; want false", pending, err)
	}
}

func TestPragmas(t *testing.T) {
	st := open(t, filepath.Join(t.TempDir(), "p.db"))
	ctx := context.Background()
	var mode string
	if err := st.W.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v; want wal", mode, err)
	}
	for name, db := range map[string]*sql.DB{"writer": st.W, "reader": st.R} {
		var fk int
		if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
			t.Fatalf("%s foreign_keys = %d, %v; want 1", name, fk, err)
		}
	}
	if _, err := st.R.ExecContext(ctx, `CREATE TABLE x (id INTEGER)`); err == nil {
		t.Fatal("reader pool accepted a write; want query_only")
	}
}

func TestLegacyDatabaseKeepsDataAndLosesOrphans(t *testing.T) {
	ctx := context.Background()
	st := open(t, storetest.NewLegacyDB(t, "0014_add_jobs_user_status_index"))

	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	u, err := store.GetUserByUsername(ctx, st.R, storetest.LegacyAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != store.RoleAdmin || u.Username != storetest.LegacyAdmin {
		t.Fatalf("legacy admin read back wrong: %+v", u)
	}
	// The legacy email column is no longer read, but it is kept as it was.
	var email string
	if err := st.R.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, u.ID).Scan(&email); err != nil || email != "admin@example.com" {
		t.Fatalf("legacy email column: %q, %v", email, err)
	}
	want := time.Date(2026, 1, 5, 10, 0, 0, 123456000, time.UTC)
	if !u.CreatedAt.Equal(want) {
		t.Fatalf("legacy created_at = %v, want %v", u.CreatedAt, want)
	}

	checks := []struct {
		query string
		want  int
	}{
		{`SELECT count(*) FROM users`, 2},
		{`SELECT count(*) FROM jobs`, 3}, // orphan job removed
		{`SELECT count(*) FROM jobs WHERE id = 3 AND status = 'failed' AND error_code = 'destination_unavailable' AND finished_at LIKE '____-__-__ __:__:__.______'`, 1}, // remote job can't run
		{`SELECT count(*) FROM jobs WHERE id = 4 AND status = 'queued' AND destination = 'device'`, 1},                                                                   // local job runs as a device download
		{`SELECT count(*) FROM refresh_tokens`, 1},                                         // orphan token removed
		{`SELECT count(*) FROM user_remote_machines`, 0},                                   // machine 5 never existed
		{`SELECT count(*) FROM audit_logs`, 2},                                             // audit rows survive...
		{`SELECT count(*) FROM audit_logs WHERE user_id IS NULL AND username = 'gone'`, 1}, // ...with the actor unlinked
		{`SELECT count(*) FROM audit_logs WHERE actor_type = 'user'`, 2},                   // new column defaulted
	}
	for _, c := range checks {
		if got := count(t, st, c.query); got != c.want {
			t.Errorf("%s = %d, want %d", c.query, got, c.want)
		}
	}
}

func TestOutdatedLegacyDatabaseIsRefused(t *testing.T) {
	st := open(t, storetest.NewLegacyDB(t, "0013_add_jobs_destination"))
	_, err := st.Migrate(context.Background())
	if !errors.Is(err, store.ErrLegacySchemaOutdated) {
		t.Fatalf("Migrate on revision 0013: err = %v, want ErrLegacySchemaOutdated", err)
	}
	if n := count(t, st, `SELECT count(*) FROM sqlite_master WHERE name='goose_db_version'`); n != 0 {
		t.Fatal("refused database was modified")
	}
}

func TestOpenRequiresExistingDirectory(t *testing.T) {
	_, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "missing", "x.db"))
	if err == nil {
		t.Fatal("Open succeeded in a directory that doesn't exist")
	}
}

func TestTimeRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := open(t, filepath.Join(t.TempDir(), "t.db"))
	if _, err := st.W.ExecContext(ctx, `CREATE TABLE ts (a DATETIME NOT NULL, b DATETIME)`); err != nil {
		t.Fatal(err)
	}
	in := store.NewTime(time.Date(2026, 12, 3, 18, 4, 5, 123456789, time.FixedZone("CET", 3600)))
	if _, err := st.W.ExecContext(ctx, `INSERT INTO ts (a, b) VALUES (?, NULL)`, in); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := st.R.QueryRowContext(ctx, `SELECT CAST(a AS TEXT) FROM ts`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != "2026-12-03 17:04:05.123456" {
		t.Fatalf("stored %q, want the legacy naive-UTC microsecond format", raw)
	}
	var out store.Time
	var null sql.Null[store.Time]
	if err := st.R.QueryRowContext(ctx, `SELECT a, b FROM ts`).Scan(&out, &null); err != nil {
		t.Fatal(err)
	}
	if !out.Equal(in.Time) || null.Valid {
		t.Fatalf("read back %v (null valid=%v), want %v", out, null.Valid, in)
	}
}
