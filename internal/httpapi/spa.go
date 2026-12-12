package httpapi

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

// spa serves the built frontend. Paths that aren't files get index.html, so
// client-side routes such as /settings work on reload. Missing files under
// assets/ get 404 instead, so a stale asset URL fails clearly.
type spa struct {
	fsys fs.FS
}

func newSPA(fsys fs.FS) http.Handler { return &spa{fsys: fsys} }

func (s *spa) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name != "" && name != "index.html" && !hidden(name) && s.serveFile(w, r, name) {
		return
	}
	if strings.HasPrefix(name, "assets/") {
		http.NotFound(w, r)
		return
	}
	s.serveIndex(w, r)
}

// hidden reports whether any path segment starts with a dot (.gitkeep and similar).
func hidden(name string) bool {
	for _, seg := range strings.Split(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func (s *spa) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	if fi, err := fs.Stat(s.fsys, name); err != nil || fi.IsDir() {
		return false
	}
	h := w.Header()
	if strings.HasPrefix(name, "assets/") {
		// Vite puts a content hash in every asset file name.
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	if ct := contentType(name); ct != "" {
		h.Set("Content-Type", ct)
	}
	h.Add("Vary", "Accept-Encoding")

	// Serve a pre-compressed copy (made at build time) when the client accepts it.
	served := name
	for _, enc := range []struct{ token, ext string }{{"br", ".br"}, {"gzip", ".gz"}} {
		if !acceptsEncoding(r, enc.token) {
			continue
		}
		if fi, err := fs.Stat(s.fsys, name+enc.ext); err == nil && !fi.IsDir() {
			served = name + enc.ext
			h.Set("Content-Encoding", enc.token)
			break
		}
	}
	return s.serveContent(w, r, served)
}

func (s *spa) serveIndex(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Type", "text/html; charset=utf-8")
	if !s.serveContent(w, r, "index.html") {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "The frontend is not built into this binary. Run `make web` and rebuild.\n")
	}
}

func (s *spa) serveContent(w http.ResponseWriter, r *http.Request, name string) bool {
	f, err := s.fsys.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	// Embedded files have no modification time; ETags come with the
	// pre-compressed build in phase 6.
	http.ServeContent(w, r, name, time.Time{}, rs)
	return true
}

func acceptsEncoding(r *http.Request, token string) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		enc, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(enc), token) {
			continue
		}
		// "br;q=0" explicitly refuses the encoding.
		return strings.ReplaceAll(strings.TrimSpace(params), " ", "") != "q=0"
	}
	return false
}

// contentType is the type a static file is served with. The web app manifest
// isn't in Go's built-in table, and the distroless image has no mime.types.
func contentType(name string) string {
	if path.Ext(name) == ".webmanifest" {
		return "application/manifest+json"
	}
	return mime.TypeByExtension(path.Ext(name))
}
