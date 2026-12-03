package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/avatars"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/egress"
	"github.com/PeterKelemen2/VortexDL/internal/events"
	"github.com/PeterKelemen2/VortexDL/internal/jobs"
	"github.com/PeterKelemen2/VortexDL/internal/library"
	"github.com/PeterKelemen2/VortexDL/internal/mail"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/store/storetest"
	"github.com/PeterKelemen2/VortexDL/internal/users"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

func TestMain(m *testing.M) {
	// Cheap hashing keeps these tests fast; the parameters themselves are
	// tested in the password package.
	password.DefaultParams = password.Params{MemoryKiB: 64, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}
	// After a full, passing run, every mutating endpoint must have had its
	// audit row asserted (audit_coverage_test.go).
	os.Exit(checkAuditCoverage(m.Run()))
}

const pw = "a-long-enough-password"

type recordingSender struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (r *recordingSender) Send(_ context.Context, m mail.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, m)
	return nil
}

type stackOpts struct {
	mode           string
	email          bool
	requireVerify  bool
	rateLimits     bool
	loginPerMinute int
	trusted        []netip.Prefix
	dbPath         string
	jobs           bool
	downloads      func(*config.Downloads)
	// ytdlpGH turns on the yt-dlp manager, with releases from this fake
	// GitHub; ytdlpPath turns on an unmanaged one instead.
	ytdlpGH   *managertest.Server
	ytdlpPath string
	// avatarMaxBytes caps uploads (default 5 MiB).
	avatarMaxBytes int64
}

type stack struct {
	t      *testing.T
	srv    *httptest.Server
	st     *store.Store
	sent   *recordingSender
	mailer *mail.Mailer
	jobs   *jobs.Service
	hub    *events.Hub
	cfg    config.Downloads
	ytdlp  *manager.Manager
	// avatars is always on; avatarCfg.Dir is a temp folder.
	avatars   *avatars.Service
	avatarCfg config.Avatars
	// config is what GET /admin/settings reports.
	config config.Config
}

