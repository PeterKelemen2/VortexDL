package manager

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

// Install states.
const (
	StateDownloading = "downloading"
	StateVerifying   = "verifying"
	StateTesting     = "testing"
	StateDone        = "done"
	StateFailed      = "failed"
)

// Progress is the YtdlpInstallProgress schema.
type Progress struct {
	Version         string    `json:"version"`
	State           string    `json:"state"`
	DownloadedBytes int64     `json:"downloaded_bytes"`
	TotalBytes      *int64    `json:"total_bytes"`
	Activate        bool      `json:"activate"`
	StartedAt       time.Time `json:"started_at"`
	Error           *Error    `json:"error"`
}

// InstallRequest asks for a version ("latest" or a version) of a channel
// ("" for the configured one).
type InstallRequest struct {
	Version  string
	Channel  string
	Activate bool
}

// installTimeout bounds one install, download included.
const installTimeout = 15 * time.Minute

// Install checks the request, then installs in the background. The returned
// channel receives the outcome (nil on success).
func (m *Manager) Install(ctx context.Context, req InstallRequest, actor audit.Actor) (Progress, <-chan error, error) {
	if !m.Managed() {
		return Progress{}, nil, ErrUnmanaged
	}
	s, err := m.loadState(ctx, m.st.R)
	if err != nil {
		return Progress{}, nil, err
	}
	channel := req.Channel
	if channel == "" {
		channel = s.Channel
	}
	if _, ok := channelRepos[channel]; !ok {
		return Progress{}, nil, fmt.Errorf("%w: channel", ErrInvalid)
	}
	if req.Version != "latest" && !ValidVersion(req.Version) {
		return Progress{}, nil, fmt.Errorf("%w: version", ErrInvalid)
	}
	asset := m.assetName()
	if asset == "" {
		return Progress{}, nil, noAssetError(m.cfg.Arch)
	}
	// The lookup may ask GitHub; a peer that stalls mustn't hold the caller
	// (the first-run install, for one) forever.
	fctx, cancel := context.WithTimeout(ctx, checkTimeout)
	rel, err := m.findRelease(fctx, channel, req.Version)
	cancel()
	if err != nil {
		return Progress{}, nil, err
	}
	if _, ok := rel.Assets[asset]; !ok {
		return Progress{}, nil, fmt.Errorf("%w: release %s has no %s", ErrVersionNotFound, rel.Version, asset)
	}

	m.mu.Lock()
	if m.installing {
		m.mu.Unlock()
		return Progress{}, nil, ErrInstallInProgress
	}
	m.installing = true
	p := &Progress{Version: rel.Version, State: StateDownloading, Activate: req.Activate, StartedAt: m.now().UTC()}
	if a := rel.Assets[asset]; a.Size > 0 {
		size := a.Size
		p.TotalBytes = &size
	}
	m.progress = p
	snapshot := *p
	bg := m.bg
	m.mu.Unlock()

	// The first event goes out before the install can publish its next state.
	m.publish(EventInstall, snapshot)
	done := make(chan error, 1)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		done <- m.run(bg, rel, asset, req.Activate, actor)
	}()
	return snapshot, done, nil
}

// findRelease resolves "latest" or a version in a channel's release list.
// A version missing from the cached list may have been released since, so
// GitHub is asked once more before it counts as not found.
func (m *Manager) findRelease(ctx context.Context, channel, version string) (Release, error) {
	for _, force := range []bool{false, true} {
		list, err := m.releases(ctx, channel, force)
		if err != nil {
			return Release{}, err
		}
		if version == "latest" {
			if r, ok := m.latestOf(list.Releases); ok {
				return r, nil
			}
			return Release{}, ErrVersionNotFound
		}
		for _, r := range list.Releases {
			if r.Version == version {
				return r, nil
			}
		}
	}
	return Release{}, ErrVersionNotFound
}

// setProgress updates the running install and tells admins.
func (m *Manager) setProgress(fn func(p *Progress)) {
	m.mu.Lock()
	fn(m.progress)
	snapshot := *m.progress
	m.mu.Unlock()
	m.publish(EventInstall, snapshot)
}

