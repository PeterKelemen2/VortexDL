// Package config reads settings from environment variables.
//
// Any variable can instead be read from a file by setting NAME_FILE to its
// path (the Docker secrets convention). Setting both NAME and NAME_FILE is an
// error. One trailing newline is stripped from file contents.
//
// Where the Python backend had a setting with the same meaning, its variable
// name is kept, so an existing .env keeps working.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds all settings.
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

	// PublicURL is the address users open in the browser, for links in
	// emails. Required when SMTP is configured.
	PublicURL string

	// RegistrationMode is first-user, open or disabled.
	RegistrationMode string
	// CookieSecure is auto, true or false.
	CookieSecure string
	// TrustedProxies are the reverse proxies whose X-Forwarded-For and
	// X-Forwarded-Proto headers are believed.
	TrustedProxies     []netip.Prefix
	SessionIdleTimeout time.Duration
	SessionMaxLifetime time.Duration

	SMTP                     SMTP
	RequireEmailVerification bool
	EmailVerificationTTL     time.Duration
	PasswordResetTTL         time.Duration

	RateLimits RateLimits

	Downloads Downloads
	Ytdlp     Ytdlp
	Avatars   Avatars

	// Warnings are non-fatal problems to log once the logger exists.
	Warnings []string
}

// Registration modes.
const (
	RegistrationFirstUser = "first-user"
	RegistrationOpen      = "open"
	RegistrationDisabled  = "disabled"
)

// BootstrapAdmin is the optional initial admin account from INITIAL_ADMIN_*.
type BootstrapAdmin struct {
	Username string
	Email    string
	Password string
	// PasswordFileMissing is set when INITIAL_ADMIN_PASSWORD_FILE names a
	// file that doesn't exist. Admins often delete it once the account
	// exists, so this only matters while no admin exists yet; `serve`
	// checks that, and other commands ignore the bootstrap settings.
	PasswordFileMissing bool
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
	if b.Username == "" || b.Password == "" && !b.PasswordFileMissing {
		return errors.New("INITIAL_ADMIN_USERNAME and INITIAL_ADMIN_PASSWORD_FILE (or INITIAL_ADMIN_PASSWORD) must both be set to create the initial admin")
	}
	return nil
}

// SMTP security modes.
const (
	SMTPStartTLS = "starttls"
	SMTPTLS      = "tls"
	SMTPNone     = "none"
)

// SMTP configures outgoing email. Email features are off when Host is empty.
type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	// Security is starttls, tls (implicit TLS, usually port 465) or none.
	Security string
	From     string
	FromName string
	Timeout  time.Duration
}

// Enabled reports whether email can be sent.
func (s SMTP) Enabled() bool { return s.Host != "" }

// Rate is "Count requests per Per".
type Rate struct {
	Count int
	Per   time.Duration
}

// RateLimits are the per-IP limits on unauthenticated endpoints, plus the
// per-user limit on new download jobs.
type RateLimits struct {
	Enabled           bool
	Login             Rate
	Register          Rate
	PasswordReset     Rate
	EmailVerification Rate
	Download          Rate
}

// Filename modes.
const (
	FilenameDefault = "default"
	FilenameWindows = "windows"
)