func newStack(t *testing.T, o stackOpts) *stack {
	t.Helper()
	ctx := context.Background()
	if o.dbPath == "" {
		o.dbPath = filepath.Join(t.TempDir(), "app.db")
	}
	if o.mode == "" {
		o.mode = config.RegistrationFirstUser
	}
	if o.loginPerMinute == 0 {
		o.loginPerMinute = 100
	}
	st, err := store.Open(ctx, o.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	s := &stack{t: t, st: st, sent: &recordingSender{}}
	if o.email {
		s.mailer = mail.NewMailer(s.sent, log)
	}
	var jobSvc *jobs.Service
	var hub *events.Hub
	if o.jobs {
		hub = events.NewHub()
		dir := t.TempDir()
		s.cfg = config.Downloads{
			DeviceDir: filepath.Join(dir, "device"), Retention: time.Hour, Quota: 1 << 30, MaxFileSize: 1 << 30,
			Workers: 2, PlaylistMaxItems: 10, CacheDir: filepath.Join(dir, "cache"), YtdlpPath: ytdlptest.Binary(t),
			FilenameMode: config.FilenameDefault, AllowCreateFolders: true, BrowseMaxEntries: 100,
			Destinations: []config.Destination{{Name: "Videos", Path: filepath.Join(dir, "videos")}},
		}
		if o.downloads != nil {
			o.downloads(&s.cfg)
		}
		proxy, err := egress.New(false, log)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { proxy.Close() })
		for _, d := range s.cfg.Destinations {
			if err := os.MkdirAll(d.Path, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		lib := library.New(s.cfg.Destinations, s.cfg.BrowseMaxEntries, false)
		if err := lib.Check(); err != nil {
			t.Fatal(err)
		}
		jobSvc = jobs.New(st, s.cfg, hub, &ytdlp.StaticLocator{Path: s.cfg.YtdlpPath}, proxy, lib, log)
		if err := jobSvc.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = jobSvc.Stop(c)
		})
		s.jobs, s.hub = jobSvc, hub
	}
	switch {
	case o.ytdlpGH != nil:
		if hub == nil {
			hub = events.NewHub()
			s.hub = hub
		}
		m, err := manager.New(manager.Config{
			Dir: filepath.Join(t.TempDir(), "yt-dlp"), ReleasesURL: o.ytdlpGH.URL, KeyRing: o.ytdlpGH.KeyRing, Arch: "amd64",
		}, st, hub, log)
		if err != nil {
			t.Fatal(err)
		}
		// Background installs finish before the database closes.
		t.Cleanup(func() {
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = m.Wait(c)
		})
		s.ytdlp = m
	case o.ytdlpPath != "":
		s.ytdlp = manager.NewUnmanaged(o.ytdlpPath)
	}
	if o.avatarMaxBytes == 0 {
		o.avatarMaxBytes = 5 << 20
	}
	avatarDir := t.TempDir()
	s.avatarCfg = config.Avatars{
		Dir: filepath.Join(avatarDir, "avatars"), MaxBytes: o.avatarMaxBytes, LegacyDir: filepath.Join(avatarDir, "uploads"),
	}
	s.avatars = avatars.New(s.avatarCfg, st, log)
	s.config = config.Config{
		DatabasePath: o.dbPath, RegistrationMode: o.mode, CookieSecure: "auto", TrustedProxies: o.trusted,
		RequireEmailVerification: o.requireVerify, Downloads: s.cfg, Avatars: s.avatarCfg,
	}
	if o.email {
		s.config.SMTP.Host = "smtp.test"
	}
	h := New(Deps{
		DB: st, Log: log, Version: "test", Static: fstest.MapFS{},
		Users:    users.NewService(st),
		Sessions: auth.NewSessions(st, time.Hour, 24*time.Hour, "auto", log),
		Proxies:  auth.ProxyResolver{Trusted: o.trusted},
		Mailer:   s.mailer,
		Auth: AuthSettings{
			AppName: "VortexDL", RegistrationMode: o.mode, PublicURL: "http://nas.local:8080",
			RequireEmailVerification: o.requireVerify, EmailVerificationTTL: time.Hour,
			PasswordResetTTL: 30 * time.Minute, CookieSecure: "auto",
		},
		Limits: Limits{
			Login:             auth.NewLimiter(o.loginPerMinute, time.Minute, o.rateLimits),
			Register:          auth.NewLimiter(100, time.Minute, o.rateLimits),
			PasswordReset:     auth.NewLimiter(100, time.Minute, o.rateLimits),
			EmailVerification: auth.NewLimiter(100, time.Minute, o.rateLimits),
			PerAddress:        auth.NewLimiter(1, time.Minute, o.rateLimits),
			Accounts:          auth.NewBackoff(),
			Download:          auth.NewLimiter(100, time.Minute, o.rateLimits),
		},
		Jobs:    jobSvc,
		Hub:     hub,
		Ytdlp:   s.ytdlp,
		Avatars: s.avatars,
		Config:  s.config,
	})

	s.srv = httptest.NewServer(h)
	t.Cleanup(s.srv.Close)
	if hub != nil {
		// Cleanups run last-in first-out: event streams end before Close
		// waits for open connections.
		t.Cleanup(hub.Close)
	}
	return s
}

// mails waits for queued emails and returns them.
func (s *stack) mails() []mail.Message {
	s.t.Helper()
	if s.mailer != nil {
		if err := s.mailer.Wait(context.Background()); err != nil {
			s.t.Fatal(err)
		}
	}
	s.sent.mu.Lock()
	defer s.sent.mu.Unlock()
	return append([]mail.Message(nil), s.sent.msgs...)
}

var tokenRE = regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)

func (s *stack) lastToken() string {
	s.t.Helper()
	m := s.mails()
	if len(m) == 0 {
		s.t.Fatal("no email sent")
	}
	match := tokenRE.FindStringSubmatch(m[len(m)-1].Text)
	if match == nil {
		s.t.Fatalf("no token in email: %q", m[len(m)-1].Text)
	}
	return match[1]
}

func (s *stack) auditActions() []string {
	s.t.Helper()
	rows, err := s.st.R.Query(`SELECT action FROM audit_logs ORDER BY id`)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		out = append(out, a)
	}
	return out
}

