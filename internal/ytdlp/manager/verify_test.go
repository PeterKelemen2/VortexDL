package manager

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
)

// testdata holds SHA2-256SUMS and SHA2-256SUMS.sig of yt-dlp 2026.11.23, as
// published on GitHub.
func readTestdata(t *testing.T) (sums, sig []byte) {
	t.Helper()
	sums, err := os.ReadFile(filepath.Join("testdata", "SHA2-256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err = os.ReadFile(filepath.Join("testdata", "SHA2-256SUMS.sig"))
	if err != nil {
		t.Fatal(err)
	}
	return sums, sig
}

func TestEmbeddedKeyVerifiesRealRelease(t *testing.T) {
	kr, err := DefaultKeyRing()
	if err != nil {
		t.Fatal(err)
	}
	sums, sig := readTestdata(t)
	if err := verifySignature(kr, sums, sig); err != nil {
		t.Fatalf("the real 2026.11.23 checksum file doesn't verify: %v", err)
	}
}

func TestEmbeddedKeyRejectsChangedChecksumFile(t *testing.T) {
	kr, err := DefaultKeyRing()
	if err != nil {
		t.Fatal(err)
	}
	sums, sig := readTestdata(t)
	i := strings.Index(string(sums), "  yt-dlp_linux\n") - 1 // last hex digit of yt-dlp_linux's hash
	changed := append([]byte(nil), sums...)
	changed[i] ^= 1
	if err := verifySignature(kr, changed, sig); err == nil {
		t.Fatal("a one-byte change to SHA2-256SUMS still verifies")
	}
	if err := verifySignature(kr, sums, sig[:len(sig)-1]); err == nil {
		t.Fatal("a truncated signature verifies")
	}
}

func TestOtherKeyRejectsRealRelease(t *testing.T) {
	gh := managertest.New(t)
	sums, sig := readTestdata(t)
	if err := verifySignature(gh.KeyRing, sums, sig); err == nil {
		t.Fatal("the test key verifies yt-dlp's signature")
	}
	if err := verifySignature(openpgp.EntityList{}, sums, sig); err == nil {
		t.Fatal("an empty key ring verifies")
	}
}

func TestChecksumForRealFile(t *testing.T) {
	sums, _ := readTestdata(t)
	cases := map[string]string{
		"yt-dlp_linux":         "249ddb058234276bc449b9cd9492aad9f133bda5923c61a9e39983ae114ef17d",
		"yt-dlp_linux_aarch64": "fb847a2e4a9ddc8cf5fcfb4bb7f42ba8969ecf72068def0278074f9d300bd13c",
		"yt-dlp":               "e8665ed64d6b9172773e812f891fb707a0cb1ee8d9ef4fc1acb00cabee4c5256",
	}
	for name, want := range cases {
		got, ok := checksumFor(sums, name)
		if !ok || hex.EncodeToString(got) != want {
			t.Errorf("checksumFor(%s) = %x, %v; want %s", name, got, ok, want)
		}
	}
	for _, name := range []string{"yt-dlp_linu", "nope", ""} {
		if _, ok := checksumFor(sums, name); ok {
			t.Errorf("checksumFor(%q) found a hash", name)
		}
	}
}

func TestChecksumForFormats(t *testing.T) {
	h := strings.Repeat("ab", 32)
	cases := []struct {
		sums string
		ok   bool
	}{
		{h + "  yt-dlp_linux\n", true},
		{h + " *yt-dlp_linux\n", true}, // binary-mode marker
		{"\n\n" + h + "  yt-dlp_linux", true},
		{h[:62] + "  yt-dlp_linux\n", false}, // short hash
		{strings.Repeat("zz", 32) + "  yt-dlp_linux\n", false},
		{h + "  yt-dlp_linux.zip\n", false},
		{"yt-dlp_linux\n", false},
	}
	for _, c := range cases {
		if _, ok := checksumFor([]byte(c.sums), "yt-dlp_linux"); ok != c.ok {
			t.Errorf("checksumFor(%q) ok = %v, want %v", c.sums, ok, c.ok)
		}
	}
}

func TestValidVersion(t *testing.T) {
	valid := []string{"2026.11.20", "2026.11.20.1", "2026.11.20.234512", "0000.00.00"}
	invalid := []string{
		"", "v2026.11.20", "2026.11.2", "2026.1.20", "26.11.20", "2026.11.20.", "2026.11.20.x",
		"2026-11-20", "2026.11.20\n", " 2026.11.20", "../2026.11.20", "2026.11.20/..", "latest",
		"2026.11.20." + strings.Repeat("1", 22), // more than 32 bytes
		"２０２６.11.20",
	}
	for _, v := range valid {
		if !ValidVersion(v) {
			t.Errorf("ValidVersion(%q) = false", v)
		}
	}
	for _, v := range invalid {
		if ValidVersion(v) {
			t.Errorf("ValidVersion(%q) = true", v)
		}
	}
}

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2026.11.20", "2026.11.20", 0},
		{"2026.11.20", "2026.11.21", -1},
		{"2026.12.01", "2026.11.30", 1},
		{"2027.01.01", "2026.12.31", 1},
		{"2026.11.20", "2026.11.20.5", -1},   // a nightly build follows its date
		{"2026.11.20.10", "2026.11.20.9", 1}, // numbers, not strings
		{"2026.11.20.0", "2026.11.20", 0},
		{"2026.09.01", "2026.9.1", 0},
	}
	for _, c := range cases {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
		if got := Compare(c.b, c.a); got != -c.want {
			t.Errorf("Compare(%s, %s) = %d, want %d", c.b, c.a, got, -c.want)
		}
	}
}