// Downloads configures the job queue, yt-dlp and the device download area.
type Downloads struct {
	// DeviceDir holds each user's finished files until the browser fetches
	// them, plus the staging folders of running device jobs.
	DeviceDir string
	// Retention is how long device files are kept after the job finishes.
	// Zero keeps them until the user deletes the job.
	Retention time.Duration
	// Quota caps the bytes one user may leave waiting. Zero means no limit.
	Quota int64
	// MinFreeBytes is the free space a job needs before it starts.
	MinFreeBytes int64
	// MaxFileSize is passed to yt-dlp as --max-filesize.
	MaxFileSize int64
	// Workers is the number of jobs that run at the same time.
	Workers int
	// PlaylistMaxItems caps the entries downloaded from one playlist.
	PlaylistMaxItems int
	// AllowPrivateTargets lets yt-dlp reach loopback and LAN addresses.
	AllowPrivateTargets bool
	// YtdlpPath, when set, is used as is (the version manager is off).
	YtdlpPath string
	// FFmpegPath is passed to yt-dlp as --ffmpeg-location when set.
	FFmpegPath string
	// CacheDir is yt-dlp's cache (signature functions and similar).
	CacheDir string
	// FilenameMode is default or windows (--windows-filenames).
	FilenameMode string

	// Destinations are the host folders admins can save to, in DESTINATIONS
	// order. DestinationsSet is false when DESTINATIONS wasn't set and the
	// default (Downloads=/downloads) applies.
	Destinations    []Destination
	DestinationsSet bool
	// BrowseMaxEntries caps the folders one browse request lists.
	BrowseMaxEntries int
	// AllowCreateFolders lets admins create subfolders from the UI.
	AllowCreateFolders bool
	// Umask is applied to the process (files written into destinations).
	Umask int
}

// Ytdlp configures the yt-dlp version manager (plan §3.10). It is off
// when Downloads.YtdlpPath is set.
type Ytdlp struct {
	// Dir holds the installed versions (YTDLP_DIR).
	Dir string
	// ReleasesURL is GitHub's API (YTDLP_RELEASES_URL; for tests and mirrors).
	ReleasesURL string
	// MaxBytes caps one binary download (YTDLP_MAX_BYTES).
	MaxBytes int64
	// Asset overrides the CPU-based choice of release asset (YTDLP_ASSET).
	Asset string
	// CheckTime is the nightly update check, "HH:MM" local time.
	CheckTime string
	// GitHubToken raises GitHub's API rate limit.
	GitHubToken string
}

// Destination is a named host folder.
type Destination struct {
	Name string
	Path string
}

// DefaultDestinations is used when DESTINATIONS isn't set.
var DefaultDestinations = []Destination{{Name: "Downloads", Path: "/downloads"}}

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
				c.warn("SQLALCHEMY_DATABASE_URI is deprecated; set DATABASE_PATH=" + p + " instead")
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
	}
	if f := getenv("INITIAL_ADMIN_PASSWORD_FILE"); f != "" && getenv("INITIAL_ADMIN_PASSWORD") == "" {
		if _, err := os.Stat(f); errors.Is(err, fs.ErrNotExist) {
			c.Bootstrap.PasswordFileMissing = true
		}
	}
	if !c.Bootstrap.PasswordFileMissing {
		c.Bootstrap.Password = r.str("INITIAL_ADMIN_PASSWORD", "")
	}
	if getenv("INITIAL_ADMIN_PASSWORD") != "" {
		c.warn("INITIAL_ADMIN_PASSWORD is deprecated because environment variables are easy to leak; use INITIAL_ADMIN_PASSWORD_FILE")
	}
	if getenv("ADMIN_BOOTSTRAP_FORCE_ELEVATE_EXISTING") != "" {
		c.warn("ADMIN_BOOTSTRAP_FORCE_ELEVATE_EXISTING is no longer supported; promote a user with `vortexdl user set-role`")
	}

	c.loadAuth(&r)
	c.loadEmail(&r)
	c.loadRateLimits(&r)
	c.loadDownloads(&r)
	c.loadYtdlp(&r)
	c.loadAvatars(&r)

	for _, name := range []string{"JWT_SECRET", "JWT_ISSUER", "JWT_AUDIENCE", "JWT_ALGORITHM", "COOKIE_SAMESITE", "CORS_ORIGINS", "RATE_LIMIT_REFRESH",
		"REMOTE_SECRET_KEY", "SSH_CONNECT_TIMEOUT", "REMOTE_BROWSE_MAX_ENTRIES", "APP_VERSION"} {
		if getenv(name) != "" {
			c.warn(name + " is no longer used and can be removed")
		}
	}

	return c, errors.Join(r.errs...)
}

func (c *Config) warn(msg string) { c.Warnings = append(c.Warnings, msg) }

