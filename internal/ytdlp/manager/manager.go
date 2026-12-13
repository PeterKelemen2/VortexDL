// Package manager installs and updates yt-dlp at runtime (plan §3.10).
//
// Releases come from GitHub. Before a downloaded binary is used, the
// release's SHA2-256SUMS must carry a valid signature from yt-dlp's signing
// key (embedded here), the binary's SHA-256 must match it, and
// `yt-dlp --version` must print the expected version. Only then is it moved
// into YTDLP_DIR/<version>/ and, optionally, activated.
//
// The manager's state lives in the settings table, so the server and the
// `vortexdl ytdlp` commands see the same thing; a lock file keeps two
// processes from installing at the same time. Jobs ask for the binary when
// they start, so switching versions needs no restart.
package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/pgp"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

// Auto-update modes.
const (
	ModeNotify  = "notify"
	ModeInstall = "install"
	ModeOff     = "off"
)

// Events sent to admins.
const (
	EventInstall         = "ytdlp_install"
	EventUpdateAvailable = "ytdlp_update_available"
	EventUpdated         = "ytdlp_updated"
)

// binaryName is the program's file name inside YTDLP_DIR/<version>/. A
// one-folder build also has its _internal folder there.
const binaryName = "yt-dlp"

// Error is a failure with a stable code (YtdlpError in the API).
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Errors for the HTTP layer.
var (
	ErrUnmanaged         = errors.New("YTDLP_PATH is set; the version manager is off")
	ErrInstallInProgress = errors.New("an install is already running")
	ErrVersionNotFound   = errors.New("no such release")
	ErrNotInstalled      = errors.New("version not installed")
	ErrInvalid           = errors.New("invalid value")
)

// Config configures the manager.
type Config struct {
	// Dir holds the installed versions (YTDLP_DIR).
	Dir string
	// ReleasesURL is GitHub's API, or a test server.
	ReleasesURL string
	// MaxBytes caps an asset download (YTDLP_MAX_BYTES).
	MaxBytes int64
	// Asset overrides the CPU-based asset choice (YTDLP_ASSET).
	Asset string
	// CheckTime is the nightly check's local time, "HH:MM".
	CheckTime string
	// CheckJitter is the random delay added to each scheduled check.
	CheckJitter time.Duration
	// GitHubToken raises GitHub's rate limit.
	GitHubToken string
	// RetryMin and RetryMax bound the first-run install back-off.
	RetryMin, RetryMax time.Duration
	// KeyRing verifies the checksum files; nil means yt-dlp's key.
	KeyRing []*pgp.PublicKey
	// Arch overrides runtime.GOARCH (tests).
	Arch string
}

// Publisher sends events to admins' open event streams.
type Publisher interface {
	PublishAdmins(name string, data any)
}

// Manager installs, activates and checks yt-dlp versions.
type Manager struct {
	cfg    Config
	st     *store.Store
	log    *slog.Logger
	pub    Publisher
	client *client
	kr     []*pgp.PublicKey
	now    func() time.Time

	// static is set when YTDLP_PATH is used: the manager is then off.
	static *ytdlp.StaticLocator

	// after is time.After; tests replace it to drive the scheduler.
	after func(time.Duration) <-chan time.Time
	// wg tracks the scheduler and background installs (Wait).
	wg sync.WaitGroup

	mu         sync.Mutex
	bg         context.Context
	installing bool
	progress   *Progress
	firstRun   *Error
	nextCheck  time.Time
	resched    chan struct{}
	onReady    []func()
}

// New returns a manager. pub may be nil (CLI).
func New(cfg Config, st *store.Store, pub Publisher, log *slog.Logger) (*Manager, error) {
	kr := cfg.KeyRing
	if kr == nil {
		var err error
		if kr, err = DefaultKeyRing(); err != nil {
			return nil, err
		}
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 200 << 20
	}
	if cfg.ReleasesURL == "" {
		cfg.ReleasesURL = DefaultReleasesURL
	}
	if cfg.CheckTime == "" {
		cfg.CheckTime = "00:00"
	}
	if cfg.RetryMin <= 0 {
		cfg.RetryMin = time.Minute
	}
	if cfg.RetryMax < cfg.RetryMin {
		cfg.RetryMax = time.Hour
	}
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return nil, fmt.Errorf("YTDLP_DIR %s: %w", cfg.Dir, err)
	}
	return &Manager{
		cfg: cfg, st: st, log: log, pub: pub, kr: kr, now: time.Now, after: time.After,
		client:  newClient(cfg.ReleasesURL, cfg.GitHubToken, 0),
		bg:      context.Background(),
		resched: make(chan struct{}, 1),
	}, nil
}

// NewUnmanaged returns a manager that only reports on a fixed binary
// (YTDLP_PATH, or yt-dlp on PATH).
func NewUnmanaged(path string) *Manager {
	return &Manager{static: &ytdlp.StaticLocator{Path: path}, now: time.Now, after: time.After,
		log: slog.New(slog.DiscardHandler), resched: make(chan struct{}, 1)}
}

// Managed reports whether the version manager is on.
func (m *Manager) Managed() bool { return m.static == nil }

// OnReady registers fn to run whenever a version becomes active (the job
// workers use it to start taking jobs).
func (m *Manager) OnReady(fn func()) {
	m.mu.Lock()
	m.onReady = append(m.onReady, fn)
	m.mu.Unlock()
}

