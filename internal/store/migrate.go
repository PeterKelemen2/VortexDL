package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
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

func (s *Store) migrator() (*goose.Provider, error) {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	return goose.NewProvider(goose.DialectSQLite3, s.W, sub, goose.WithDisableGlobalRegistry(true))
}

// Migrate applies all pending migrations, then checks that no row breaks a
// foreign key.
func (s *Store) Migrate(ctx context.Context) ([]MigrationResult, error) {
	if err := s.checkLegacy(ctx); err != nil {
		return nil, err
	}
	p, err := s.migrator()
	if err != nil {
		return nil, err
	}
	results, err := p.Up(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	out := make([]MigrationResult, 0, len(results))
	for _, r := range results {
		out = append(out, MigrationResult{
			Version:  r.Source.Version,
			Name:     migrationName(r.Source.Path),
			Duration: r.Duration,
		})
	}
	if err := s.checkForeignKeys(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// MigrationStatus lists every known migration and whether it is applied.
func (s *Store) MigrationStatus(ctx context.Context) ([]MigrationState, error) {
	p, err := s.migrator()
	if err != nil {
		return nil, err
	}
	st, err := p.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("migration status: %w", err)
	}
	out := make([]MigrationState, 0, len(st))
	for _, m := range st {
		out = append(out, MigrationState{
			Version:   m.Source.Version,
			Name:      migrationName(m.Source.Path),
			Applied:   m.State == goose.StateApplied,
			AppliedAt: m.AppliedAt,
		})
	}
	return out, nil
}

// HasPendingMigrations reports whether Migrate would change the schema.
func (s *Store) HasPendingMigrations(ctx context.Context) (bool, error) {
	p, err := s.migrator()
	if err != nil {
		return false, err
	}
	return p.HasPending(ctx)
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