type client struct {
	t    *testing.T
	base string
	c    *http.Client
}

func (s *stack) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: s.t, base: s.srv.URL, c: &http.Client{Jar: jar}}
}

type resp struct {
	status int
	header http.Header
	body   map[string]any
	raw    []byte
}

func (r resp) code() string {
	if e, ok := r.body["error"].(map[string]any); ok {
		c, _ := e["code"].(string)
		return c
	}
	return ""
}

func (c *client) do(method, path string, body any) resp {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64)")
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	r := resp{status: res.StatusCode, header: res.Header, raw: raw}
	if len(raw) > 0 && strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		if raw[0] == '{' {
			_ = json.Unmarshal(raw, &r.body)
		}
	}
	return r
}

func (c *client) must(status int, method, path string, body any) resp {
	c.t.Helper()
	r := c.do(method, path, body)
	if r.status != status {
		c.t.Fatalf("%s %s: %d %s, want %d", method, path, r.status, r.raw, status)
	}
	return r
}

func (c *client) login(username, password string) resp {
	return c.do("POST", "/auth/login", map[string]string{"username": username, "password": password})
}

func setupAdmin(t *testing.T, s *stack) *client {
	t.Helper()
	c := s.client()
	c.must(201, "POST", "/auth/register", map[string]any{"username": "admin", "password": pw})
	return c
}

func TestFirstUserSetup(t *testing.T) {
	s := newStack(t, stackOpts{})
	c := s.client()

	r := c.must(200, "GET", "/auth/setup", nil)
	if r.body["needs_setup"] != true || r.body["registration_open"] != true || r.body["email_enabled"] != false {
		t.Fatalf("setup before: %v", r.body)
	}
	c.must(401, "GET", "/auth/me", nil)

	r = c.must(201, "POST", "/auth/register", map[string]any{"username": "admin", "password": pw})
	if r.body["logged_in"] != true || r.body["verification_required"] != false {
		t.Fatalf("register: %v", r.body)
	}
	me := c.must(200, "GET", "/auth/me", nil)
	if me.body["role"] != "admin" || me.body["email_verified"] != true || me.body["profile_image"] != nil {
		t.Fatalf("me: %v", me.body)
	}
	adminID := int64(me.body["id"].(float64))
	if d := s.expectAudit("register", audit.Register, adminID, audit.UserTarget(adminID)).Details; d["role"] != "admin" || d["first_user"] != true {
		t.Fatalf("register audit details: %v", d)
	}
	s.expectAudit("register", audit.Login, adminID, audit.UserTarget(adminID))

	r = s.client().must(200, "GET", "/auth/setup", nil)
	if r.body["needs_setup"] != false || r.body["registration_open"] != false {
		t.Fatalf("setup after: %v", r.body)
	}
	r = s.client().do("POST", "/auth/register", map[string]any{"username": "second", "password": pw})
	if r.status != 403 || r.code() != "registration_closed" {
		t.Fatalf("second register: %d %s", r.status, r.raw)
	}
	if n := s.auditCount(audit.Register); n != 1 {
		t.Fatalf("refused registration audited: %d register rows", n)
	}
}

func TestRegistrationDisabledClosesSetupWindow(t *testing.T) {
	s := newStack(t, stackOpts{mode: config.RegistrationDisabled})
	c := s.client()
	r := c.must(200, "GET", "/auth/setup", nil)
	if r.body["needs_setup"] != true || r.body["registration_open"] != false {
		t.Fatalf("setup: %v", r.body)
	}
	if r := c.do("POST", "/auth/register", map[string]any{"username": "admin", "password": pw}); r.status != 403 {
		t.Fatalf("register with disabled mode: %d", r.status)
	}
}