func (c *Config) loadAuth(r *reader) {
	c.RegistrationMode = strings.ToLower(r.str("REGISTRATION_MODE", RegistrationFirstUser))
	switch c.RegistrationMode {
	case RegistrationFirstUser, RegistrationOpen, RegistrationDisabled:
	default:
		r.fail(fmt.Errorf("REGISTRATION_MODE must be first-user, open or disabled, got %q", c.RegistrationMode))
	}

	c.CookieSecure = strings.ToLower(r.str("COOKIE_SECURE", ""))
	if c.CookieSecure == "" {
		// SECURE_COOKIES was the Python backend's name, with "off" as default.
		switch legacy := strings.ToLower(r.str("SECURE_COOKIES", "")); legacy {
		case "":
			c.CookieSecure = "auto"
		case "1", "true", "yes":
			c.CookieSecure = "true"
		default:
			c.CookieSecure = "auto"
		}
	}
	if c.CookieSecure != "auto" && c.CookieSecure != "true" && c.CookieSecure != "false" {
		r.fail(fmt.Errorf("COOKIE_SECURE must be auto, true or false, got %q", c.CookieSecure))
	}

	for _, part := range strings.Split(r.str("TRUSTED_PROXIES", ""), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		p, err := parsePrefix(part)
		if err != nil {
			r.fail(fmt.Errorf("TRUSTED_PROXIES: %w", err))
			continue
		}
		c.TrustedProxies = append(c.TrustedProxies, p)
	}

	c.SessionIdleTimeout = r.duration("SESSION_IDLE_TIMEOUT", 7*24*time.Hour)
	c.SessionMaxLifetime = r.duration("SESSION_MAX_LIFETIME", 30*24*time.Hour)
	if c.SessionIdleTimeout < time.Minute || c.SessionMaxLifetime < c.SessionIdleTimeout {
		r.fail(errors.New("SESSION_IDLE_TIMEOUT must be at least 1m and at most SESSION_MAX_LIFETIME"))
	}
}

func (c *Config) loadEmail(r *reader) {
	s := SMTP{
		Host:     r.str("SMTP_HOST", ""),
		Username: r.str("SMTP_USERNAME", ""),
		Password: r.str("SMTP_PASSWORD", ""),
		Security: strings.ToLower(r.str("SMTP_SECURITY", "")),
		From:     r.str("EMAIL_FROM", ""),
		FromName: r.str("EMAIL_FROM_NAME", "VortexDL"),
	}
	if s.Security == "" {
		// Python-era flags: SMTP_USE_SSL (implicit TLS) and SMTP_USE_TLS (STARTTLS, default on).
		switch {
		case r.boolean("SMTP_USE_SSL", false):
			s.Security = SMTPTLS
		case !r.boolean("SMTP_USE_TLS", true):
			s.Security = SMTPNone
		default:
			s.Security = SMTPStartTLS
		}
	}
	defaultPort := 587
	if s.Security == SMTPTLS {
		defaultPort = 465
	}
	s.Port = r.integer("SMTP_PORT", defaultPort)
	s.Timeout = r.secondsOrDuration("SMTP_TIMEOUT", 10*time.Second)
	c.SMTP = s

	c.RequireEmailVerification = r.boolean("REQUIRE_EMAIL_VERIFICATION", false)
	c.EmailVerificationTTL = time.Duration(r.integer("EMAIL_VERIFICATION_TOKEN_EXPIRE_HOURS", 24)) * time.Hour
	c.PasswordResetTTL = time.Duration(r.integer("PASSWORD_RESET_TOKEN_EXPIRE_MINUTES", 30)) * time.Minute

	c.PublicURL = strings.TrimRight(r.str("PUBLIC_URL", ""), "/")
	if c.PublicURL == "" {
		if legacy := strings.TrimRight(r.str("FRONTEND_URL", ""), "/"); legacy != "" {
			c.PublicURL = legacy
			c.warn("FRONTEND_URL is deprecated; set PUBLIC_URL=" + legacy + " instead")
		}
	}

	if !s.Enabled() {
		return
	}
	switch s.Security {
	case SMTPStartTLS, SMTPTLS, SMTPNone:
	default:
		r.fail(fmt.Errorf("SMTP_SECURITY must be starttls, tls or none, got %q", s.Security))
	}
	if s.From == "" {
		r.fail(errors.New("EMAIL_FROM is required when SMTP_HOST is set"))
	}
	if c.PublicURL == "" {
		r.fail(errors.New("PUBLIC_URL is required when SMTP_HOST is set, for the links in emails (for example http://192.168.1.10:8080)"))
	} else if u, err := url.Parse(c.PublicURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		r.fail(fmt.Errorf("PUBLIC_URL must be an http(s) URL without query or fragment, got %q", c.PublicURL))
	}
	if s.Security == SMTPNone && s.Username != "" {
		c.warn("SMTP_SECURITY=none with SMTP_USERNAME: the SMTP password will only be sent to localhost")
	}
}

