// Package config reads settings from environment variables.
//
// Any variable can instead be read from a file by setting NAME_FILE to its
// path (the Docker secrets convention). Setting both NAME and NAME_FILE is an
// error. One trailing newline is stripped from file contents.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
)

// Config holds the phase 1 settings. Later phases add their own fields.
type Config struct {
	// DatabasePath is the SQLite file.
	DatabasePath string
	// ListenAddr is the HTTP listen address, host:port.
	ListenAddr string
	LogLevel   slog.Level
	// LogFormat is "json" or "text".
	LogFormat string
	// MigrateOnStart applies pending migrations when `serve` starts.
	MigrateOnStart bool
	Bootstrap      BootstrapAdmin
	// Warnings are non-fatal problems to log once the logger exists.
	Warnings []string
}

// BootstrapAdmin is the optional initial admin account from INITIAL_ADMIN_*.
type BootstrapAdmin struct {
	Username string
	Email    string
	Password string
}

// Enabled reports whether any INITIAL_ADMIN_* variable is set.
func (b BootstrapAdmin) Enabled() bool {
	return b.Username != "" || b.Email != "" || b.Password != ""
}

// Validate checks that the bootstrap settings are complete.
func (b BootstrapAdmin) Validate() error {
	if !b.Enabled() {
		return nil
	}
	if b.Username == "" || b.Password == "" {
		return errors.New("INITIAL_ADMIN_USERNAME and INITIAL_ADMIN_PASSWORD_FILE (or INITIAL_ADMIN_PASSWORD) must both be set to create the initial admin")
	}
	return nil
}

// DefaultDatabasePath matches the Python backend's default, so an existing
// data volume is picked up without extra settings.
const DefaultDatabasePath = "/app/data/app.db"

// Load reads the configuration through getenv (os.Getenv in production).
func Load(getenv func(string) string) (Config, error) {
	r := reader{getenv: getenv}
	c := Config{
		ListenAddr:     r.str("LISTEN_ADDR", ":8080"),
		LogFormat:      strings.ToLower(r.str("LOG_FORMAT", "json")),
		MigrateOnStart: r.boolean("MIGRATE_ON_START", true),
	}

	c.DatabasePath = r.str("DATABASE_PATH", "")
	if c.DatabasePath == "" {
		if uri := r.str("SQLALCHEMY_DATABASE_URI", ""); uri != "" {
			p, err := pathFromSQLAlchemyURI(uri)
			if err != nil {
				r.fail(err)
			} else {
				c.DatabasePath = p
				c.Warnings = append(c.Warnings, "SQLALCHEMY_DATABASE_URI is deprecated; set DATABASE_PATH="+p+" instead")
			}
		}
	}
	if c.DatabasePath == "" {
		c.DatabasePath = DefaultDatabasePath
	}

	if _, _, err := net.SplitHostPort(c.ListenAddr); err != nil {
		r.fail(fmt.Errorf("LISTEN_ADDR %q: %w", c.ListenAddr, err))
	}
	if err := c.LogLevel.UnmarshalText([]byte(r.str("LOG_LEVEL", "info"))); err != nil {
		r.fail(fmt.Errorf("LOG_LEVEL: %w", err))
	}
	if c.LogFormat != "json" && c.LogFormat != "text" {
		r.fail(fmt.Errorf("LOG_FORMAT must be json or text, got %q", c.LogFormat))
	}

	c.Bootstrap = BootstrapAdmin{
		Username: r.str("INITIAL_ADMIN_USERNAME", ""),
		Email:    r.str("INITIAL_ADMIN_EMAIL", ""),
		Password: r.str("INITIAL_ADMIN_PASSWORD", ""),
	}
	if getenv("INITIAL_ADMIN_PASSWORD") != "" {
		c.Warnings = append(c.Warnings,
			"INITIAL_ADMIN_PASSWORD is deprecated because environment variables are easy to leak; use INITIAL_ADMIN_PASSWORD_FILE")
	}
	if getenv("ADMIN_BOOTSTRAP_FORCE_ELEVATE_EXISTING") != "" {
		c.Warnings = append(c.Warnings,
			"ADMIN_BOOTSTRAP_FORCE_ELEVATE_EXISTING is no longer supported; promote a user with `vortexdl user set-role`")
	}

	return c, errors.Join(r.errs...)
}

type reader struct {
	getenv func(string) string
	errs   []error
}

func (r *reader) fail(err error) { r.errs = append(r.errs, err) }

// str returns NAME, or the contents of the file named by NAME_FILE, or def.
func (r *reader) str(name, def string) string {
	v := r.getenv(name)
	file := r.getenv(name + "_FILE")
	if v != "" && file != "" {
		r.fail(fmt.Errorf("set either %s or %s_FILE, not both", name, name))
		return def
	}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			r.fail(fmt.Errorf("%s_FILE: %w", name, err))
			return def
		}
		s := string(b)
		s = strings.TrimSuffix(s, "\n")
		s = strings.TrimSuffix(s, "\r")
		return s
	}
	if v == "" {
		return def
	}
	return v
}

func (r *reader) boolean(name string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(r.str(name, "")))
	switch v {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	r.fail(fmt.Errorf("%s must be true or false, got %q", name, v))
	return def
}

// pathFromSQLAlchemyURI accepts the Python backend's SQLite URLs, for example
// sqlite+aiosqlite:////app/data/app.db (absolute) or sqlite:///./app.db (relative).
func pathFromSQLAlchemyURI(uri string) (string, error) {
	for _, prefix := range []string{"sqlite+aiosqlite:///", "sqlite:///"} {
		if rest, ok := strings.CutPrefix(uri, prefix); ok && rest != "" {
			return rest, nil
		}
	}
	return "", fmt.Errorf("SQLALCHEMY_DATABASE_URI %q is not a SQLite file URL; set DATABASE_PATH instead", uri)
}
