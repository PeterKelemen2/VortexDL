package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

var testFS = fstest.MapFS{
	"index.html":           {Data: []byte("<!doctype html><title>app</title>")},
	"favicon.ico":          {Data: []byte("ico")},
	"assets/app-abc.js":    {Data: []byte("console.log(1)")},
	"assets/app-abc.js.br": {Data: []byte("BROTLI")},
	".gitkeep":             {Data: []byte("")},
}

func newTestHandler(db Pinger, static fstest.MapFS) http.Handler {
	return New(Deps{DB: db, Log: slog.New(slog.DiscardHandler), Version: "1.2.3", Static: static})
}

func do(h http.Handler, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("not an error body: %q", rec.Body.String())
	}
	return body.Error.Code
}

func TestHealth(t *testing.T) {
	rec := do(newTestHandler(fakeDB{}, testFS), "GET", "/health", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"1.2.3"`) {
		t.Fatalf("health: %d %s", rec.Code, rec.Body)
	}
	rec = do(newTestHandler(fakeDB{err: errors.New("down")}, testFS), "GET", "/health", nil)
	if rec.Code != 503 || errorCode(t, rec) != "database_unavailable" {
		t.Fatalf("health with DB down: %d %s", rec.Code, rec.Body)
	}
	rec = do(newTestHandler(fakeDB{}, testFS), "POST", "/health", nil)
	if rec.Code != 405 || errorCode(t, rec) != "method_not_allowed" {
		t.Fatalf("POST /health: %d %s", rec.Code, rec.Body)
	}
}

func TestSecurityHeadersEverywhere(t *testing.T) {
	h := newTestHandler(fakeDB{}, testFS)
	for _, p := range []string{"/health", "/", "/settings", "/assets/app-abc.js", "/auth/nope"} {
		rec := do(h, "GET", p, nil)
		for _, name := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "X-Request-ID"} {
			if rec.Header().Get(name) == "" {
				t.Errorf("%s: missing %s", p, name)
			}
		}
	}
}

func TestOpenerPolicyOnlyInSecureContexts(t *testing.T) {
	h := newTestHandler(fakeDB{}, testFS)
	for _, tc := range []struct {
		target string
		want   bool
	}{
		{"http://192.168.1.10:8080/", false},
		{"http://vortex.lan/", false},
		{"https://vortex.lan/", true},
		{"http://localhost:8080/", true},
		{"http://app.localhost/", true},
		{"http://127.0.0.1:8080/", true},
		{"http://[::1]:8080/", true},
	} {
		rec := do(h, "GET", tc.target, nil)
		if got := rec.Header().Get("Cross-Origin-Opener-Policy") == "same-origin"; got != tc.want {
			t.Errorf("%s: COOP sent=%v, want %v", tc.target, got, tc.want)
		}
	}
}

func TestCrossOriginProtection(t *testing.T) {
	h := newTestHandler(fakeDB{}, testFS)
	rec := do(h, "POST", "/auth/login", map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rec.Code != 403 || errorCode(t, rec) != "cross_origin_request" {
		t.Fatalf("cross-site POST: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", "/auth/login", map[string]string{"Sec-Fetch-Site": "same-origin"})
	if rec.Code == 403 {
		t.Fatal("same-origin POST was blocked")
	}
	rec = do(h, "GET", "/health", map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rec.Code != 200 {
		t.Fatalf("cross-site GET should pass: %d", rec.Code)
	}
}

func TestAPIPathsGetJSON404(t *testing.T) {
	h := newTestHandler(fakeDB{}, testFS)
	for _, p := range []string{"/auth/me", "/jobs", "/jobs/1", "/events", "/admin/users", "/destinations", "/media/avatars/1/avatar"} {
		rec := do(h, "GET", p, nil)
		if rec.Code != 404 || errorCode(t, rec) != "not_found" {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
}

func TestSPA(t *testing.T) {
	h := newTestHandler(fakeDB{}, testFS)

	for _, p := range []string{"/", "/settings", "/login?redirect=/x", "/index.html"} {
		rec := do(h, "GET", p, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>app</title>") || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: %d cache=%q body=%q", p, rec.Code, rec.Header().Get("Cache-Control"), rec.Body)
		}
	}

	rec := do(h, "GET", "/assets/app-abc.js", nil)
	if rec.Code != 200 || rec.Body.String() != "console.log(1)" ||
		!strings.Contains(rec.Header().Get("Cache-Control"), "immutable") ||
		!strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("asset: %d %v %q", rec.Code, rec.Header(), rec.Body)
	}

	rec = do(h, "GET", "/assets/app-abc.js", map[string]string{"Accept-Encoding": "gzip, br"})
	if rec.Body.String() != "BROTLI" || rec.Header().Get("Content-Encoding") != "br" ||
		!strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("precompressed asset: %v %q", rec.Header(), rec.Body)
	}
	rec = do(h, "GET", "/assets/app-abc.js", map[string]string{"Accept-Encoding": "br;q=0"})
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatal("br served although the client refused it")
	}

	if rec := do(h, "GET", "/assets/missing-123.js", nil); rec.Code != 404 {
		t.Fatalf("missing asset: %d, want 404", rec.Code)
	}
	if rec := do(h, "GET", "/.gitkeep", nil); strings.Contains(rec.Body.String(), "gitkeep") || rec.Code != 200 {
		t.Fatalf("dotfile handling: %d %q", rec.Code, rec.Body)
	}
	// ServeMux redirects unclean paths to their cleaned form, which can't
	// leave the root; the cleaned path is then just an unknown page.
	if rec := do(h, "GET", "/../../etc/passwd", nil); rec.Code/100 != 3 || rec.Header().Get("Location") != "/etc/passwd" {
		t.Fatalf("traversal attempt: %d Location=%q, want a redirect to /etc/passwd", rec.Code, rec.Header().Get("Location"))
	}
	if rec := do(h, "GET", "/etc/passwd", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>app</title>") {
		t.Fatalf("/etc/passwd should get index.html: %d", rec.Code)
	}
	if rec := do(h, "DELETE", "/settings", map[string]string{"Sec-Fetch-Site": "same-origin"}); rec.Code != 405 {
		t.Fatalf("DELETE on page: %d", rec.Code)
	}
}

func TestNoFrontendBuilt(t *testing.T) {
	h := newTestHandler(fakeDB{}, fstest.MapFS{".gitkeep": {}})
	rec := do(h, "GET", "/", nil)
	body, _ := io.ReadAll(rec.Body)
	if rec.Code != 503 || !strings.Contains(string(body), "not built") {
		t.Fatalf("no frontend: %d %q", rec.Code, body)
	}
}

func TestPanicBecomes500(t *testing.T) {
	h := recoverPanics(slog.New(slog.DiscardHandler), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := do(h, "GET", "/", nil)
	if rec.Code != 500 || errorCode(t, rec) != "internal" {
		t.Fatalf("panic: %d %s", rec.Code, rec.Body)
	}
}

func TestAcceptsEncoding(t *testing.T) {
	cases := map[string]bool{"br": true, "gzip, br": true, "BR;q=0.5": true, "br;q=0": false, "br; q=0": false, "gzip": false, "": false}
	for hdr, want := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Encoding", hdr)
		if got := acceptsEncoding(r, "br"); got != want {
			t.Errorf("acceptsEncoding(%q) = %v, want %v", hdr, got, want)
		}
	}
}
