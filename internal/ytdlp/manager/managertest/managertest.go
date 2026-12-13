// Package managertest is a fake GitHub releases API for the yt-dlp
// manager's tests. Releases are signed with a key generated per server;
// pass KeyRing as manager.Config.KeyRing and URL as Config.ReleasesURL.
//
// It doesn't import the manager, so the manager's own tests can use it.
package managertest

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/pgp"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

// Asset is the one-file build's asset name for amd64. The tests use it
// through manager.Config.Asset (YTDLP_ASSET).
const Asset = "yt-dlp_linux"

// ArchiveAsset is the one-folder build's asset name for amd64, the manager's
// default there (set manager.Config.Arch to "amd64", or Asset to this).
const ArchiveAsset = "yt-dlp_linux.zip"

// Release is one fake release.
type Release struct {
	Version     string
	Title       string // default "yt-dlp <version>"
	PublishedAt time.Time
	Draft       bool
	// Binary is the asset's content; nil means FakeBinary(Version), or
	// FakeArchive(Version, AssetName) when AssetName ends in ".zip".
	Binary []byte
	// AssetName defaults to Asset.
	AssetName string
	// ReportedSize, when non-zero, is the size the listing claims.
	ReportedSize int64
	// HideLength streams the asset without a Content-Length.
	HideLength bool

	// BadChecksum lists a wrong SHA-256 for the binary.
	BadChecksum bool
	// BadSignature signs SHA2-256SUMS with another key.
	BadSignature bool
	// NoSignature leaves SHA2-256SUMS.sig out of the release.
	NoSignature bool
}

// Server is the fake API.
type Server struct {
	*httptest.Server
	// KeyRing verifies this server's releases.
	KeyRing []*pgp.PublicKey

	signer, other signingKey

	mu       sync.Mutex
	releases map[string][]Release // by channel

	down      atomic.Bool
	listCalls atomic.Int64
	downloads atomic.Int64
}

var repos = map[string]string{
	"yt-dlp/yt-dlp":                "stable",
	"yt-dlp/yt-dlp-nightly-builds": "nightly",
}

// New starts a server with no releases; it is closed when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	keys := testKeys()
	s := &Server{releases: map[string][]Release{}, signer: keys[0], other: keys[1]}
	s.KeyRing = []*pgp.PublicKey{s.signer.pub}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

type signingKey struct {
	priv *rsa.PrivateKey
	pub  *pgp.PublicKey
}

// testKeys are the signer's key and an attacker's key. RSA keys are slow to
// make, so every server in a test binary shares the same two.
var testKeys = sync.OnceValue(func() [2]signingKey {
	var out [2]signingKey
	for i := range out {
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		out[i] = signingKey{priv, pgp.NewPublicKey(&priv.PublicKey, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))}
	}
	return out
})

// FakeBinary is the fake yt-dlp (ytdlptest.Script) printing version for
// --version, so a verified install also runs jobs.
func FakeBinary(version string) []byte {
	return []byte(strings.Replace(ytdlptest.Script, `echo "`+ytdlptest.Version+`"`, `echo "`+version+`"`, 1))
}