// run performs one install and records the outcome.
func (m *Manager) run(ctx context.Context, rel Release, asset string, activate bool, actor audit.Actor) error {
	defer func() {
		m.mu.Lock()
		m.installing = false
		m.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()

	unlock, err := m.lockedFetch(ctx, rel, asset)
	now := m.now()
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = &Error{Code: "install_failed", Message: err.Error()}
		}
		m.setProgress(func(p *Progress) { p.State, p.Error = StateFailed, e })
		if !m.Ready(context.WithoutCancel(ctx)) {
			m.setFirstRun(e) // the setup error admins see is the latest one
		}
		m.log.Warn("yt-dlp install failed", "version", rel.Version, "code", e.Code, "err", e.Message)
		// The audit row is written even when ctx ended (shutdown, timeout).
		actx := context.WithoutCancel(ctx)
		_ = m.st.WriteTx(actx, func(tx *sql.Tx) error {
			return audit.Record(actx, tx, actor, audit.Event{Action: audit.YtdlpInstallFailed, Target: audit.VersionTarget(rel.Version),
				Details: map[string]any{"version": rel.Version, "channel": rel.Channel, "code": e.Code, "message": e.Message}}, now)
		})
		return e
	}
	m.log.Info("yt-dlp installed", "version", rel.Version, "channel", rel.Channel)
	actx := context.WithoutCancel(ctx)
	_ = m.st.WriteTx(actx, func(tx *sql.Tx) error {
		return audit.Record(actx, tx, actor, audit.Event{Action: audit.YtdlpInstalled, Target: audit.VersionTarget(rel.Version),
			Details: map[string]any{"version": rel.Version, "channel": rel.Channel}}, now)
	})
	if activate {
		// The lock is held until the new version is active, so a cleanup
		// (here or in another process) can't remove it first.
		err := m.activate(actx, rel.Version, actor)
		unlock()
		if err != nil {
			e := &Error{Code: "install_failed", Message: "Installed, but activating failed: " + err.Error()}
			m.setProgress(func(p *Progress) { p.State, p.Error = StateFailed, e })
			return e
		}
		m.cleanup(actx)
		m.notifyReady()
	} else {
		unlock()
	}
	m.setProgress(func(p *Progress) { p.State = StateDone })
	return nil
}

