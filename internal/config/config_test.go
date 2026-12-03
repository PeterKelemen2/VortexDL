package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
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
	_, err = Load(env(map[string]string{"SMTP_PASSWORD_FILE": "/does/not/exist"}))
	if err == nil {
		t.Fatal("missing secret file accepted")
	}
	// The bootstrap password file may be deleted once the admin exists;
	// serve decides whether it was still needed.
	c, err = Load(env(map[string]string{"INITIAL_ADMIN_USERNAME": "admin", "INITIAL_ADMIN_PASSWORD_FILE": "/does/not/exist"}))
	if err != nil || !c.Bootstrap.PasswordFileMissing || c.Bootstrap.Password != "" || c.Bootstrap.Validate() != nil {
		t.Fatalf("deleted bootstrap password file: %+v, %v", c.Bootstrap, err)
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

func TestDownloadSettings(t *testing.T) {
	c, err := Load(env(map[string]string{"DATABASE_PATH": "/data/app.db"}))
	if err != nil {
		t.Fatal(err)
	}
	d := c.Downloads
	if d.DeviceDir != "/data/device-downloads" || d.CacheDir != "/data/cache/yt-dlp" || d.Retention != 24*time.Hour ||
		d.Quota != 20<<30 || d.MinFreeBytes != 1<<30 || d.MaxFileSize != 10<<30 || d.Workers != 2 ||
		d.PlaylistMaxItems != 100 || d.AllowPrivateTargets || d.YtdlpPath != "" || d.FilenameMode != FilenameDefault ||
		c.RateLimits.Download != (Rate{20, time.Minute}) {
		t.Fatalf("defaults: %+v", d)
	}

	c, err = Load(env(map[string]string{
		"DEVICE_DOWNLOAD_DIR":            "/dl",
		"DEVICE_DOWNLOAD_RETENTION":      "0",
		"DEVICE_DOWNLOAD_QUOTA":          "0",
		"MIN_FREE_BYTES":                 "500MB",
		"DOWNLOAD_MAX_FILE_SIZE_BYTES":   "1073741824",
		"JOB_WORKER_CONCURRENCY":         "4",
		"ALLOW_PRIVATE_DOWNLOAD_TARGETS": "true",
		"FILENAME_MODE":                  "Windows",
		"DOWNLOAD_DIR":                   "/app/downloads",
	}))
	if err != nil {
		t.Fatal(err)
	}
	d = c.Downloads
	if d.DeviceDir != "/dl" || d.Retention != 0 || d.Quota != 0 || d.MinFreeBytes != 500e6 || d.MaxFileSize != 1<<30 ||
		d.Workers != 4 || !d.AllowPrivateTargets || d.FilenameMode != FilenameWindows {
		t.Fatalf("parsed: %+v", d)
	}
	if !strings.Contains(strings.Join(c.Warnings, "\n"), "DOWNLOAD_DIR is no longer used") {
		t.Fatalf("warnings: %v", c.Warnings)
	}

	for name, bad := range map[string]map[string]string{
		"workers":   {"JOB_WORKER_CONCURRENCY": "64"},
		"size":      {"DEVICE_DOWNLOAD_QUOTA": "lots"},
		"max file":  {"DOWNLOAD_MAX_FILE_SIZE": "0"},
		"retention": {"DEVICE_DOWNLOAD_RETENTION": "-1h"},
		"filenames": {"FILENAME_MODE": "dos"},
		"playlist":  {"PLAYLIST_MAX_ITEMS": "0"},
	} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("%s: %v accepted", name, bad)
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{
		"0": 0, "1024": 1024, "1K": 1 << 10, "1KiB": 1 << 10, "1kb": 1000, "20GiB": 20 << 30, "20 GB": 20e9,
		"1.5G": 3 << 29, "2T": 2 << 40, "10b": 10,
	} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-1", "1PB", "GB", "1e3", "99999999999T"} {
		if _, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) accepted", in)
		}
	}
}