func TestRegisterValidation(t *testing.T) {
	s := newStack(t, stackOpts{})
	c := s.client()
	for _, tc := range []struct {
		body  map[string]any
		field string
	}{
		{map[string]any{"username": "x", "password": pw}, "username"},
		{map[string]any{"username": "admin", "password": "short"}, "password"},
		{map[string]any{"username": "admin", "password": "password1234"}, "password"},
		{map[string]any{"username": "admin", "password": pw, "email": "not-an-email"}, "email"},
	} {
		r := c.do("POST", "/auth/register", tc.body)
		f, _ := r.body["error"].(map[string]any)["fields"].(map[string]any)
		if r.status != 422 || f[tc.field] == nil {
			t.Errorf("%v: %d %s, want 422 on %s", tc.body, r.status, r.raw, tc.field)
		}
	}
	for _, bad := range []struct{ ctype, body string }{
		{"text/plain", `{"username":"a","password":"b"}`},
		{"application/json", `{"username":"a","password":"b","role":"admin"}`},
		{"application/json", `{"username":"a"} {"x":1}`},
		{"application/json", `[1,2]`},
	} {
		req, _ := http.NewRequest("POST", s.srv.URL+"/auth/register", strings.NewReader(bad.body))
		req.Header.Set("Content-Type", bad.ctype)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Errorf("%s %s: %d, want 400", bad.ctype, bad.body, res.StatusCode)
		}
	}
}

func TestOpenRegistrationWithVerification(t *testing.T) {
	s := newStack(t, stackOpts{mode: config.RegistrationOpen, email: true, requireVerify: true})
	setupAdmin(t, s)

	c := s.client()
	if r := c.do("POST", "/auth/register", map[string]any{"username": "bob", "password": pw}); r.status != 422 {
		t.Fatalf("no email with SMTP on: %d %s", r.status, r.raw)
	}
	r := c.must(201, "POST", "/auth/register", map[string]any{"username": "bob", "password": pw, "email": "Bob@Example.com"})
	if r.body["logged_in"] != false || r.body["verification_required"] != true {
		t.Fatalf("register bob: %v", r.body)
	}
	bobID := int64(r.body["user"].(map[string]any)["id"].(float64))
	if d := s.expectAudit("register", audit.Register, bobID, audit.UserTarget(bobID)).Details; d["role"] != "user" || d["first_user"] != false {
		t.Fatalf("register audit details: %v", d)
	}
	if n := s.auditCount(audit.Login); n != 1 {
		t.Fatalf("unverified registration audited a login: %d login rows", n)
	}
	if r := c.login("bob", pw); r.status != 403 || r.code() != "email_not_verified" {
		t.Fatalf("login before verifying: %d %s", r.status, r.raw)
	}
	mails := s.mails()
	if len(mails) != 1 || mails[0].To != "bob@example.com" || !strings.Contains(mails[0].Text, "http://nas.local:8080/verify-email?token=") {
		t.Fatalf("verification mail: %+v", mails)
	}
	c.must(204, "POST", "/auth/verify-email", map[string]string{"token": s.lastToken()})
	if a := s.expectAudit("verifyEmail", audit.EmailVerified, bobID, audit.UserTarget(bobID)); a.ActorType != audit.ActorUser || a.IP != "127.0.0.1" {
		t.Fatalf("verify-email audit: %+v", a)
	}
	if r := c.do("POST", "/auth/verify-email", map[string]string{"token": s.lastToken()}); r.status != 400 || r.code() != "invalid_token" {
		t.Fatalf("token reuse: %d %s", r.status, r.raw)
	}
	if n := s.auditCount(audit.EmailVerified); n != 1 {
		t.Fatalf("reused token audited: %d rows", n)
	}
	r = c.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": pw})
	if r.body["user"].(map[string]any)["role"] != "user" {
		t.Fatalf("bob: %v", r.body)
	}
}