func (c *Config) loadRateLimits(r *reader) {
	c.RateLimits = RateLimits{
		Enabled:           r.boolean("RATE_LIMIT_ENABLED", true),
		Login:             r.rate("RATE_LIMIT_LOGIN", Rate{5, time.Minute}),
		Register:          r.rate("RATE_LIMIT_REGISTER", Rate{5, time.Minute}),
		PasswordReset:     r.rate("RATE_LIMIT_PASSWORD_RESET", Rate{5, time.Hour}),
		EmailVerification: r.rate("RATE_LIMIT_EMAIL_VERIFICATION", Rate{5, time.Hour}),
		Download:          r.rate("RATE_LIMIT_DOWNLOAD", Rate{20, time.Minute}),
	}
}

func (c *Config) loadDownloads(r *reader) {
	dataDir := filepath.Dir(c.DatabasePath)
	d := Downloads{
		DeviceDir:           r.str("DEVICE_DOWNLOAD_DIR", filepath.Join(dataDir, "device-downloads")),
		Retention:           r.durationOrZero("DEVICE_DOWNLOAD_RETENTION", 24*time.Hour),
		Quota:               r.size("DEVICE_DOWNLOAD_QUOTA", 20<<30),
		MinFreeBytes:        r.size("MIN_FREE_BYTES", 1<<30),
		Workers:             r.integer("JOB_WORKER_CONCURRENCY", 2),
		PlaylistMaxItems:    r.integer("PLAYLIST_MAX_ITEMS", 100),
		AllowPrivateTargets: r.boolean("ALLOW_PRIVATE_DOWNLOAD_TARGETS", false),
		YtdlpPath:           r.str("YTDLP_PATH", ""),
		FFmpegPath:          r.str("FFMPEG_PATH", ""),
		CacheDir:            r.str("YTDLP_CACHE_DIR", filepath.Join(dataDir, "cache", "yt-dlp")),
		FilenameMode:        strings.ToLower(r.str("FILENAME_MODE", FilenameDefault)),
	}
	if r.getenv("DOWNLOAD_MAX_FILE_SIZE") == "" && r.getenv("DOWNLOAD_MAX_FILE_SIZE_FILE") == "" {
		d.MaxFileSize = r.size("DOWNLOAD_MAX_FILE_SIZE_BYTES", 10<<30) // Python-era name
	} else {
		d.MaxFileSize = r.size("DOWNLOAD_MAX_FILE_SIZE", 10<<30)
	}
	if d.MaxFileSize == 0 {
		r.fail(errors.New("DOWNLOAD_MAX_FILE_SIZE must be greater than 0"))
	}
	if d.Workers > 16 {
		r.fail(fmt.Errorf("JOB_WORKER_CONCURRENCY must be at most 16, got %d", d.Workers))
	}
	if d.PlaylistMaxItems > 10000 {
		r.fail(fmt.Errorf("PLAYLIST_MAX_ITEMS must be at most 10000, got %d", d.PlaylistMaxItems))
	}
	for name, p := range map[string]*string{"DEVICE_DOWNLOAD_DIR": &d.DeviceDir, "YTDLP_CACHE_DIR": &d.CacheDir} {
		abs, err := filepath.Abs(*p)
		if err != nil {
			r.fail(fmt.Errorf("%s: %w", name, err))
			continue
		}
		*p = abs
	}
	if d.FilenameMode != FilenameDefault && d.FilenameMode != FilenameWindows {
		r.fail(fmt.Errorf("FILENAME_MODE must be default or windows, got %q", d.FilenameMode))
	}
	d.BrowseMaxEntries = r.integer("BROWSE_MAX_ENTRIES", 1000)
	if d.BrowseMaxEntries > 100000 {
		r.fail(fmt.Errorf("BROWSE_MAX_ENTRIES must be at most 100000, got %d", d.BrowseMaxEntries))
	}
	d.AllowCreateFolders = r.boolean("ALLOW_CREATE_FOLDERS", true)
	if v := strings.TrimSpace(r.str("UMASK", "002")); v != "" {
		m, err := strconv.ParseUint(v, 8, 32)
		if err != nil || m > 0o777 {
			r.fail(fmt.Errorf("UMASK must be an octal mode such as 002 or 022, got %q", v))
		}
		d.Umask = int(m)
	}
	if v := r.str("DESTINATIONS", ""); v != "" {
		dests, err := ParseDestinations(v)
		if err != nil {
			r.fail(fmt.Errorf("DESTINATIONS: %w", err))
		}
		d.Destinations, d.DestinationsSet = dests, true
	} else {
		d.Destinations = DefaultDestinations
	}

	if r.getenv("DOWNLOAD_DIR") != "" {
		c.warn("DOWNLOAD_DIR is no longer used: files from the Python version stay where they are, and new device downloads go to DEVICE_DOWNLOAD_DIR (" + d.DeviceDir + ")")
	}
	c.Downloads = d
}