// FakeArchive is a one-folder build named asset (a .zip): the program,
// named like the asset without ".zip", and an _internal folder. The
// program is FakeBinary(version), but exits 9 when _internal isn't next to
// it, as the real one can't start without it.
func FakeArchive(version, asset string) []byte {
	prog := strings.Replace(string(FakeBinary(version)), "#!/bin/sh\n",
		"#!/bin/sh\n[ -f \"$(dirname \"$0\")/_internal/base_library.zip\" ] || { echo 'no _internal' >&2; exit 9; }\n", 1)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, mode uint32, data string) {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(fs.FileMode(mode))
		w, err := zw.CreateHeader(h)
		if err != nil {
			panic(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			panic(err)
		}
	}
	add("_internal/", 0o755|uint32(fs.ModeDir), "")
	add("_internal/base_library.zip", 0o644, "python")
	add("_internal/lib-dynload/_ssl.so", 0o755, "elf")
	add(strings.TrimSuffix(asset, ".zip"), 0o755, prog)
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// Add publishes a release in a channel ("stable" or "nightly").
func (s *Server) Add(channel string, r Release) {
	if r.AssetName == "" {
		r.AssetName = Asset
	}
	if r.Binary == nil {
		r.Binary = FakeBinary(r.Version)
		if strings.HasSuffix(r.AssetName, ".zip") {
			r.Binary = FakeArchive(r.Version, r.AssetName)
		}
	}
	if r.Title == "" {
		r.Title = "yt-dlp " + r.Version
	}
	if r.PublishedAt.IsZero() {
		r.PublishedAt = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	}
	s.mu.Lock()
	s.releases[channel] = append(s.releases[channel], r)
	s.mu.Unlock()
}

// SetDown makes every request fail with 503 (GitHub unreachable).
func (s *Server) SetDown(down bool) { s.down.Store(down) }

// ListCalls is the number of release-list requests served.
func (s *Server) ListCalls() int64 { return s.listCalls.Load() }

// Downloads is the number of binary downloads served.
func (s *Server) Downloads() int64 { return s.downloads.Load() }

func (s *Server) find(channel, version string) (Release, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.releases[channel] {
		if r.Version == version {
			return r, true
		}
	}
	return Release{}, false
}

func (s *Server) sums(r Release) []byte {
	sum := sha256.Sum256(r.Binary)
	if r.BadChecksum {
		sum = sha256.Sum256(append([]byte("tampered"), r.Binary...))
	}
	return fmt.Appendf(nil, "%s  %s\n%s  yt-dlp.tar.gz\n", hex.EncodeToString(sum[:]), r.AssetName, strings.Repeat("0", 64))
}

func (s *Server) sig(r Release) []byte {
	key := s.signer
	if r.BadSignature {
		key = s.other
	}
	sig, err := pgp.Sign(key.priv, key.pub, s.sums(r), r.PublishedAt)
	if err != nil {
		panic(err)
	}
	return sig
}

func (s *Server) serve(w http.ResponseWriter, req *http.Request) {
	if s.down.Load() {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	path := req.URL.Path
	if rest, ok := strings.CutPrefix(path, "/repos/"); ok {
		repo, ok := strings.CutSuffix(rest, "/releases")
		channel, known := repos[repo]
		if !ok || !known {
			http.NotFound(w, req)
			return
		}
		s.listCalls.Add(1)
		s.list(w, channel)
		return
	}
	// /download/<channel>/<version>/<name>
	parts := strings.Split(strings.TrimPrefix(path, "/download/"), "/")
	if len(parts) != 3 {
		http.NotFound(w, req)
		return
	}
	r, ok := s.find(parts[0], parts[1])
	if !ok {
		http.NotFound(w, req)
		return
	}
	switch parts[2] {
	case "SHA2-256SUMS":
		w.Write(s.sums(r))
	case "SHA2-256SUMS.sig":
		w.Write(s.sig(r))
	case r.AssetName:
		s.downloads.Add(1)
		if r.HideLength {
			// Two writes with a flush in between force chunked encoding.
			half := len(r.Binary) / 2
			w.Write(r.Binary[:half])
			w.(http.Flusher).Flush()
			w.Write(r.Binary[half:])
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(r.Binary)))
		w.Write(r.Binary)
	default:
		http.NotFound(w, req)
	}
}

type ghAsset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"browser_download_url"`
}

func (s *Server) list(w http.ResponseWriter, channel string) {
	s.mu.Lock()
	rels := append([]Release(nil), s.releases[channel]...)
	s.mu.Unlock()
	out := []map[string]any{}
	for i := len(rels) - 1; i >= 0; i-- { // newest added first, like GitHub
		r := rels[i]
		base := fmt.Sprintf("%s/download/%s/%s/", s.URL, channel, r.Version)
		size := int64(len(r.Binary))
		if r.ReportedSize != 0 {
			size = r.ReportedSize
		}
		assets := []ghAsset{
			{Name: r.AssetName, Size: size, URL: base + r.AssetName},
			{Name: "SHA2-256SUMS", Size: int64(len(s.sums(r))), URL: base + "SHA2-256SUMS"},
		}
		if !r.NoSignature {
			assets = append(assets, ghAsset{Name: "SHA2-256SUMS.sig", Size: 119, URL: base + "SHA2-256SUMS.sig"})
		}
		out = append(out, map[string]any{
			"tag_name": r.Version, "name": r.Title, "draft": r.Draft,
			"html_url":     "https://github.com/yt-dlp/yt-dlp/releases/tag/" + r.Version,
			"published_at": r.PublishedAt.Format(time.RFC3339),
			"assets":       assets,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