func TestDestinationSettings(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	d := c.Downloads
	if d.DestinationsSet || len(d.Destinations) != 1 || d.Destinations[0] != (Destination{"Downloads", "/downloads"}) ||
		d.BrowseMaxEntries != 1000 || !d.AllowCreateFolders || d.Umask != 0o002 {
		t.Fatalf("defaults: %+v", d)
	}
	c, err = Load(env(map[string]string{
		"DESTINATIONS": "Videos=/media/videos,Music=/media/music", "BROWSE_MAX_ENTRIES": "50",
		"ALLOW_CREATE_FOLDERS": "false", "UMASK": "022",
	}))
	if err != nil {
		t.Fatal(err)
	}
	d = c.Downloads
	if !d.DestinationsSet || len(d.Destinations) != 2 || d.Destinations[1].Name != "Music" || d.BrowseMaxEntries != 50 ||
		d.AllowCreateFolders || d.Umask != 0o022 {
		t.Fatalf("parsed: %+v", d)
	}
	for _, bad := range []map[string]string{{"DESTINATIONS": "device=/x"}, {"UMASK": "9"}, {"UMASK": "1777"}, {"BROWSE_MAX_ENTRIES": "0"}} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestYtdlpSettings(t *testing.T) {
	c, err := Load(env(map[string]string{"DATABASE_PATH": "/data/app.db"}))
	if err != nil {
		t.Fatal(err)
	}
	y := c.Ytdlp
	if y.Dir != "/data/yt-dlp" || y.ReleasesURL != "https://api.github.com" || y.MaxBytes != 200<<20 ||
		y.Asset != "" || y.CheckTime != "00:00" || y.GitHubToken != "" {
		t.Fatalf("defaults: %+v", y)
	}

	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("ghp_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(env(map[string]string{
		"YTDLP_DIR":          "/opt/yt-dlp",
		"YTDLP_RELEASES_URL": "http://127.0.0.1:9999/",
		"YTDLP_MAX_BYTES":    "50MB",
		"YTDLP_ASSET":        "yt-dlp_linux_aarch64",
		"YTDLP_CHECK_TIME":   "03:30",
		"GITHUB_TOKEN_FILE":  tokenFile,
	}))
	if err != nil {
		t.Fatal(err)
	}
	y = c.Ytdlp
	if y.Dir != "/opt/yt-dlp" || y.ReleasesURL != "http://127.0.0.1:9999" || y.MaxBytes != 50e6 ||
		y.Asset != "yt-dlp_linux_aarch64" || y.CheckTime != "03:30" || y.GitHubToken != "ghp_secret" {
		t.Fatalf("parsed: %+v", y)
	}

	for name, bad := range map[string]map[string]string{
		"url":        {"YTDLP_RELEASES_URL": "ftp://example.com"},
		"no host":    {"YTDLP_RELEASES_URL": "https://"},
		"max bytes":  {"YTDLP_MAX_BYTES": "0"},
		"asset path": {"YTDLP_ASSET": "../yt-dlp"},
		"time":       {"YTDLP_CHECK_TIME": "25:00"},
		"time form":  {"YTDLP_CHECK_TIME": "3:30"},
	} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("%s: %v accepted", name, bad)
		}
	}
}

func TestAvatarSettings(t *testing.T) {
	c, err := Load(env(map[string]string{"DATABASE_PATH": "/app/data/app.db"}))
	if err != nil {
		t.Fatal(err)
	}
	a := c.Avatars
	if a.Dir != "/app/data/avatars" || a.MaxBytes != 5<<20 || a.LegacyDir != "/app/uploads" {
		t.Fatalf("defaults: %+v", a)
	}

	dirFile := filepath.Join(t.TempDir(), "dir")
	if err := os.WriteFile(dirFile, []byte("/srv/avatars\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(env(map[string]string{
		"PROFILE_IMAGE_DIR_FILE":    dirFile,
		"PROFILE_IMAGE_MAX_SIZE_MB": "8",
		"PROFILE_IMAGE_UPLOAD_DIR":  "/old/uploads",
		"PROFILE_IMAGE_URL_PATH":    "/uploads",
	}))
	if err != nil {
		t.Fatal(err)
	}
	a = c.Avatars
	if a.Dir != "/srv/avatars" || a.MaxBytes != 8<<20 || a.LegacyDir != "/old/uploads" {
		t.Fatalf("parsed: %+v", a)
	}
	if !slices.ContainsFunc(c.Warnings, func(w string) bool { return strings.HasPrefix(w, "PROFILE_IMAGE_URL_PATH") }) {
		t.Fatalf("no warning for PROFILE_IMAGE_URL_PATH: %v", c.Warnings)
	}

	for _, bad := range []string{"0", "51", "five"} {
		if _, err := Load(env(map[string]string{"PROFILE_IMAGE_MAX_SIZE_MB": bad})); err == nil {
			t.Errorf("PROFILE_IMAGE_MAX_SIZE_MB=%s accepted", bad)
		}
	}
}