func TestLoginLogoutAndSessions(t *testing.T) {
	s := newStack(t, stackOpts{})
	a := setupAdmin(t, s)

	adminID := a.myID()
	if r := s.client().login("admin", "wrong-password-here"); r.status != 401 || r.code() != "invalid_credentials" {
		t.Fatalf("wrong password: %d %s", r.status, r.raw)
	}
	s.expectAudit("login", audit.LoginFailed, 0, audit.UserTarget(adminID))
	if r := s.client().login("nobody", pw); r.status != 401 || r.code() != "invalid_credentials" {
		t.Fatalf("unknown user: %d %s", r.status, r.raw)
	}
	if d := s.expectAudit("login", audit.LoginFailed, 0, audit.Target{}).Details; d["reason"] != "unknown_user" {
		t.Fatalf("unknown-user audit details: %v", d)
	}

	b := s.client()
	r := b.must(200, "POST", "/auth/login", map[string]string{"username": "admin", "password": pw})
	if r.body["user"].(map[string]any)["username"] != "admin" {
		t.Fatalf("login body: %v", r.body)
	}
	loginAudit := s.expectAudit("login", audit.Login, adminID, audit.UserTarget(adminID))
	if loginAudit.ActorType != audit.ActorUser || loginAudit.IP != "127.0.0.1" {
		t.Fatalf("login audit: %+v", loginAudit)
	}
	bSession := loginAudit.Details["session_id"]
	ck := r.header.Get("Set-Cookie")
	if !strings.Contains(ck, "vdl_session=") || !strings.Contains(ck, "HttpOnly") || !strings.Contains(ck, "SameSite=Lax") || strings.Contains(ck, "Secure") {
		t.Fatalf("cookie over plain HTTP: %q", ck)
	}

	var list []map[string]any
	_ = json.Unmarshal(b.must(200, "GET", "/auth/sessions", nil).raw, &list)
	if len(list) != 2 {
		t.Fatalf("sessions: %v", list)
	}
	current := 0
	var otherID float64
	for _, sess := range list {
		if sess["current"] == true {
			current++
		} else {
			otherID = sess["id"].(float64)
		}
		if sess["device_os"] != "linux" || sess["ip_address"] != "127.0.0.1" {
			t.Fatalf("session fields: %v", sess)
		}
	}
	if current != 1 {
		t.Fatalf("current flags: %v", list)
	}
	if otherID == bSession || bSession == nil {
		t.Fatalf("login audit names session %v, not b's", bSession)
	}

	// b revokes a's session by ID.
	b.must(204, "DELETE", "/auth/sessions/"+jsonNum(otherID), nil)
	if d := s.expectAudit("revokeSession", audit.OwnSessionsRevoked, adminID, audit.UserTarget(adminID)).Details; d["session_id"] != otherID {
		t.Fatalf("revoke audit details: %v, want session %v", d, otherID)
	}
	a.must(401, "GET", "/auth/me", nil)
	b.must(404, "DELETE", "/auth/sessions/"+jsonNum(otherID), nil)
	b.must(404, "DELETE", "/auth/sessions/999999", nil)
	if n := s.auditCount(audit.OwnSessionsRevoked); n != 1 {
		t.Fatalf("failed revocations audited: %d rows", n)
	}

	// Sign out everywhere else keeps the current session.
	a2 := s.client()
	a2.must(200, "POST", "/auth/login", map[string]string{"username": "admin", "password": pw})
	b.must(204, "DELETE", "/auth/sessions", nil)
	if d := s.expectAudit("revokeOtherSessions", audit.OwnSessionsRevoked, adminID, audit.UserTarget(adminID)).Details; d["sessions_revoked"] != float64(1) {
		t.Fatalf("revoke-others audit details: %v", d)
	}
	a2.must(401, "GET", "/auth/me", nil)
	b.must(200, "GET", "/auth/me", nil)

	r = b.must(204, "POST", "/auth/logout", nil)
	if !strings.Contains(r.header.Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("logout cookie: %q", r.header.Get("Set-Cookie"))
	}
	if d := s.expectAudit("logout", audit.Logout, adminID, audit.UserTarget(adminID)).Details; d["session_id"] != bSession {
		t.Fatalf("logout audit details: %v, want session %v", d, bSession)
	}
	b.must(401, "GET", "/auth/me", nil)
	b.must(204, "POST", "/auth/logout", nil) // idempotent
	if n := s.auditCount(audit.Logout); n != 1 {
		t.Fatalf("signed-out logout audited: %d rows", n)
	}

	actions := strings.Join(s.auditActions(), ",")
	for _, want := range []string{"user.register", "user.login", "user.login_failed", "user.sessions_revoked", "user.logout"} {
		if !strings.Contains(actions, want) {
			t.Errorf("audit log lacks %s: %s", want, actions)
		}
	}
	var unknownName int
	_ = s.st.R.QueryRow(`SELECT count(*) FROM audit_logs WHERE action='user.login_failed' AND details LIKE '%nobody%'`).Scan(&unknownName)
	if unknownName != 0 {
		t.Fatal("audit log stores the attempted unknown username")
	}
}