func TestReleaseListIgnoresStrangeTags(t *testing.T) {
	e := newEnv(t, nil)
	e.add("2026.10.10")
	for _, tag := range []string{"v2026.11.20", "latest", "2026.11.20; rm -rf /", "../../etc/passwd", "2026.11.20/x"} {
		e.gh.Add(ChannelStable, managertest.Release{Version: tag})
	}
	e.gh.Add(ChannelStable, managertest.Release{Version: "2026.12.24", Draft: true})
	e.add("2026.11.01", "2026.09.01") // out of order on purpose
	list, err := e.m.Releases(e.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range list.Items {
		got = append(got, r.Version)
	}
	if strings.Join(got, ",") != "2026.11.01,2026.10.10,2026.09.01" {
		t.Fatalf("releases = %v", got)
	}
}

// TestDownloadHostAllowList checks the client with GitHub's real API base:
// no request is made, the URLs are only checked.
func TestDownloadHostAllowList(t *testing.T) {
	c := newClient(DefaultReleasesURL, "", 0)
	allowed := []string{
		"https://api.github.com/repos/yt-dlp/yt-dlp/releases",
		"https://github.com/yt-dlp/yt-dlp/releases/download/2026.11.23/yt-dlp_linux",
		"https://objects.githubusercontent.com/github-production-release-asset/1",
		"https://release-assets.githubusercontent.com/x",
	}
	refused := []string{
		"http://github.com/yt-dlp/yt-dlp/releases/download/2026.11.23/yt-dlp_linux",
		"http://objects.githubusercontent.com/x",
		"https://evil.example/yt-dlp_linux",
		"https://github.com.evil.example/x",
		"https://evilgithubusercontent.com/x",
		"https://githubusercontent.com.evil.example/x",
		"https://github.com@evil.example/x",
		"https://github.com:8443/x",
		"https://127.0.0.1/x",
		"file:///etc/passwd",
	}
	for _, raw := range allowed {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.checkURL(u); err != nil {
			t.Errorf("checkURL(%s) = %v, want allowed", raw, err)
		}
	}
	for _, raw := range refused {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.checkURL(u); err == nil {
			t.Errorf("checkURL(%s) allowed", raw)
		}
		if _, err := c.small(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("small(%s) = %v, want a refusal before any request", raw, err)
		}
	}
}

// A custom releases URL (tests, mirrors) adds only its own host.
func TestCustomReleasesHostAllowList(t *testing.T) {
	c := newClient("http://127.0.0.1:9999/", "", 0)
	for raw, ok := range map[string]bool{
		"http://127.0.0.1:9999/download/x":       true,
		"https://github.com/x":                   true,
		"http://github.com/x":                    false, // GitHub hosts always need HTTPS
		"http://objects.githubusercontent.com/x": false,
		"http://127.0.0.1:9998/download/x":       false,
		"http://localhost:9999/download/x":       false,
		"https://evil.example/yt-dlp_linux":      false,
	} {
		u, _ := url.Parse(raw)
		if err := c.checkURL(u); (err == nil) != ok {
			t.Errorf("checkURL(%s) = %v, want allowed=%v", raw, err, ok)
		}
	}
}

// A redirect to a host outside the allow-list is not followed.
func TestDownloadRedirectToOtherHostRefused(t *testing.T) {
	var hit atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Store(true)
		w.Write([]byte("payload"))
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/payload", http.StatusFound)
	}))
	defer origin.Close()

	c := newClient(origin.URL, "", 0)
	f, err := os.Create(filepath.Join(t.TempDir(), "bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := c.download(context.Background(), origin.URL+"/asset", f, 1<<20, nil); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("download through a redirect = %v, want a refusal", err)
	}
	if hit.Load() {
		t.Fatal("the other host was contacted")
	}
}