func (m *Manager) notifyReady() {
	m.mu.Lock()
	fns := append([]func(){}, m.onReady...)
	m.mu.Unlock()
	m.setFirstRun(nil)
	m.reschedule()
	for _, fn := range fns {
		fn()
	}
}

func (m *Manager) publish(name string, data any) {
	if m.pub != nil {
		m.pub.PublishAdmins(name, data)
	}
}

// --------------------------------------------------------------- state

const stateKey = "ytdlp.state"

// State is the persisted manager state.
type State struct {
	Active        string     `json:"active,omitempty"`
	Previous      string     `json:"previous,omitempty"`
	Pinned        bool       `json:"pinned,omitempty"`
	Channel       string     `json:"channel"`
	AutoUpdate    string     `json:"auto_update"`
	Latest        string     `json:"latest,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
}

func (m *Manager) loadState(ctx context.Context, q store.Querier) (State, error) {
	s := State{Channel: ChannelStable, AutoUpdate: ModeNotify}
	if _, err := store.GetSetting(ctx, q, stateKey, &s); err != nil {
		return State{}, err
	}
	if s.Channel == "" {
		s.Channel = ChannelStable
	}
	if s.AutoUpdate == "" {
		s.AutoUpdate = ModeNotify
	}
	return s, nil
}

// LoadState returns the persisted state.
func (m *Manager) LoadState(ctx context.Context) (State, error) {
	if !m.Managed() {
		return State{}, ErrUnmanaged
	}
	return m.loadState(ctx, m.st.R)
}

func (m *Manager) binPath(version string) string {
	return filepath.Join(m.cfg.Dir, version, binaryName)
}

func (m *Manager) installed(version string) bool {
	if !ValidVersion(version) {
		return false
	}
	fi, err := os.Stat(m.binPath(version))
	return err == nil && fi.Mode().IsRegular()
}

// InstalledVersions lists the versions on disk, newest first.
func (m *Manager) InstalledVersions() []string {
	entries, err := os.ReadDir(m.cfg.Dir)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() && m.installed(e.Name()) {
			out = append(out, e.Name())
		}
	}
	for i := 1; i < len(out); i++ {
		for k := i; k > 0 && Compare(out[k], out[k-1]) > 0; k-- {
			out[k], out[k-1] = out[k-1], out[k]
		}
	}
	return out
}

// ------------------------------------------------------------- locator

// Locate implements ytdlp.Locator: the active version, read from the
// database on every call, so a version activated by the CLI is used by the
// next job.
func (m *Manager) Locate(ctx context.Context) (ytdlp.Binary, error) {
	if !m.Managed() {
		return m.static.Locate(ctx)
	}
	s, err := m.loadState(ctx, m.st.R)
	if err != nil {
		return ytdlp.Binary{}, err
	}
	if s.Active == "" || !m.installed(s.Active) {
		return ytdlp.Binary{}, fmt.Errorf("%w: no yt-dlp version is installed yet", ytdlp.ErrUnavailable)
	}
	return ytdlp.Binary{Path: m.binPath(s.Active), Version: s.Active}, nil
}

// Ready implements ytdlp.Readier: jobs wait while it is false.
func (m *Manager) Ready(ctx context.Context) bool {
	if !m.Managed() {
		return true // an unmanaged binary that is missing fails the job instead
	}
	_, err := m.Locate(ctx)
	return err == nil
}

// assetName picks the standalone build for this CPU: the one-folder build
// (a zip), which starts without unpacking itself into TMPDIR first. The
// one-file builds (yt-dlp_linux, ...) still work through YTDLP_ASSET.
func (m *Manager) assetName() string {
	if m.cfg.Asset != "" {
		return m.cfg.Asset
	}
	arch := m.cfg.Arch
	if arch == "" {
		if runtime.GOOS != "linux" {
			return ""
		}
		arch = runtime.GOARCH
	}
	switch arch {
	case "amd64":
		return "yt-dlp_linux.zip"
	case "arm64":
		return "yt-dlp_linux_aarch64.zip"
	}
	return ""
}

func noAssetError(arch string) *Error {
	if arch == "" {
		arch = runtime.GOOS + "/" + runtime.GOARCH
	}
	return &Error{Code: "no_asset_for_arch", Message: "yt-dlp publishes no standalone build for " + arch +
		". Install yt-dlp yourself and set YTDLP_PATH."}
}

// nextCheckAfter returns the next scheduled check: CheckTime in the local
// time zone, after now, plus up to CheckJitter.
func (m *Manager) nextCheckAfter(now time.Time) time.Time {
	hh, mm := 0, 0
	if h, mi, ok := strings.Cut(m.cfg.CheckTime, ":"); ok {
		hh, _ = strconv.Atoi(h)
		mm, _ = strconv.Atoi(mi)
	}
	local := now.Local()
	t := time.Date(local.Year(), local.Month(), local.Day(), hh, mm, 0, 0, local.Location())
	if !t.After(local) {
		t = t.AddDate(0, 0, 1)
	}
	if m.cfg.CheckJitter > 0 {
		t = t.Add(rand.N(m.cfg.CheckJitter))
	}
	return t
}
