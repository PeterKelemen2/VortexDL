package manager

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Channels and the GitHub repositories they come from.
const (
	ChannelStable  = "stable"
	ChannelNightly = "nightly"
)

var channelRepos = map[string]string{
	ChannelStable:  "yt-dlp/yt-dlp",
	ChannelNightly: "yt-dlp/yt-dlp-nightly-builds",
}

// DefaultReleasesURL is GitHub's API.
const DefaultReleasesURL = "https://api.github.com"

// maxListing caps the releases API response; maxSmallFile caps the
// checksum and signature files.
const (
	maxListing   = 8 << 20
	maxSmallFile = 1 << 20
	listPerPage  = 50
)

// Release is one yt-dlp release.
type Release struct {
	Version     string           `json:"version"`
	Channel     string           `json:"channel"`
	PublishedAt time.Time        `json:"published_at"`
	Title       string           `json:"title"`
	NotesURL    string           `json:"notes_url"`
	Assets      map[string]Asset `json:"assets"`
}

// Asset is a downloadable file of a release.
type Asset struct {
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"html_url"`
	Draft       bool      `json:"draft"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// upstreamError marks failures talking to GitHub.
type upstreamError struct{ err error }

func (e *upstreamError) Error() string { return e.err.Error() }
func (e *upstreamError) Unwrap() error { return e.err }

// client talks to GitHub. Downloads may only go to GitHub's own hosts (or,
// in tests, to the configured releases server).
type client struct {
	base      string
	token     string
	http      *http.Client
	allowHost func(host string) bool
}

func newClient(base, token string, timeout time.Duration) *client {
	base = strings.TrimRight(base, "/")
	c := &client{base: base, token: token}
	u, _ := url.Parse(base)
	custom := base != DefaultReleasesURL
	c.allowHost = func(host string) bool {
		if custom && u != nil && host == u.Host {
			return true
		}
		return isGitHubHost(host)
	}
	c.http = &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConns:          4,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return c.checkURL(req.URL)
		},
	}
	return c
}

// isGitHubHost reports whether host is GitHub's API, site or asset CDN.
// These are always fetched over HTTPS.
func isGitHubHost(host string) bool {
	return host == "github.com" || host == "api.github.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

func (c *client) checkURL(u *url.URL) error {
	if !c.allowHost(u.Host) {
		return fmt.Errorf("refusing to download from %s", u.Host)
	}
	if u.Scheme != "https" && (c.base == DefaultReleasesURL || isGitHubHost(u.Host)) {
		return fmt.Errorf("refusing a non-HTTPS URL")
	}
	return nil
}

func (c *client) get(ctx context.Context, rawURL string, api bool) (*http.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if err := c.checkURL(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "VortexDL")
	if api {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		// GITHUB_TOKEN is a common variable name: a custom release server
		// never gets it, only GitHub's API (always over HTTPS).
		if c.token != "" && u.Host == "api.github.com" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, &upstreamError{err}
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		msg := res.Status
		if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests {
			msg += " (rate limit? set GITHUB_TOKEN)"
		}
		return nil, &upstreamError{fmt.Errorf("%s: %s", u.Path, msg)}
	}
	return res, nil
}

// releases lists the newest releases of a channel, newest first. Tags that
// aren't yt-dlp versions, and drafts, are skipped.
func (c *client) releases(ctx context.Context, channel string) ([]Release, error) {
	repo, ok := channelRepos[channel]
	if !ok {
		return nil, fmt.Errorf("unknown channel %q", channel)
	}
	res, err := c.get(ctx, fmt.Sprintf("%s/repos/%s/releases?per_page=%d", c.base, repo, listPerPage), true)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var raw []ghRelease
	if err := json.NewDecoder(io.LimitReader(res.Body, maxListing)).Decode(&raw); err != nil {
		return nil, &upstreamError{fmt.Errorf("releases list: %w", err)}
	}
	out := make([]Release, 0, len(raw))
	for _, r := range raw {
		if r.Draft || !ValidVersion(r.TagName) {
			continue
		}
		rel := Release{
			Version: r.TagName, Channel: channel, PublishedAt: r.PublishedAt.UTC(),
			Title: r.Name, NotesURL: r.HTMLURL, Assets: map[string]Asset{},
		}
		switch {
		case !strings.HasPrefix(rel.NotesURL, "https://github.com/") && c.base == DefaultReleasesURL:
			rel.NotesURL = "https://github.com/" + repo + "/releases/tag/" + r.TagName
		case !webURL(rel.NotesURL):
			rel.NotesURL = "" // the UI links it: no javascript: or data: URLs from a mirror
		}
		for _, a := range r.Assets {
			rel.Assets[a.Name] = Asset{URL: a.URL, Size: a.Size}
		}
		out = append(out, rel)
	}
	sortReleases(out)
	return out, nil
}

// webURL reports whether s is an absolute http(s) URL.
func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func sortReleases(rs []Release) {
	for i := 1; i < len(rs); i++ {
		for k := i; k > 0 && Compare(rs[k].Version, rs[k-1].Version) > 0; k-- {
			rs[k], rs[k-1] = rs[k-1], rs[k]
		}
	}
}

// small downloads a checksum or signature file.
func (c *client) small(ctx context.Context, rawURL string) ([]byte, error) {
	res, err := c.get(ctx, rawURL, false)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxSmallFile+1))
	if err != nil {
		return nil, &upstreamError{err}
	}
	if len(b) > maxSmallFile {
		return nil, fmt.Errorf("%s is larger than expected", rawURL)
	}
	return b, nil
}

// errTooLarge is returned when an asset exceeds the size cap.
var errTooLarge = errors.New("asset too large")

// download streams an asset into f, at most limit bytes, and returns its
// SHA-256. progress is called with the bytes written so far.
func (c *client) download(ctx context.Context, rawURL string, f *os.File, limit int64, progress func(int64)) ([]byte, error) {
	res, err := c.get(ctx, rawURL, false)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.ContentLength > limit {
		return nil, errTooLarge
	}
	h := sha256.New()
	w := &countingWriter{w: io.MultiWriter(f, h), progress: progress}
	n, err := io.Copy(w, io.LimitReader(res.Body, limit+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &upstreamError{err}
	}
	if n > limit {
		return nil, errTooLarge
	}
	return sumOf(h), nil
}

func sumOf(h hash.Hash) []byte { return h.Sum(nil) }

type countingWriter struct {
	w        io.Writer
	n        int64
	progress func(int64)
	last     time.Time
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	if c.progress != nil && time.Since(c.last) >= 250*time.Millisecond {
		c.last = time.Now()
		c.progress(c.n)
	}
	return n, err
}
