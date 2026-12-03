// Package storetest builds test databases.
package storetest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"

	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// Legacy account credentials in the database built by NewLegacyDB.
const (
	LegacyAdmin         = "admin"
	LegacyAdminPassword = "Legacy-Admin-Pass1"
	LegacyUser          = "bob"
	LegacyUserPassword  = "Bob-Legacy-Pass1"
)

// LegacyHash hashes pw the way the Python backend did:
// bcrypt(base64(sha256(pw))), written with the "$2b$" prefix Python's bcrypt uses.
func LegacyHash(t testing.TB, pw string) string {
	t.Helper()
	d := sha256.Sum256([]byte(pw))
	h, err := bcrypt.GenerateFromPassword([]byte(base64.StdEncoding.EncodeToString(d[:])), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(h), "$2a$", "$2b$", 1)
}

// NewLegacyDB creates a database file shaped like one the Python backend left
// at alembic revision alembicVersion. Like the Python backend, it writes with
// foreign keys off, and it adds orphaned rows the way deleted users left them.
func NewLegacyDB(t testing.TB, alembicVersion string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path) // no pragmas: foreign keys stay off
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	baseline, err := store.LegacyBaselineSQL()
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("legacy fixture: %v\n%s", err, q)
		}
	}
	exec(baseline)
	exec(`CREATE TABLE alembic_version (version_num VARCHAR(32) NOT NULL, CONSTRAINT alembic_version_pkc PRIMARY KEY (version_num))`)
	exec(`INSERT INTO alembic_version (version_num) VALUES (?)`, alembicVersion)
	exec(`INSERT INTO roles (id, name, description) VALUES (1, 'admin', 'Administrator role'), (2, 'user', 'Default user role')`)

	// SQLAlchemy wrote naive UTC timestamps with microseconds.
	const ts = "2026-01-05 10:00:00.123456"
	exec(`INSERT INTO users (id, username, email, hashed_password, role_id, created_at, updated_at, is_verified, totp_enabled)
		VALUES (1, ?, 'admin@example.com', ?, 1, ?, ?, 1, 0)`, LegacyAdmin, LegacyHash(t, LegacyAdminPassword), ts, ts)
	exec(`INSERT INTO users (id, username, email, hashed_password, role_id, created_at, updated_at, is_verified, totp_enabled)
		VALUES (2, ?, NULL, ?, 2, ?, ?, 0, 0)`, LegacyUser, LegacyHash(t, LegacyUserPassword), ts, ts)

	exec(`INSERT INTO jobs (id, user_id, job_type, status, progress, created_at) VALUES (1, 2, 'download', 'finished', 100, ?)`, ts)
	// Unfinished jobs: one for a remote machine (can't run any more), one local.
	exec(`INSERT INTO jobs (id, user_id, job_type, status, progress, created_at, destination_type) VALUES (3, 2, 'download', 'queued', 0, ?, 'remote')`, ts)
	exec(`INSERT INTO jobs (id, user_id, job_type, status, progress, created_at, destination_type) VALUES (4, 2, 'download', 'queued', 0, ?, 'local')`, ts)
	exec(`INSERT INTO refresh_tokens (id, user_id, token_hash, expires_at, revoked, created_at) VALUES (1, 1, 'abc', ?, 0, ?)`, ts, ts)
	exec(`INSERT INTO audit_logs (id, user_id, username, action, created_at) VALUES (1, 1, 'admin', 'user.login', ?)`, ts)

	// Orphans of a deleted user 99 and a deleted remote machine 5.
	exec(`INSERT INTO jobs (id, user_id, job_type, status, progress, created_at) VALUES (2, 99, 'download', 'finished', 100, ?)`, ts)
	exec(`INSERT INTO refresh_tokens (id, user_id, token_hash, expires_at, revoked, created_at) VALUES (2, 99, 'def', ?, 0, ?)`, ts, ts)
	exec(`INSERT INTO audit_logs (id, user_id, username, action, created_at) VALUES (2, 99, 'gone', 'user.login', ?)`, ts)
	exec(`INSERT INTO user_remote_machines (id, user_id, remote_machine_id, created_at) VALUES (1, 2, 5, ?)`, ts)
	return path
}
