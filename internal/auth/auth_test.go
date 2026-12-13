package auth

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/store"
)

func TestResolveClientInfo(t *testing.T) {
	p := ProxyResolver{Trusted: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}}
	cases := []struct {
		name, remote, xff, proto string
		tls                      bool
		wantIP                   string
		wantSecure               bool
	}{
		{"direct client, headers ignored", "203.0.113.9:4000", "1.2.3.4", "https", false, "203.0.113.9", false},
		{"direct TLS", "203.0.113.9:4000", "", "", true, "203.0.113.9", true},
		{"one trusted proxy", "10.0.0.2:5000", "198.51.100.7", "https", false, "198.51.100.7", true},
		{"client-supplied entry on the left is ignored", "10.0.0.2:5000", "6.6.6.6, 198.51.100.7", "http", false, "198.51.100.7", false},
		{"chain of trusted proxies", "10.0.0.2:5000", "198.51.100.7, 10.0.0.3", "", false, "198.51.100.7", false},
		{"garbage on the right stops the walk", "10.0.0.2:5000", "6.6.6.6, not-an-ip", "", false, "10.0.0.2", false},
		{"all hops trusted", "10.0.0.2:5000", "10.0.0.4", "", false, "10.0.0.4", false},
		{"IPv6 trusted peer", "[::1]:5000", "2001:db8::5", "", false, "2001:db8::5", false},
		{"first X-Forwarded-Proto wins", "10.0.0.2:5000", "198.51.100.7", "https, http", false, "198.51.100.7", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = c.remote
			if c.xff != "" {
				r.Header.Set("X-Forwarded-For", c.xff)
			}
			if c.proto != "" {
				r.Header.Set("X-Forwarded-Proto", c.proto)
			}
			if c.tls {
				r.TLS = &tls.ConnectionState{}
			}
			ci := p.Resolve(r)
			if ci.IP.String() != c.wantIP || ci.Secure != c.wantSecure {
				t.Fatalf("got %v secure=%v, want %s secure=%v", ci.IP, ci.Secure, c.wantIP, c.wantSecure)
			}
		})
	}
}

func TestDevice(t *testing.T) {
	cases := []struct{ ua, os, name string }{
		{"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36", OSAndroid, "Android 15 Pixel 9"},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)", OSiOS, "iPhone (iOS 17.0)"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64)", OSWindows, "Windows 10/11"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", OSMacOS, "macOS 10.15.7"},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0", OSLinux, "Linux PC"},
		{"curl/8.0", OSOther, ""},
		{"", OSOther, ""},
	}
	for _, c := range cases {
		if os, name := DeviceOS(c.ua), DeviceName(c.ua); os != c.os || name != c.name {
			t.Errorf("%q: got %q %q, want %q %q", c.ua, os, name, c.os, c.name)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(3, time.Hour, true)
	for i := range 3 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("request %d refused within the burst", i+1)
		}
	}
	ok, wait := l.Allow("a")
	if ok || wait < 10*time.Minute {
		t.Fatalf("4th request: ok=%v wait=%v, want refused with ~20m wait", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("another key shares the bucket")
	}
	if ok, _ := NewLimiter(1, time.Hour, false).Allow("a"); !ok {
		t.Fatal("disabled limiter refused")
	}
	var nilLimiter *Limiter
	if ok, _ := nilLimiter.Allow("a"); !ok {
		t.Fatal("nil limiter refused")
	}
}

func TestLimiterRefills(t *testing.T) {
	l := NewLimiter(2, 100*time.Millisecond, true) // one token per 50 ms
	l.Allow("a")
	l.Allow("a")
	ok, wait := l.Allow("a")
	if ok || wait <= 0 || wait > 50*time.Millisecond {
		t.Fatalf("3rd request: ok=%v wait=%v, want refused with up to 50ms wait", ok, wait)
	}
	time.Sleep(wait)
	if ok, wait := l.Allow("a"); !ok {
		t.Fatalf("after the wait: refused, wait %v", wait)
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("refill went past one token")
	}
	time.Sleep(150 * time.Millisecond)
	l.Prune()
	if n := len(l.buckets); n != 0 {
		t.Fatalf("Prune kept %d full buckets", n)
	}
}

