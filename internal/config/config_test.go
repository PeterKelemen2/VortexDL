package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestAuthDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.RegistrationMode != RegistrationFirstUser || c.CookieSecure != "auto" || len(c.TrustedProxies) != 0 ||
		c.SessionIdleTimeout != 7*24*time.Hour || c.SessionMaxLifetime != 30*24*time.Hour ||
		c.SMTP.Enabled() || c.RequireEmailVerification || c.EmailVerificationTTL != 24*time.Hour ||
		c.PasswordResetTTL != 30*time.Minute || !c.RateLimits.Enabled || c.RateLimits.Login != (Rate{5, time.Minute}) {
		t.Fatalf("auth defaults: %+v", c)
	}
}

func TestAuthOptions(t *testing.T) {
	c, err := Load(env(map[string]string{
		"REGISTRATION_MODE":    "Open",
		"COOKIE_SECURE":        "true",
		"TRUSTED_PROXIES":      "172.16.0.0/12, 10.0.0.5 ,::1",
		"SESSION_IDLE_TIMEOUT": "2d",
		"SESSION_MAX_LIFETIME": "14d",
		"RATE_LIMIT_LOGIN":     "10/hour",
		"RATE_LIMIT_ENABLED":   "false",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.RegistrationMode != RegistrationOpen || c.CookieSecure != "true" ||
		c.SessionIdleTimeout != 48*time.Hour || c.SessionMaxLifetime != 14*24*time.Hour ||
		c.RateLimits.Login != (Rate{10, time.Hour}) || c.RateLimits.Enabled {
		t.Fatalf("parsed: %+v", c)
	}
	var got []string
	for _, p := range c.TrustedProxies {
		got = append(got, p.String())
	}
	if strings.Join(got, ",") != "172.16.0.0/12,10.0.0.5/32,::1/128" {
		t.Fatalf("TRUSTED_PROXIES: %v", got)
	}

	for name, bad := range map[string]map[string]string{
		"mode":          {"REGISTRATION_MODE": "invite"},
		"cookie":        {"COOKIE_SECURE": "maybe"},
		"proxy":         {"TRUSTED_PROXIES": "10.0.0.0/33"},
		"idle > max":    {"SESSION_IDLE_TIMEOUT": "40d"},
		"rate":          {"RATE_LIMIT_LOGIN": "5/fortnight"},
		"smtp no from":  {"SMTP_HOST": "mail", "PUBLIC_URL": "http://nas"},
		"smtp no url":   {"SMTP_HOST": "mail", "EMAIL_FROM": "a@b.c"},
		"smtp bad url":  {"SMTP_HOST": "mail", "EMAIL_FROM": "a@b.c", "PUBLIC_URL": "nas.local?x=1"},
		"smtp security": {"SMTP_HOST": "mail", "EMAIL_FROM": "a@b.c", "PUBLIC_URL": "http://nas", "SMTP_SECURITY": "ssl3"},
	} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("%s: %v accepted", name, bad)
		}
	}
}

func TestLegacyAuthNames(t *testing.T) {
	c, err := Load(env(map[string]string{
		"SECURE_COOKIES":                        "true",
		"SMTP_HOST":                             "mail.example.com",
		"SMTP_USE_SSL":                          "true",
		"EMAIL_FROM":                            "noreply@example.com",
		"FRONTEND_URL":                          "http://nas.local:5173/",
		"EMAIL_VERIFICATION_TOKEN_EXPIRE_HOURS": "48",
		"PASSWORD_RESET_TOKEN_EXPIRE_MINUTES":   "15",
		"RATE_LIMIT_LOGIN":                      "3/minute",
		"JWT_SECRET":                            "old",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.CookieSecure != "true" || c.SMTP.Security != SMTPTLS || c.SMTP.Port != 465 ||
		c.PublicURL != "http://nas.local:5173" || c.EmailVerificationTTL != 48*time.Hour ||
		c.PasswordResetTTL != 15*time.Minute || c.RateLimits.Login != (Rate{3, time.Minute}) {
		t.Fatalf("legacy names: %+v", c)
	}
	joined := strings.Join(c.Warnings, "\n")
	if !strings.Contains(joined, "FRONTEND_URL") || !strings.Contains(joined, "JWT_SECRET") {
		t.Fatalf("warnings: %v", c.Warnings)
	}

	c, _ = Load(env(map[string]string{"SMTP_HOST": "localhost", "SMTP_USE_TLS": "false", "EMAIL_FROM": "a@b.c", "PUBLIC_URL": "http://nas"}))
	if c.SMTP.Security != SMTPNone || c.SMTP.Port != 587 {
		t.Fatalf("SMTP_USE_TLS=false: %+v", c.SMTP)
	}
}