// lockedFetch runs fetchAndVerify holding the YTDLP_DIR lock. On success
// the lock is still held and the caller releases it with unlock.
func (m *Manager) lockedFetch(ctx context.Context, rel Release, asset string) (unlock func(), err error) {
	unlock, err = lockDirWait(m.cfg.Dir, lockWait)
	if errors.Is(err, errLocked) {
		return nil, &Error{Code: "install_in_progress", Message: "Another process (the server or a `vortexdl ytdlp` command) is installing yt-dlp."}
	}
	if err != nil {
		return nil, err
	}
	if err := m.fetchAndVerify(ctx, rel, asset); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// fetchAndVerify downloads, verifies and tests a release's binary, then
// moves it to YTDLP_DIR/<version>/. Nothing reaches that folder unverified.
func (m *Manager) fetchAndVerify(ctx context.Context, rel Release, asset string) error {
	if m.installed(rel.Version) {
		return nil // installed earlier (only verified binaries are ever moved there)
	}
	a := rel.Assets[asset]
	if a.Size > m.cfg.MaxBytes {
		return tooLarge(a.Size, m.cfg.MaxBytes)
	}
	sumsAsset, ok1 := rel.Assets["SHA2-256SUMS"]
	sigAsset, ok2 := rel.Assets["SHA2-256SUMS.sig"]
	if !ok1 || !ok2 {
		return &Error{Code: "signature_invalid", Message: "The release has no signed checksum file (SHA2-256SUMS.sig), so it can't be verified."}
	}

	// The checksum file and its signature come first: a bad signature stops
	// the install before the large download.
	sums, err := m.client.small(ctx, sumsAsset.URL)
	if err != nil {
		return upstream(err)
	}
	sig, err := m.client.small(ctx, sigAsset.URL)
	if err != nil {
		return upstream(err)
	}
	if err := verifySignature(m.kr, sums, sig); err != nil {
		return &Error{Code: "signature_invalid", Message: "SHA2-256SUMS isn't signed by yt-dlp's release key: " + err.Error()}
	}
	want, ok := checksumFor(sums, asset)
	if !ok {
		return &Error{Code: "checksum_mismatch", Message: asset + " isn't listed in the signed SHA2-256SUMS."}
	}

	tmp, err := os.MkdirTemp(m.cfg.Dir, ".install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	dl := filepath.Join(tmp, ".download")
	f, err := os.OpenFile(dl, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	got, err := m.client.download(ctx, a.URL, f, m.cfg.MaxBytes, func(n int64) {
		m.setProgress(func(p *Progress) { p.DownloadedBytes = n })
	})
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case errors.Is(err, errTooLarge):
		return tooLarge(-1, m.cfg.MaxBytes)
	case err != nil:
		return upstream(err)
	}
	fi, err := os.Stat(dl)
	if err != nil {
		return err
	}
	m.setProgress(func(p *Progress) { p.State, p.DownloadedBytes = StateVerifying, fi.Size() })
	if !bytes.Equal(got, want) {
		return &Error{Code: "checksum_mismatch", Message: fmt.Sprintf("The downloaded %s doesn't match the signed checksum.", asset)}
	}

	bin := filepath.Join(tmp, binaryName)
	if err := placeBinary(dl, tmp, bin, asset); err != nil {
		return err
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return err
	}
	m.setProgress(func(p *Progress) { p.State = StateTesting })
	v, err := ytdlp.Version(ctx, bin)
	if err != nil {
		if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) || errors.Is(err, fs.ErrPermission) {
			return &Error{Code: "exec_not_permitted", Message: fmt.Sprintf(
				"Programs can't run from %s (is the volume mounted noexec?). Set YTDLP_DIR to a folder that allows running programs.", m.cfg.Dir)}
		}
		return &Error{Code: "smoke_test_failed", Message: "`yt-dlp --version` failed: " + err.Error()}
	}
	if v != rel.Version {
		return &Error{Code: "smoke_test_failed", Message: fmt.Sprintf("`yt-dlp --version` printed %q, expected %s.", v, rel.Version)}
	}
	if err := os.Rename(tmp, filepath.Join(m.cfg.Dir, rel.Version)); err != nil {
		return fmt.Errorf("move into place: %w", err)
	}
	return nil
}

// placeBinary puts the verified download dl in place as bin. A one-file
// build is the program itself. A one-folder build (a .zip) is unpacked into
// dir, and its program, named like the archive without ".zip", is renamed
// to bin; the _internal folder next to it holds the rest.
func placeBinary(dl, dir, bin, asset string) error {
	if !isArchive(asset) {
		return os.Rename(dl, bin)
	}
	err := unpack(dl, dir)
	if errors.Is(err, errBadArchive) {
		return &Error{Code: "smoke_test_failed", Message: fmt.Sprintf("%s can't be unpacked: %v", asset, err)}
	}
	if err != nil {
		return err
	}
	if err := os.Remove(dl); err != nil {
		return err
	}
	prog := filepath.Join(dir, strings.TrimSuffix(asset, ".zip"))
	if fi, err := os.Lstat(prog); err != nil || !fi.Mode().IsRegular() {
		return &Error{Code: "smoke_test_failed", Message: fmt.Sprintf("%s has no program named %s.", asset, filepath.Base(prog))}
	}
	return os.Rename(prog, bin)
}

func tooLarge(size, limit int64) *Error {
	msg := fmt.Sprintf("The download is larger than YTDLP_MAX_BYTES (%d bytes).", limit)
	if size > 0 {
		msg = fmt.Sprintf("The asset is %d bytes, more than YTDLP_MAX_BYTES (%d).", size, limit)
	}
	return &Error{Code: "asset_too_large", Message: msg}
}

func upstream(err error) error {
	var ue *upstreamError
	if errors.As(err, &ue) || errors.Is(err, context.DeadlineExceeded) {
		return &Error{Code: "upstream_unavailable", Message: "GitHub couldn't be reached: " + err.Error()}
	}
	return err
}

// Activate makes an installed version the one new jobs use. A version older
// than the newest known release is pinned, so auto-install leaves it alone;
// activating the newest one removes the pin.
func (m *Manager) Activate(ctx context.Context, version string, actor audit.Actor) error {
	if !m.Managed() {
		return ErrUnmanaged
	}
	// The lock keeps a cleanup (here or in another process) from removing
	// the version between the installed check and the commit.
	unlock, err := lockDirWait(m.cfg.Dir, lockWait)
	switch {
	case errors.Is(err, errLocked):
		return ErrInstallInProgress
	case errors.Is(err, fs.ErrNotExist): // nothing was ever installed
		return ErrNotInstalled
	case err != nil:
		return err
	}
	err = m.activate(ctx, version, actor)
	unlock()
	if err != nil {
		return err
	}
	m.cleanup(ctx)
	m.notifyReady()
	return nil
}

// activate records version as the active one and tells admins. It doesn't
// take the YTDLP_DIR lock, so an install holding it can call it.
func (m *Manager) activate(ctx context.Context, version string, actor audit.Actor) error {
	if !m.installed(version) {
		return ErrNotInstalled
	}
	var from string
	var changed bool
	err := m.st.WriteTx(ctx, func(tx *sql.Tx) error {
		s, err := m.loadState(ctx, tx)
		if err != nil {
			return err
		}
		from = s.Active
		changed = from != version
		if changed {
			if from != "" {
				s.Previous = from
			}
			s.Active = version
		}
		// Pin against the newest release known, even before the first
		// check has recorded one.
		var cached releaseCache
		if ok, err := store.GetSetting(ctx, tx, releasesKey(s.Channel), &cached); err == nil && ok {
			if r, found := m.latestOf(cached.Releases); found && (s.Latest == "" || Compare(r.Version, s.Latest) > 0) {
				s.Latest = r.Version
			}
		}
		s.Pinned = s.Latest != "" && Compare(version, s.Latest) < 0
		if err := store.SetSetting(ctx, tx, stateKey, s, store.NewTime(m.now())); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Event{Action: audit.YtdlpActivated, Target: audit.VersionTarget(version),
			Details: map[string]any{"from": from, "to": version, "pinned": s.Pinned}}, m.now())
	})
	if err != nil {
		return err
	}
	if changed {
		m.log.Info("yt-dlp activated", "from", from, "to", version)
		var fromPtr *string
		if from != "" {
			fromPtr = &from
		}
		m.publish(EventUpdated, map[string]any{"from_version": fromPtr, "to_version": version, "actor_type": actor.Type})
	}
	return nil
}