func jsonNum(f float64) string { return strconv.FormatInt(int64(f), 10) }

func TestLoginThrottling(t *testing.T) {
	s := newStack(t, stackOpts{rateLimits: true, loginPerMinute: 1000})
	setupAdmin(t, s)
	c := s.client()
	for i := range 4 {
		if r := c.login("admin", "wrong-password-here"); r.status != 401 {
			t.Fatalf("attempt %d: %d", i+1, r.status)
		}
	}
	r := c.login("admin", pw) // the right password, but too soon
	if r.status != 429 || r.code() != "rate_limited" || r.header.Get("Retry-After") == "" {
		t.Fatalf("after 4 failures: %d %s Retry-After=%q", r.status, r.raw, r.header.Get("Retry-After"))
	}
	if r := c.login("ADMIN", pw); r.status != 429 {
		t.Fatalf("backoff key must ignore case: %d", r.status)
	}

	s2 := newStack(t, stackOpts{rateLimits: true, loginPerMinute: 2})
	c2 := s2.client()
	c2.login("x", "y")
	c2.login("x", "y")
	if r := c2.login("x", "y"); r.status != 429 {
		t.Fatalf("per-IP limit: %d", r.status)
	}
}

func TestChangePasswordRotatesSession(t *testing.T) {
	s := newStack(t, stackOpts{})
	a := setupAdmin(t, s)
	other := s.client()
	other.must(200, "POST", "/auth/login", map[string]string{"username": "admin", "password": pw})

	u, _ := url.Parse(s.srv.URL)
	oldCookie := a.c.Jar.Cookies(u)[0].Value

	if r := a.do("POST", "/auth/me/password", map[string]string{"current_password": "nope-nope-nope", "new_password": "another-good-password"}); r.status != 403 || r.code() != "wrong_password" {
		t.Fatalf("wrong current: %d %s", r.status, r.raw)
	}
	if r := a.do("POST", "/auth/me/password", map[string]string{"current_password": pw, "new_password": "short"}); r.status != 422 {
		t.Fatalf("weak new: %d %s", r.status, r.raw)
	}
	a.must(204, "POST", "/auth/me/password", map[string]string{"current_password": pw, "new_password": "another-good-password"})
	adminID := a.myID()
	if d := s.expectAudit("changePassword", audit.PasswordChanged, adminID, audit.UserTarget(adminID)).Details; d["other_sessions_revoked"] != float64(1) {
		t.Fatalf("password audit details: %v", d)
	}
	if n := s.auditCount(audit.PasswordChanged); n != 1 {
		t.Fatalf("refused password changes audited: %d rows", n)
	}

	if a.c.Jar.Cookies(u)[0].Value == oldCookie {
		t.Fatal("session token not rotated")
	}
	a.must(200, "GET", "/auth/me", nil)
	other.must(401, "GET", "/auth/me", nil)

	stale := s.client()
	stale.c.Jar.SetCookies(u, []*http.Cookie{{Name: auth.CookiePlainName, Value: oldCookie}})
	stale.must(401, "GET", "/auth/me", nil)

	if r := s.client().login("admin", pw); r.status != 401 {
		t.Fatal("old password still works")
	}
	s.client().must(200, "POST", "/auth/login", map[string]string{"username": "admin", "password": "another-good-password"})
}