func (c *Config) loadYtdlp(r *reader) {
	y := Ytdlp{
		Dir:         r.str("YTDLP_DIR", filepath.Join(filepath.Dir(c.DatabasePath), "yt-dlp")),
		ReleasesURL: strings.TrimRight(r.str("YTDLP_RELEASES_URL", "https://api.github.com"), "/"),
		MaxBytes:    r.size("YTDLP_MAX_BYTES", 200<<20),
		Asset:       r.str("YTDLP_ASSET", ""),
		CheckTime:   r.str("YTDLP_CHECK_TIME", "00:00"),
		GitHubToken: r.str("GITHUB_TOKEN", ""),
	}
	if abs, err := filepath.Abs(y.Dir); err != nil {
		r.fail(fmt.Errorf("YTDLP_DIR: %w", err))
	} else {
		y.Dir = abs
	}
	if u, err := url.Parse(y.ReleasesURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		r.fail(fmt.Errorf("YTDLP_RELEASES_URL must be an http(s) URL, got %q", y.ReleasesURL))
	}
	if y.MaxBytes == 0 {
		r.fail(errors.New("YTDLP_MAX_BYTES must be greater than 0"))
	}
	if y.Asset != "" && !validAssetName(y.Asset) {
		r.fail(fmt.Errorf("YTDLP_ASSET must be a release file name such as yt-dlp_linux, got %q", y.Asset))
	}
	if _, err := time.Parse("15:04", y.CheckTime); err != nil || len(y.CheckTime) != 5 {
		r.fail(fmt.Errorf("YTDLP_CHECK_TIME must be HH:MM (24-hour), got %q", y.CheckTime))
	}
	c.Ytdlp = y
}