// lockWait is how long an install waits for a cleanup to let go of the
// lock before reporting install_in_progress. A variable for the tests.
var lockWait = 3 * time.Second

// lockDirWait retries lockDir until it succeeds or wait has passed.
func lockDirWait(dir string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		unlock, err := lockDir(dir)
		if !errors.Is(err, errLocked) || time.Now().After(deadline) {
			return unlock, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// keepFresh protects a version installed without activating it from the
// cleanup for a while, so an admin can still switch to it.
const keepFresh = 24 * time.Hour

// cleanup deletes versions other than the active and previous ones, and
// leftovers of interrupted installs. A version that a running job uses is
// kept (the standalone build reads its own files while it runs); a later
// cleanup, after the next check or activation, removes it.
func (m *Manager) cleanup(ctx context.Context) {
	unlock, err := lockDir(m.cfg.Dir)
	if err != nil {
		return // an install is running; the next cleanup will do it
	}
	defer unlock()
	s, err := m.loadState(ctx, m.st.R)
	if err != nil {
		return
	}
	inUse, err := store.RunningYtdlpVersions(ctx, m.st.R)
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(m.cfg.Dir)
	for _, e := range entries {
		name := e.Name()
		keep := name == s.Active || name == s.Previous || inUse[name] ||
			ValidVersion(name) && s.Active != "" && Compare(name, s.Active) > 0 // a newer one, installed for later
		if info, err := e.Info(); err == nil && m.now().Sub(info.ModTime()) < keepFresh {
			keep = true
		}
		if e.IsDir() && (strings.HasPrefix(name, ".install-") || ValidVersion(name) && !keep) {
			if err := os.RemoveAll(filepath.Join(m.cfg.Dir, name)); err == nil && ValidVersion(name) {
				m.log.Info("old yt-dlp version removed", "version", name)
			}
		}
	}
}
