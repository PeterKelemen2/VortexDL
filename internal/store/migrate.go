package store

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// LegacyAlembicHead is the last alembic revision of the Python backend, as
// alembic writes it to alembic_version (the migration's revision id, not its
// number). The Go baseline migration reproduces exactly this schema.
const LegacyAlembicHead = "0014_add_jobs_user_status_index"

// ErrLegacySchemaOutdated means the database was created by the Python backend
// but isn't at its final revision, so the Go baseline doesn't describe it.
var ErrLegacySchemaOutdated = errors.New("database is from an older version of the Python backend")

// MigrationResult describes one applied migration.
type MigrationResult struct {
	Version  int64
	Name     string
	Duration time.Duration
}

// MigrationState describes one known migration and whether it has been applied.
type MigrationState struct {
	Version   int64
	Name      string
	Applied   bool
	AppliedAt time.Time
}

// The migration history is kept in goose's table and format, because goose
// applied the migrations until 2026-12. Databases it migrated stay correct,
// and an older build can still read the history.
const (
	versionTable       = "goose_db_version"
	createVersionTable = `CREATE TABLE goose_db_version (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		version_id INTEGER NOT NULL,
		is_applied INTEGER NOT NULL,
		tstamp TIMESTAMP DEFAULT (datetime('now'))
	)`
	insertVersion = `INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`
)

// upMarker starts the SQL of a migration. The text before it is comments.
const upMarker = "-- +goose Up"

type migration struct {
	version int64
	name    string // file name without .sql
	up      string // the SQL after upMarker
}

// migrations reads the embedded migrations, ordered by version. Each file is
// NNNNN_name.sql with one upMarker line; there are no down migrations.
func migrations() ([]migration, error) {
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, e := range entries {
		file := e.Name()
		num, _, ok := strings.Cut(file, "_")
		version, err := strconv.ParseInt(num, 10, 64)
		if !ok || err != nil || version < 1 {
			return nil, fmt.Errorf("migration %s: name must start with a version number and '_'", file)
		}
		b, err := migrationFiles.ReadFile("migrations/" + file)
		if err != nil {
			return nil, err
		}
		_, up, ok := strings.Cut(string(b), upMarker+"\n")
		if !ok {
			return nil, fmt.Errorf("migration %s: no %q line", file, upMarker)
		}
		if strings.Contains(up, "-- +goose") {
			return nil, fmt.Errorf("migration %s: only one %q line is supported", file, upMarker)
		}
		out = append(out, migration{version: version, name: migrationName(file), up: up})
	}
	slices.SortFunc(out, func(a, b migration) int { return cmp.Compare(a.version, b.version) })
	for i := 1; i < len(out); i++ {
		if out[i].version == out[i-1].version {
			return nil, fmt.Errorf("migrations %s and %s have the same version", out[i-1].name, out[i].name)
		}
	}
	return out, nil
}