// Avatars configures profile images (plan §3.7).
type Avatars struct {
	// Dir holds the re-encoded images (PROFILE_IMAGE_DIR, default
	// <data dir>/avatars).
	Dir string
	// MaxBytes caps an upload (PROFILE_IMAGE_MAX_SIZE_MB, default 5).
	MaxBytes int64
	// LegacyDir is where the Python version kept uploads
	// (PROFILE_IMAGE_UPLOAD_DIR, default the "uploads" folder next to the
	// data folder: /app/uploads in the old container). Its images are
	// imported once and never served from there.
	LegacyDir string
}

func (c *Config) loadAvatars(r *reader) {
	dataDir := filepath.Dir(c.DatabasePath)
	a := Avatars{
		Dir:       r.str("PROFILE_IMAGE_DIR", filepath.Join(dataDir, "avatars")),
		LegacyDir: r.str("PROFILE_IMAGE_UPLOAD_DIR", filepath.Join(filepath.Dir(dataDir), "uploads")),
	}
	mb := r.integer("PROFILE_IMAGE_MAX_SIZE_MB", 5)
	if mb < 1 || mb > 50 {
		r.fail(fmt.Errorf("PROFILE_IMAGE_MAX_SIZE_MB must be between 1 and 50, got %d", mb))
	}
	a.MaxBytes = int64(mb) << 20
	for _, dir := range []*string{&a.Dir, &a.LegacyDir} {
		if abs, err := filepath.Abs(*dir); err != nil {
			r.fail(fmt.Errorf("profile image folder: %w", err))
		} else {
			*dir = abs
		}
	}
	for _, name := range []string{"PROFILE_IMAGE_UPLOAD_SUBDIR", "PROFILE_IMAGE_URL_PATH", "PROFILE_IMAGE_VARIANT_AVATAR_SIZE",
		"PROFILE_IMAGE_VARIANT_THUMBNAIL_SIZE", "PROFILE_IMAGE_VARIANT_PREVIEW_SIZE", "PROFILE_IMAGE_VARIANT_QUALITY", "PROFILE_IMAGE_VARIANT_SEPARATOR"} {
		if r.getenv(name) != "" {
			c.warn(name + " is no longer used and can be removed: profile images are re-encoded and served by the app")
		}
	}
	c.Avatars = a
}

func validAssetName(s string) bool {
	if len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return s != "." && s != ".."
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

func (r *reader) integer(name string, def int) int {
	v := strings.TrimSpace(r.str(name, ""))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		r.fail(fmt.Errorf("%s must be a positive whole number, got %q", name, v))
		return def
	}
	return n
}

func (r *reader) duration(name string, def time.Duration) time.Duration {
	v := strings.TrimSpace(r.str(name, ""))
	if v == "" {
		return def
	}
	d, err := ParseDuration(v)
	if err != nil || d <= 0 {
		r.fail(fmt.Errorf("%s: %q is not a positive duration (examples: 30m, 12h, 7d)", name, v))
		return def
	}
	return d
}

// ParseDestinations parses "Name=/path,Name2=/path2". Names may contain
// letters, digits, spaces, '_' and '-' (at most 64 characters) and must be
// unique ignoring case; "device" is reserved. Paths must be absolute and
// distinct, and one may not contain another.
func ParseDestinations(s string) ([]Destination, error) {
	var out []Destination
	seen := map[string]bool{}
	for _, item := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' }) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, path, ok := strings.Cut(item, "=")
		name, path = strings.TrimSpace(name), strings.TrimSpace(path)
		if !ok || name == "" || path == "" {
			return nil, fmt.Errorf("%q is not Name=/path", item)
		}
		if err := ValidateDestinationName(name); err != nil {
			return nil, err
		}
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("the path of %q must be absolute, got %q", name, path)
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, fmt.Errorf("destination name %q is used twice", name)
		}
		seen[key] = true
		out = append(out, Destination{Name: name, Path: filepath.Clean(path)})
	}
	if len(out) == 0 {
		return nil, errors.New("no destinations listed")
	}
	for i, a := range out {
		for _, b := range out[i+1:] {
			if a.Path == b.Path || within(a.Path, b.Path) || within(b.Path, a.Path) {
				return nil, fmt.Errorf("destinations %q and %q overlap (%s, %s)", a.Name, b.Name, a.Path, b.Path)
			}
		}
	}
	return out, nil
}

