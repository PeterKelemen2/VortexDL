// Package store owns the SQLite database: opening it with the right settings,
// migrating it, and the queries the rest of the app runs.
//
// There are two connection pools on the same file:
//   - W, a single connection for all writes. Transactions on it start with
//     BEGIN IMMEDIATE, so a write transaction takes the write lock up front
//     and never fails halfway with SQLITE_BUSY on upgrade.
//   - R, a few query-only connections for reads. In WAL mode readers never
//     block the writer and the writer never blocks readers.
//
// Other processes (the CLI while the server runs) are serialised by SQLite's
// own locking plus busy_timeout.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/mattn/go-sqlite3"
)

// DriverName is the database/sql driver the store uses. Build with the
// libsqlite3 tag to link the system SQLite instead of compiling the copy
// bundled with the driver (see the Makefile).
const DriverName = "sqlite3"

// BusyTimeoutMillis is how long a statement waits for a lock held by another
// connection or process before failing with SQLITE_BUSY.
const BusyTimeoutMillis = 5000

const readerPoolSize = 4

// ErrNotFound is returned by single-row lookups that match nothing.
var ErrNotFound = errors.New("not found")

// Store holds the writer and reader pools for one database file.
type Store struct {
	W    *sql.DB
	R    *sql.DB
	Path string
}

// Querier is satisfied by *sql.DB, *sql.Tx and *sql.Conn, so query helpers
// can run inside or outside a transaction.
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Open opens (and creates, if missing) the database at path. The parent
// directory must already exist, so a typo in DATABASE_PATH fails loudly
// instead of creating a database somewhere unexpected.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("database path is empty")
	}
	if strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("database path %q must not contain '?' or '#'", path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	dir := filepath.Dir(abs)
	if fi, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("database directory %s: %w", dir, err)
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("database directory %s is not a directory", dir)
	}

	w, err := sql.Open(DriverName, dsn(abs, false))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxLifetime(0)
	w.SetConnMaxIdleTime(0)
	// The writer connects first: it creates the file and switches it to WAL,
	// which is a persistent property of the file that readers then inherit.
	if err := w.PingContext(ctx); err != nil {
		w.Close()
		return nil, fmt.Errorf("open database %s: %w", abs, err)
	}

	r, err := sql.Open(DriverName, dsn(abs, true))
	if err != nil {
		w.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	r.SetMaxOpenConns(readerPoolSize)
	r.SetMaxIdleConns(readerPoolSize)
	if err := r.PingContext(ctx); err != nil {
		w.Close()
		r.Close()
		return nil, fmt.Errorf("open database %s for reading: %w", abs, err)
	}

	return &Store{W: w, R: r, Path: abs}, nil
}

func dsn(path string, readOnly bool) string {
	q := url.Values{}
	q.Set("_busy_timeout", fmt.Sprint(BusyTimeoutMillis))
	q.Set("_foreign_keys", "1")
	if readOnly {
		q.Set("_query_only", "1")
	} else {
		q.Set("_journal_mode", "WAL")
		q.Set("_synchronous", "NORMAL")
		q.Set("_txlock", "immediate")
	}
	return path + "?" + q.Encode()
}

// Close closes both pools.
func (s *Store) Close() error {
	return errors.Join(s.R.Close(), s.W.Close())
}

// Ping checks that the database can answer a query.
func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.R.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

// WriteTx runs fn in a write transaction (BEGIN IMMEDIATE) and commits it if
// fn returns nil. Do slow work such as password hashing before calling
// WriteTx: the write lock is held for the whole of fn.
func (s *Store) WriteTx(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// IsBusy reports whether err means another connection or process held the
// database lock for longer than BusyTimeoutMillis.
func IsBusy(err error) bool {
	var se sqlite3.Error
	if !errors.As(err, &se) {
		return false
	}
	return se.Code == sqlite3.ErrBusy || se.Code == sqlite3.ErrLocked
}

// IsUniqueViolation reports whether err is a UNIQUE or PRIMARY KEY constraint failure.
func IsUniqueViolation(err error) bool {
	var se sqlite3.Error
	if !errors.As(err, &se) {
		return false
	}
	return se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey
}