func TestBackoff(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := NewBackoff()
	b.now = func() time.Time { return now }

	for range 3 {
		b.Fail("bob")
	}
	if w := b.Wait("bob"); w != 0 {
		t.Fatalf("after 3 free failures: wait %v, want 0", w)
	}
	b.Fail("bob")
	if w := b.Wait("bob"); w != time.Second {
		t.Fatalf("4th failure: wait %v, want 1s", w)
	}
	b.Fail("bob")
	b.Fail("bob")
	if w := b.Wait("bob"); w != 4*time.Second {
		t.Fatalf("6th failure: wait %v, want 4s", w)
	}
	for range 40 {
		b.Fail("bob")
	}
	if w := b.Wait("bob"); w != 15*time.Minute {
		t.Fatalf("many failures: wait %v, want the 15m cap", w)
	}
	if b.Wait("alice") != 0 {
		t.Fatal("unrelated account delayed")
	}
	now = now.Add(2 * time.Hour)
	if b.Wait("bob") != 0 {
		t.Fatal("failures not forgotten after ResetAfter")
	}
	b.Fail("carol")
	b.Reset("carol")
	if _, ok := b.state["carol"]; ok {
		t.Fatal("Reset left state")
	}
	b.Fail("dave")
	now = now.Add(2 * time.Hour)
	b.Prune()
	if len(b.state) != 0 {
		t.Fatalf("Prune kept stale entries: %v", b.state)
	}
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	m := NewSessions(st, time.Hour, 3*time.Hour, "auto", nil)
	m.now = func() time.Time { return now }

	if _, err := st.W.Exec(`INSERT INTO users (username, hashed_password, role_id, created_at, updated_at)
		VALUES ('alice', 'x', (SELECT id FROM roles WHERE name='user'), ?, ?)`, store.NewTime(now), store.NewTime(now)); err != nil {
		t.Fatal(err)
	}
	u, _ := store.GetUserByUsername(ctx, st.R, "alice")

	r := httptest.NewRequest("POST", "/auth/login", nil)
	r.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
	r = r.WithContext(WithClientInfo(r.Context(), ClientInfo{IP: netip.MustParseAddr("192.168.1.20")}))
	token, expires, err := m.Create(ctx, r, u, "user.login")
	if err != nil {
		t.Fatal(err)
	}
	if !expires.Equal(now.Add(3 * time.Hour)) {
		t.Fatalf("cookie expiry %v, want the absolute lifetime", expires)
	}
	var stored []byte
	_ = st.R.QueryRow(`SELECT token_hash FROM sessions`).Scan(&stored)
	if strings.Contains(string(stored), token) || len(stored) != 32 {
		t.Fatal("token stored in plain text; want only its SHA-256")
	}

	p, err := m.Authenticate(ctx, token)
	if err != nil || p.User.Username != "alice" {
		t.Fatalf("Authenticate: %v %+v", err, p)
	}
	list, _ := m.List(ctx, u.ID)
	if len(list) != 1 || list[0].DeviceName.String != "Windows 10/11" || list[0].IPAddress.String != "192.168.1.20" {
		t.Fatalf("session metadata: %+v", list)
	}

	// Activity within the idle timeout keeps the session alive...
	now = now.Add(50 * time.Minute)
	if _, err := m.Authenticate(ctx, token); err != nil {
		t.Fatalf("after 50m: %v", err)
	}
	now = now.Add(50 * time.Minute)
	if _, err := m.Authenticate(ctx, token); err != nil {
		t.Fatalf("after 100m with activity: %v", err)
	}
	// ...but not past the absolute lifetime.
	now = now.Add(85 * time.Minute)
	if _, err := m.Authenticate(ctx, token); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("past the absolute lifetime: %v, want ErrNotFound", err)
	}

	// Idle expiry.
	token2, _, _ := m.Create(ctx, r, u, "")
	now = now.Add(61 * time.Minute)
	if _, err := m.Authenticate(ctx, token2); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("idle session still valid: %v", err)
	}

	// Rotation invalidates the old token.
	token3, _, _ := m.Create(ctx, r, u, "")
	p3, _ := m.Authenticate(ctx, token3)
	token4, _, err := m.Rotate(ctx, r, p3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Authenticate(ctx, token3); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("old token works after rotation")
	}
	if _, err := m.Authenticate(ctx, token4); err != nil {
		t.Fatalf("rotated token: %v", err)
	}

	if n, err := m.Cleanup(ctx); err != nil || n < 2 {
		t.Fatalf("Cleanup removed %d (%v), want the expired sessions", n, err)
	}
}

func TestCookie(t *testing.T) {
	m := NewSessions(nil, time.Hour, 2*time.Hour, "auto", nil)
	for _, c := range []struct {
		secure   bool
		wantName string
	}{{false, CookiePlainName}, {true, CookieSecureName}} {
		r := httptest.NewRequest("GET", "/", nil)
		r = r.WithContext(WithClientInfo(r.Context(), ClientInfo{Secure: c.secure}))
		w := httptest.NewRecorder()
		m.SetCookie(w, r, "tok", time.Now().Add(time.Hour))
		ck := w.Result().Cookies()[0]
		if ck.Name != c.wantName || ck.Secure != c.secure || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" {
			t.Errorf("secure=%v: cookie %+v", c.secure, ck)
		}
	}
	m.CookieSecure = "true"
	r := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	m.SetCookie(w, r, "tok", time.Now().Add(time.Hour))
	if ck := w.Result().Cookies()[0]; ck.Name != CookieSecureName || !ck.Secure {
		t.Errorf("COOKIE_SECURE=true over plain HTTP: %+v", ck)
	}

	r = httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookiePlainName, Value: "plain"})
	r.AddCookie(&http.Cookie{Name: CookieSecureName, Value: "secure"})
	if got := TokenFromRequest(r); got != "secure" {
		t.Fatalf("TokenFromRequest = %q, want the __Host- cookie", got)
	}
}