func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}

// ValidateDestinationName checks a destination name.
func ValidateDestinationName(name string) error {
	if len(name) > 64 {
		return fmt.Errorf("destination name %q is longer than 64 characters", name)
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == ' ' || r == '_' || r == '-') {
			return fmt.Errorf("destination name %q may only contain letters, digits, spaces, '_' and '-'", name)
		}
	}
	if strings.EqualFold(name, "device") {
		return errors.New(`"device" is reserved and can't be a destination name`)
	}
	return nil
}

// durationOrZero is duration, but also accepts 0 (meaning "never").
func (r *reader) durationOrZero(name string, def time.Duration) time.Duration {
	if v := strings.TrimSpace(r.str(name, "")); v == "0" {
		return 0
	}
	return r.duration(name, def)
}

func (r *reader) size(name string, def int64) int64 {
	v := strings.TrimSpace(r.str(name, ""))
	if v == "" {
		return def
	}
	n, err := ParseSize(v)
	if err != nil {
		r.fail(fmt.Errorf("%s: %w", name, err))
		return def
	}
	return n
}

// ParseSize parses a byte count such as 1073741824, 500MB, 20GiB or 1.5G.
// Decimal units (KB, MB, GB, TB) are powers of 1000, binary ones (KiB, MiB,
// GiB, TiB) and the single letters K, M, G, T are powers of 1024.
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	num, unit := s, ""
	if i >= 0 {
		num, unit = strings.TrimSpace(s[:i]), strings.ToLower(strings.TrimSpace(s[i:]))
	}
	mult := map[string]float64{
		"": 1, "b": 1,
		"k": 1 << 10, "kib": 1 << 10, "kb": 1e3,
		"m": 1 << 20, "mib": 1 << 20, "mb": 1e6,
		"g": 1 << 30, "gib": 1 << 30, "gb": 1e9,
		"t": 1 << 40, "tib": 1 << 40, "tb": 1e12,
	}[unit]
	f, err := strconv.ParseFloat(num, 64)
	if mult == 0 || err != nil || f < 0 || f*mult > 1<<62 {
		return 0, fmt.Errorf("%q is not a size (examples: 0, 500MB, 20GiB)", s)
	}
	return int64(f * mult), nil
}

// secondsOrDuration accepts a plain number of seconds (the Python format) or a duration.
func (r *reader) secondsOrDuration(name string, def time.Duration) time.Duration {
	v := strings.TrimSpace(r.str(name, ""))
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return r.duration(name, def)
}

func (r *reader) rate(name string, def Rate) Rate {
	v := strings.TrimSpace(r.str(name, ""))
	if v == "" {
		return def
	}
	rt, err := ParseRate(v)
	if err != nil {
		r.fail(fmt.Errorf("%s: %w", name, err))
		return def
	}
	return rt
}

// ParseDuration is time.ParseDuration plus a "d" (24 h) unit, as in "7d".
func ParseDuration(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

// ParseRate parses "count/period" with period second, minute, hour or day
// (the Python backend's format, for example "5/minute").
func ParseRate(s string) (Rate, error) {
	count, period, ok := strings.Cut(s, "/")
	n, err := strconv.Atoi(strings.TrimSpace(count))
	if !ok || err != nil || n <= 0 {
		return Rate{}, fmt.Errorf("%q is not a rate like 5/minute", s)
	}
	per := map[string]time.Duration{
		"second": time.Second, "minute": time.Minute, "hour": time.Hour, "day": 24 * time.Hour,
	}[strings.TrimSuffix(strings.ToLower(strings.TrimSpace(period)), "s")]
	if per == 0 {
		return Rate{}, fmt.Errorf("%q: the period must be second, minute, hour or day", s)
	}
	return Rate{Count: n, Per: per}, nil
}

func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("%q is not an IP or CIDR range", s)
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not an IP or CIDR range", s)
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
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