func TestUpdateMe(t *testing.T) {
	s := newStack(t, stackOpts{mode: config.RegistrationOpen, email: true})
	a := setupAdmin(t, s)
	s.client().must(201, "POST", "/auth/register", map[string]any{"username": "bob", "password": pw, "email": "bob@example.com"})

	a.must(422, "PATCH", "/auth/me", map[string]any{"current_password": pw})
	if r := a.do("PATCH", "/auth/me", map[string]any{"current_password": "wrong-wrong-wrong", "username": "boss"}); r.status != 403 {
		t.Fatalf("wrong password: %d", r.status)
	}
	if r := a.do("PATCH", "/auth/me", map[string]any{"current_password": pw, "username": "bob"}); r.status != 409 || r.code() != "username_taken" {
		t.Fatalf("taken username: %d %s", r.status, r.raw)
	}
	if r := a.do("PATCH", "/auth/me", map[string]any{"current_password": pw, "email": "BOB@example.com"}); r.status != 409 || r.code() != "email_taken" {
		t.Fatalf("taken email: %d %s", r.status, r.raw)
	}
	before := len(s.mails())
	r := a.must(200, "PATCH", "/auth/me", map[string]any{"current_password": pw, "username": "boss", "email": "boss@example.com"})
	if r.body["username"] != "boss" || r.body["email"] != "boss@example.com" || r.body["email_verified"] != false {
		t.Fatalf("updated: %v", r.body)
	}
	if m := s.mails(); len(m) != before+1 || m[len(m)-1].To != "boss@example.com" {
		t.Fatalf("no verification mail for the new address: %+v", m)
	}
	adminID := a.myID()
	if d := s.expectAudit("updateMe", audit.UsernameChanged, adminID, audit.UserTarget(adminID)).Details; d["from"] != "admin" || d["to"] != "boss" {
		t.Fatalf("username audit details: %v", d)
	}
	if d := s.expectAudit("updateMe", audit.EmailChanged, adminID, audit.UserTarget(adminID)).Details; d["removed"] != false {
		t.Fatalf("email audit details: %v", d)
	}
	if n, m := s.auditCount(audit.UsernameChanged), s.auditCount(audit.EmailChanged); n != 1 || m != 1 {
		t.Fatalf("refused updates audited: %d username, %d email rows", n, m)
	}
	r = a.must(200, "PATCH", "/auth/me", map[string]any{"current_password": pw, "email": nil})
	if r.body["email"] != nil {
		t.Fatalf("email not removed: %v", r.body)
	}
	if d := s.expectAudit("updateMe", audit.EmailChanged, adminID, audit.UserTarget(adminID)).Details; d["removed"] != true {
		t.Fatalf("email removal audit details: %v", d)
	}
}

func TestPasswordReset(t *testing.T) {
	s := newStack(t, stackOpts{mode: config.RegistrationOpen, email: true})
	setupAdmin(t, s)
	s.client().must(201, "POST", "/auth/register", map[string]any{"username": "bob", "password": pw, "email": "bob@example.com"})
	bob := s.client()
	bob.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": pw})
	bobID := bob.myID()
	sentBefore := len(s.mails())

	c := s.client()
	c.must(202, "POST", "/auth/password-reset/request", map[string]string{"email": "nobody@example.com"})
	if len(s.mails()) != sentBefore {
		t.Fatal("mail sent for an unknown address")
	}
	c.must(202, "POST", "/auth/password-reset/request", map[string]string{"email": "BOB@example.com"})
	m := s.mails()
	if len(m) != sentBefore+1 || !strings.Contains(m[len(m)-1].Text, "http://nas.local:8080/reset-password?token=") {
		t.Fatalf("reset mail: %+v", m)
	}
	token := s.lastToken()

	if r := c.do("POST", "/auth/password-reset", map[string]string{"token": token, "new_password": "short"}); r.status != 422 {
		t.Fatalf("weak password: %d", r.status)
	}
	c.must(204, "POST", "/auth/password-reset", map[string]string{"token": token, "new_password": "bobs-new-password"})
	if d := s.expectAudit("resetPassword", audit.PasswordReset, bobID, audit.UserTarget(bobID)).Details; d["sessions_revoked"] != float64(2) {
		t.Fatalf("reset audit details: %v", d)
	}
	if r := c.do("POST", "/auth/password-reset", map[string]string{"token": token, "new_password": "bobs-new-password"}); r.status != 400 {
		t.Fatalf("token reuse: %d", r.status)
	}
	if n := s.auditCount(audit.PasswordReset); n != 1 {
		t.Fatalf("weak or reused reset audited: %d rows", n)
	}
	bob.must(401, "GET", "/auth/me", nil)
	if r := s.client().login("bob", pw); r.status != 401 {
		t.Fatal("old password still works")
	}
	s.client().must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": "bobs-new-password"})

	noMail := newStack(t, stackOpts{})
	if r := noMail.client().do("POST", "/auth/password-reset/request", map[string]string{"email": "a@b.c"}); r.status != 409 || r.code() != "email_disabled" {
		t.Fatalf("without SMTP: %d %s", r.status, r.raw)
	}
}