// Migrate applies all pending migrations, then checks that no row breaks a
// foreign key. Each migration runs in its own write transaction, together
// with its history row, so another process that migrates at the same time
// waits for the lock and then skips what this one applied.
func (s *Store) Migrate(ctx context.Context) ([]MigrationResult, error) {
	if err := s.checkLegacy(ctx); err != nil {
		return nil, err
	}
	ms, err := migrations()
	if err != nil {
		return nil, err
	}
	err = s.WriteTx(ctx, func(tx *sql.Tx) error {
		exists, err := versionTableExists(ctx, tx)
		if err != nil || exists {
			return err
		}
		if _, err := tx.ExecContext(ctx, createVersionTable); err != nil {
			return err
		}
		// goose's marker for "no migration applied yet".
		_, err = tx.ExecContext(ctx, insertVersion, 0)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("migrate: create %s: %w", versionTable, err)
	}
	var out []MigrationResult
	for _, m := range ms {
		start := time.Now()
		ran := false
		err := s.WriteTx(ctx, func(tx *sql.Tx) error {
			applied, err := appliedVersions(ctx, tx)
			if err != nil {
				return err
			}
			if _, ok := applied[m.version]; ok {
				return nil
			}
			if _, err := tx.ExecContext(ctx, m.up); err != nil {
				return err
			}
			ran = true
			_, err = tx.ExecContext(ctx, insertVersion, m.version)
			return err
		})
		if err != nil {
			return out, fmt.Errorf("migrate: %s: %w", m.name, err)
		}
		if ran {
			out = append(out, MigrationResult{Version: m.version, Name: m.name, Duration: time.Since(start)})
		}
	}
	if err := s.checkForeignKeys(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// MigrationStatus lists every known migration and whether it is applied.
func (s *Store) MigrationStatus(ctx context.Context) ([]MigrationState, error) {
	ms, err := migrations()
	if err != nil {
		return nil, err
	}
	applied, err := appliedVersions(ctx, s.R)
	if err != nil {
		return nil, fmt.Errorf("migration status: %w", err)
	}
	out := make([]MigrationState, 0, len(ms))
	for _, m := range ms {
		at, ok := applied[m.version]
		out = append(out, MigrationState{Version: m.version, Name: m.name, Applied: ok, AppliedAt: at})
	}
	return out, nil
}

// HasPendingMigrations reports whether Migrate would change the schema.
func (s *Store) HasPendingMigrations(ctx context.Context) (bool, error) {
	ms, err := migrations()
	if err != nil {
		return false, err
	}
	applied, err := appliedVersions(ctx, s.R)
	if err != nil {
		return false, fmt.Errorf("migration status: %w", err)
	}
	for _, m := range ms {
		if _, ok := applied[m.version]; !ok {
			return true, nil
		}
	}
	return false, nil
}

func versionTableExists(ctx context.Context, q Querier) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, versionTable).Scan(&n)
	return n > 0, err
}

// appliedVersions returns when each applied migration was applied. Rows are
// read in the order they were written: goose's down migrations deleted the
// row (or, in older versions, added one with is_applied = 0).
func appliedVersions(ctx context.Context, q Querier) (map[int64]time.Time, error) {
	applied := map[int64]time.Time{}
	if exists, err := versionTableExists(ctx, q); err != nil || !exists {
		return applied, err
	}
	rows, err := q.QueryContext(ctx, `SELECT version_id, is_applied, tstamp FROM goose_db_version ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var version int64
		var isApplied bool
		var at sql.Null[Time]
		if err := rows.Scan(&version, &isApplied, &at); err != nil {
			return nil, err
		}
		if isApplied {
			applied[version] = at.V.Time
		} else {
			delete(applied, version)
		}
	}
	return applied, rows.Err()
}

// checkLegacy refuses a Python-era database that isn't at the final alembic
// revision. Upgrading the Python backend first (it migrates on start) fixes it.
func (s *Store) checkLegacy(ctx context.Context) error {
	var n int
	err := s.W.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'alembic_version'`).Scan(&n)
	if err != nil {
		return fmt.Errorf("inspect database: %w", err)
	}
	if n == 0 {
		return nil
	}
	var version string
	err = s.W.QueryRowContext(ctx, `SELECT version_num FROM alembic_version LIMIT 1`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		version = "(none)"
	} else if err != nil {
		return fmt.Errorf("read alembic version: %w", err)
	}
	if version != LegacyAlembicHead {
		return fmt.Errorf("%w: it is at alembic revision %s, the Go backend needs %s. "+
			"Start the latest Python release once so it migrates, then try again",
			ErrLegacySchemaOutdated, version, LegacyAlembicHead)
	}
	return nil
}

func (s *Store) checkForeignKeys(ctx context.Context) error {
	rows, err := s.W.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("foreign key check: %w", err)
	}
	defer rows.Close()
	broken := map[string]int{}
	for rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fkid int
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return fmt.Errorf("foreign key check: %w", err)
		}
		broken[table+" -> "+parent]++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("foreign key check: %w", err)
	}
	if len(broken) == 0 {
		return nil
	}
	parts := make([]string, 0, len(broken))
	for k, v := range broken {
		parts = append(parts, fmt.Sprintf("%s (%d rows)", k, v))
	}
	return fmt.Errorf("database has rows that break foreign keys: %s", strings.Join(parts, ", "))
}

// LegacyBaselineSQL returns the legacy-schema migration. Tests use it to build
// databases shaped like ones the Python backend created.
func LegacyBaselineSQL() (string, error) {
	b, err := migrationFiles.ReadFile("migrations/00001_legacy_baseline.sql")
	return string(b), err
}

func migrationName(p string) string {
	return strings.TrimSuffix(path.Base(p), ".sql")
}
