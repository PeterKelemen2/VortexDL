package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.DatabasePath != DefaultDatabasePath || c.ListenAddr != ":8080" || c.LogLevel != slog.LevelInfo ||
		c.LogFormat != "json" || !c.MigrateOnStart || c.Bootstrap.Enabled() {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestSQLAlchemyURICompat(t *testing.T) {
	c, err := Load(env(map[string]string{"SQLALCHEMY_DATABASE_URI": "sqlite+aiosqlite:////app/data/app.db"}))
	if err != nil || c.DatabasePath != "/app/data/app.db" || len(c.Warnings) != 1 {
		t.Fatalf("got %q, warnings %v, err %v", c.DatabasePath, c.Warnings, err)
	}
	c, _ = Load(env(map[string]string{"SQLALCHEMY_DATABASE_URI": "sqlite:///./app.db", "DATABASE_PATH": "/x.db"}))
	if c.DatabasePath != "/x.db" {
		t.Fatalf("DATABASE_PATH should win, got %q", c.DatabasePath)
	}
	if _, err := Load(env(map[string]string{"SQLALCHEMY_DATABASE_URI": "postgresql://h/db"})); err == nil {
		t.Fatal("non-SQLite URI accepted")
	}
}

func TestFileSecrets(t *testing.T) {
	f := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(f, []byte("from-a-secret-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(env(map[string]string{"INITIAL_ADMIN_USERNAME": "admin", "INITIAL_ADMIN_PASSWORD_FILE": f}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Bootstrap.Password != "from-a-secret-file" || c.Bootstrap.Validate() != nil || len(c.Warnings) != 0 {
		t.Fatalf("bootstrap %+v warnings %v", c.Bootstrap, c.Warnings)
	}

	_, err = Load(env(map[string]string{"INITIAL_ADMIN_PASSWORD": "x", "INITIAL_ADMIN_PASSWORD_FILE": f}))
	if err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("both NAME and NAME_FILE: %v", err)
	}
	_, err = Load(env(map[string]string{"INITIAL_ADMIN_PASSWORD_FILE": "/does/not/exist"}))
	if err == nil {
		t.Fatal("missing secret file accepted")
	}

	c, _ = Load(env(map[string]string{"INITIAL_ADMIN_USERNAME": "admin", "INITIAL_ADMIN_PASSWORD": "plain-env-password"}))
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "deprecated") {
		t.Fatalf("plain INITIAL_ADMIN_PASSWORD should warn, got %v", c.Warnings)
	}
}

func TestBootstrapValidation(t *testing.T) {
	c, _ := Load(env(map[string]string{"INITIAL_ADMIN_EMAIL": "a@b.c"}))
	if c.Bootstrap.Validate() == nil {
		t.Fatal("incomplete bootstrap accepted")
	}
}

func TestInvalidValues(t *testing.T) {
	for k, v := range map[string]string{
		"LISTEN_ADDR":      "8080",
		"LOG_LEVEL":        "loud",
		"LOG_FORMAT":       "xml",
		"MIGRATE_ON_START": "maybe",
	} {
		if _, err := Load(env(map[string]string{k: v})); err == nil {
			t.Errorf("%s=%q accepted", k, v)
		}
	}
}