func TestAdminCreateUser(t *testing.T) {
	s := newStack(t, stackOpts{})
	a := setupAdmin(t, s)

	s.client().must(401, "POST", "/admin/users", map[string]any{"username": "x", "role": "user", "generate_password": true})
	a.must(422, "POST", "/admin/users", map[string]any{"username": "x", "role": "user", "password": pw, "generate_password": true})
	a.must(422, "POST", "/admin/users", map[string]any{"username": "x", "role": "user"})
	a.must(422, "POST", "/admin/users", map[string]any{"username": "x", "role": "root", "password": pw})

	r := a.must(201, "POST", "/admin/users", map[string]any{"username": "carol", "role": "user", "generate_password": true})
	gen, _ := r.body["generated_password"].(string)
	if len(gen) != password.GeneratedLength || r.body["user"].(map[string]any)["email_verified"] != true {
		t.Fatalf("create: %v", r.body)
	}
	carol := s.client()
	carol.must(200, "POST", "/auth/login", map[string]string{"username": "carol", "password": gen})
	if r := carol.do("POST", "/admin/users", map[string]any{"username": "y", "role": "admin", "password": pw}); r.status != 403 || r.code() != "forbidden" {
		t.Fatalf("non-admin: %d %s", r.status, r.raw)
	}
	if r := a.do("POST", "/admin/users", map[string]any{"username": "carol", "role": "user", "password": pw}); r.status != 409 {
		t.Fatalf("duplicate: %d", r.status)
	}
}

func TestSecureCookieBehindTrustedProxy(t *testing.T) {
	trusted := newStack(t, stackOpts{trusted: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}})
	direct := newStack(t, stackOpts{})
	for _, tc := range []struct {
		s          *stack
		wantSecure bool
	}{{trusted, true}, {direct, false}} {
		req, _ := http.NewRequest("POST", tc.s.srv.URL+"/auth/register", strings.NewReader(`{"username":"admin","password":"`+pw+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-For", "192.168.1.50")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		ck := res.Header.Get("Set-Cookie")
		hsts := res.Header.Get("Strict-Transport-Security")
		if tc.wantSecure != strings.HasPrefix(ck, "__Host-vdl_session=") || tc.wantSecure != strings.Contains(ck, "Secure") || tc.wantSecure != (hsts != "") {
			t.Errorf("trusted=%v: cookie %q hsts %q", tc.wantSecure, ck, hsts)
		}
	}
	var ip string
	_ = trusted.st.R.QueryRow(`SELECT ip_address FROM sessions`).Scan(&ip)
	if ip != "192.168.1.50" {
		t.Fatalf("session IP behind trusted proxy: %q", ip)
	}
}

func TestLegacyPasswordUpgradedOnLogin(t *testing.T) {
	s := newStack(t, stackOpts{dbPath: storetest.NewLegacyDB(t, store.LegacyAlembicHead)})
	s.client().must(200, "POST", "/auth/login", map[string]string{"username": storetest.LegacyUser, "password": storetest.LegacyUserPassword})
	u, err := store.GetUserByUsername(context.Background(), s.st.R, storetest.LegacyUser)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u.PasswordHash, "$argon2id$") {
		t.Fatalf("hash not upgraded: %q", u.PasswordHash[:10])
	}
	s.client().must(200, "POST", "/auth/login", map[string]string{"username": storetest.LegacyUser, "password": storetest.LegacyUserPassword})
}
