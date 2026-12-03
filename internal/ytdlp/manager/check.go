package manager

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// releasesTTL is how long a cached release list is used without asking
// GitHub again.
const releasesTTL = time.Hour

// releaseCache is a channel's release list as stored in the settings table
// (key ytdlp.releases.<channel>).
type releaseCache struct {
	CachedAt time.Time `json:"cached_at"`
	Releases []Release `json:"releases"`
}

func releasesKey(channel string) string { return "ytdlp.releases." + channel }

// dismissedKey is the per-admin dismissal setting; user deletion removes it.
func dismissedKey(userID int64) string { return store.DismissedSettingKey(userID) }

// cachedReleases returns the stored list without asking GitHub; ok is false
// when there is none.
func (m *Manager) cachedReleases(ctx context.Context, channel string) (releaseCache, bool, error) {
	var c releaseCache
	ok, err := store.GetSetting(ctx, m.st.R, releasesKey(channel), &c)
	return c, ok, err
}

// fetchReleases asks GitHub for a channel's releases and caches the answer.
func (m *Manager) fetchReleases(ctx context.Context, channel string) (releaseCache, error) {
	list, err := m.client.releases(ctx, channel)
	if err != nil {
		return releaseCache{}, upstream(err)
	}
	c := releaseCache{CachedAt: m.now().UTC(), Releases: list}
	if err := m.st.WriteTx(ctx, func(tx *sql.Tx) error {
		return store.SetSetting(ctx, tx, releasesKey(channel), c, store.NewTime(m.now()))
	}); err != nil {
		return releaseCache{}, err
	}
	return c, nil
}

// releases returns a channel's releases, newest first: from the cache when
// it is less than an hour old (and force is false), otherwise from GitHub.
// If GitHub can't be reached, a stale cache is better than nothing.
func (m *Manager) releases(ctx context.Context, channel string, force bool) (releaseCache, error) {
	if _, ok := channelRepos[channel]; !ok {
		return releaseCache{}, fmt.Errorf("%w: channel", ErrInvalid)
	}
	cached, ok, err := m.cachedReleases(ctx, channel)
	if err != nil {
		return releaseCache{}, err
	}
	if ok && !force {
		if age := m.now().Sub(cached.CachedAt); age >= 0 && age < releasesTTL {
			return cached, nil
		}
	}
	fresh, err := m.fetchReleases(ctx, channel)
	if err != nil {
		if ok {
			m.log.Warn("yt-dlp release list: GitHub unavailable, using the cached list",
				"channel", channel, "cached_at", cached.CachedAt, "err", err)
			return cached, nil
		}
		return releaseCache{}, err
	}
	return fresh, nil
}

// latestOf returns the newest release that has an asset for this CPU (or
// the newest release when the asset is unknown).
func (m *Manager) latestOf(list []Release) (Release, bool) {
	asset := m.assetName()
	for _, r := range list {
		if _, ok := r.Assets[asset]; ok || asset == "" {
			return r, true
		}
	}
	return Release{}, false
}

// CheckResult is what an update check found.
type CheckResult struct {
	Latest          string
	UpdateAvailable bool
	// Installing is true when the check started an automatic install;
	// Done then receives its outcome.
	Installing bool
	Done       <-chan error
}

// Check asks GitHub for the newest release of the configured channel,
// records it, and tells admins about an update. In install mode an update
// is installed in the background unless the active version is pinned.
func (m *Manager) Check(ctx context.Context, actor audit.Actor) (CheckResult, error) {
	if !m.Managed() {
		return CheckResult{}, ErrUnmanaged
	}
	// An admin may switch the channel while the list is being fetched; the
	// check then starts again with the new channel.
	for range 3 {
		res, err := m.check(ctx, actor)
		if !errors.Is(err, errChannelChanged) {
			return res, err
		}
	}
	return CheckResult{}, &Error{Code: "check_failed", Message: "The channel kept changing during the check; check again."}
}

// errChannelChanged reports that the channel changed during a check.
var errChannelChanged = errors.New("channel changed during the check")

func (m *Manager) check(ctx context.Context, actor audit.Actor) (CheckResult, error) {
	s, err := m.loadState(ctx, m.st.R)
	if err != nil {
		return CheckResult{}, err
	}
	list, err := m.fetchReleases(ctx, s.Channel)
	now := m.now()
	if err != nil {
		code := "check_failed"
		var e *Error
		if errors.As(err, &e) {
			code = e.Code
		}
		m.log.Warn("yt-dlp update check failed", "channel", s.Channel, "err", err)
		// The audit row is written even when ctx ended (a check that timed out).
		actx := context.WithoutCancel(ctx)
		_ = m.st.WriteTx(actx, func(tx *sql.Tx) error {
			return audit.Record(actx, tx, actor, audit.Event{Action: audit.YtdlpChecked,
				Details: map[string]any{"channel": s.Channel, "ok": false, "error": code}}, now)
		})
		return CheckResult{}, err
	}
	latest, found := m.latestOf(list.Releases)
	channel := s.Channel

	var res CheckResult
	err = m.st.WriteTx(ctx, func(tx *sql.Tx) error {
		s, err = m.loadState(ctx, tx)
		if err != nil {
			return err
		}
		if s.Channel != channel {
			return errChannelChanged
		}
		if found {
			s.Latest = latest.Version
		}
		t := now.UTC()
		s.LastCheckedAt = &t
		if err := store.SetSetting(ctx, tx, stateKey, s, store.NewTime(now)); err != nil {
			return err
		}
		res.Latest = s.Latest
		res.UpdateAvailable = s.Active != "" && s.Latest != "" && Compare(s.Latest, s.Active) > 0
		return audit.Record(ctx, tx, actor, audit.Event{Action: audit.YtdlpChecked, Details: map[string]any{
			"channel": s.Channel, "ok": true, "latest": s.Latest, "active": s.Active,
			"update_available": res.UpdateAvailable}}, now)
	})
	if err != nil {
		return CheckResult{}, err
	}
	m.log.Info("yt-dlp update check", "channel", s.Channel, "latest", res.Latest, "active", s.Active, "update_available", res.UpdateAvailable)
	if !res.UpdateAvailable {
		return res, nil
	}
	m.publish(EventUpdateAvailable, m.updateInfo(s, list.Releases))
	if s.AutoUpdate == ModeInstall && !s.Pinned {
		_, done, err := m.Install(ctx, InstallRequest{Version: res.Latest, Channel: s.Channel, Activate: true}, actor)
		switch {
		case err == nil:
			res.Installing, res.Done = true, done
		case errors.Is(err, ErrInstallInProgress):
		default:
			m.log.Warn("yt-dlp auto-update could not start", "version", res.Latest, "err", err)
		}
	}
	return res, nil
}

// ------------------------------------------------------------- API views

// ReleaseView is the YtdlpRelease schema.
type ReleaseView struct {
	Version     string    `json:"version"`
	Channel     string    `json:"channel"`
	PublishedAt time.Time `json:"published_at"`
	Title       string    `json:"title"`
	NotesURL    string    `json:"notes_url"`
	Installed   bool      `json:"installed"`
	Active      bool      `json:"active"`
}

// ReleaseList is the YtdlpReleaseList schema.
type ReleaseList struct {
	Channel  string        `json:"channel"`
	CachedAt time.Time     `json:"cached_at"`
	Items    []ReleaseView `json:"items"`
}

// UpdateInfo is the YtdlpUpdateAvailable schema.
type UpdateInfo struct {
	FromVersion     string        `json:"from_version"`
	ToVersion       string        `json:"to_version"`
	ReleasesBetween []ReleaseView `json:"releases_between"`
}

// Status is the YtdlpStatus schema.
type Status struct {
	Managed           bool        `json:"managed"`
	State             string      `json:"state"`
	ActiveVersion     *string     `json:"active_version"`
	PreviousVersion   *string     `json:"previous_version"`
	InstalledVersions []string    `json:"installed_versions"`
	LatestVersion     *string     `json:"latest_version"`
	UpdateAvailable   bool        `json:"update_available"`
	Update            *UpdateInfo `json:"update"`
	Pinned            bool        `json:"pinned"`
	Channel           string      `json:"channel"`
	AutoUpdate        string      `json:"auto_update"`
	DismissedVersion  *string     `json:"dismissed_version"`
	LastCheckedAt     *time.Time  `json:"last_checked_at"`
	NextCheckAt       *time.Time  `json:"next_check_at"`
	Install           *Progress   `json:"install"`
	Error             *Error      `json:"error"`
}

// Status states.
const (
	StatusReady        = "ready"
	StatusInstalling   = "installing"
	StatusNotInstalled = "not_installed"
	StatusError        = "error"
)

func (m *Manager) view(r Release, active string) ReleaseView {
	return ReleaseView{
		Version: r.Version, Channel: r.Channel, PublishedAt: r.PublishedAt, Title: r.Title, NotesURL: r.NotesURL,
		Installed: m.installed(r.Version), Active: r.Version == active,
	}
}

// updateInfo builds the banner: active → latest, and the releases after
// the active one up to the latest, newest first.
func (m *Manager) updateInfo(s State, list []Release) UpdateInfo {
	u := UpdateInfo{FromVersion: s.Active, ToVersion: s.Latest, ReleasesBetween: []ReleaseView{}}
	for _, r := range list {
		if Compare(r.Version, s.Active) > 0 && Compare(r.Version, s.Latest) <= 0 {
			u.ReleasesBetween = append(u.ReleasesBetween, m.view(r, s.Active))
		}
	}
	return u
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Status returns the manager's state as admin userID sees it (userID
// selects the banner dismissal; 0 for none). It never contacts GitHub.
func (m *Manager) Status(ctx context.Context, userID int64) (Status, error) {
	if !m.Managed() {
		st := Status{Managed: false, State: StatusReady, InstalledVersions: []string{},
			Channel: ChannelStable, AutoUpdate: ModeOff}
		bin, err := m.static.Locate(ctx)
		if err != nil {
			st.State = StatusError
			st.Error = &Error{Code: "ytdlp_unavailable", Message: err.Error()}
		} else {
			st.ActiveVersion = strPtr(bin.Version)
		}
		return st, nil
	}
	s, err := m.loadState(ctx, m.st.R)
	if err != nil {
		return Status{}, err
	}
	st := Status{
		Managed:           true,
		ActiveVersion:     strPtr(s.Active),
		PreviousVersion:   strPtr(s.Previous),
		InstalledVersions: m.InstalledVersions(),
		LatestVersion:     strPtr(s.Latest),
		Pinned:            s.Pinned,
		Channel:           s.Channel,
		AutoUpdate:        s.AutoUpdate,
		LastCheckedAt:     s.LastCheckedAt,
	}
	if s.Previous != "" && !m.installed(s.Previous) {
		st.PreviousVersion = nil
	}
	if userID != 0 {
		var d string
		if ok, err := store.GetSetting(ctx, m.st.R, dismissedKey(userID), &d); err != nil {
			return Status{}, err
		} else if ok && ValidVersion(d) {
			st.DismissedVersion = &d
		}
	}

	m.mu.Lock()
	installing := m.installing
	if m.progress != nil {
		p := *m.progress
		st.Install = &p
	}
	firstRun := m.firstRun
	if !m.nextCheck.IsZero() && s.AutoUpdate != ModeOff {
		t := m.nextCheck.UTC()
		st.NextCheckAt = &t
	}
	m.mu.Unlock()

	ready := s.Active != "" && m.installed(s.Active)
	switch {
	case ready:
		st.State = StatusReady
	case installing:
		st.State = StatusInstalling
	case firstRun != nil:
		st.State, st.Error = StatusError, firstRun
	case st.Install != nil && st.Install.Error != nil:
		st.State, st.Error = StatusError, st.Install.Error
	default:
		st.State = StatusNotInstalled
	}

	if ready && s.Latest != "" && Compare(s.Latest, s.Active) > 0 {
		st.UpdateAvailable = true
		var list []Release
		if c, ok, err := m.cachedReleases(ctx, s.Channel); err == nil && ok {
			list = c.Releases
		}
		u := m.updateInfo(s, list)
		st.Update = &u
	}
	return st, nil
}

// Releases lists a channel's releases for the version picker ("" for the
// configured channel). It may contact GitHub (the list is cached for 1 h).
func (m *Manager) Releases(ctx context.Context, channel string) (ReleaseList, error) {
	if !m.Managed() {
		return ReleaseList{}, ErrUnmanaged
	}
	s, err := m.loadState(ctx, m.st.R)
	if err != nil {
		return ReleaseList{}, err
	}
	if channel == "" {
		channel = s.Channel
	}
	c, err := m.releases(ctx, channel, false)
	if err != nil {
		return ReleaseList{}, err
	}
	out := ReleaseList{Channel: channel, CachedAt: c.CachedAt, Items: []ReleaseView{}}
	for i, r := range c.Releases {
		if i == listPerPage {
			break
		}
		out.Items = append(out.Items, m.view(r, s.Active))
	}
	return out, nil
}

// UpdateSettings changes the auto-update mode and the channel. Changing the
// channel forgets the latest version seen, and the scheduler checks the new
// channel right away (unless the mode is off).
func (m *Manager) UpdateSettings(ctx context.Context, mode, channel string, actor audit.Actor) error {
	if !m.Managed() {
		return ErrUnmanaged
	}
	switch mode {
	case ModeNotify, ModeInstall, ModeOff:
	default:
		return fmt.Errorf("%w: auto_update", ErrInvalid)
	}
	if _, ok := channelRepos[channel]; !ok {
		return fmt.Errorf("%w: channel", ErrInvalid)
	}
	now := m.now()
	err := m.st.WriteTx(ctx, func(tx *sql.Tx) error {
		s, err := m.loadState(ctx, tx)
		if err != nil {
			return err
		}
		if s.AutoUpdate == mode && s.Channel == channel {
			return nil
		}
		details := map[string]any{
			"from": map[string]any{"auto_update": s.AutoUpdate, "channel": s.Channel},
			"to":   map[string]any{"auto_update": mode, "channel": channel},
		}
		if s.Channel != channel {
			s.Latest, s.LastCheckedAt = "", nil
		}
		s.AutoUpdate, s.Channel = mode, channel
		if err := store.SetSetting(ctx, tx, stateKey, s, store.NewTime(now)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Event{Action: audit.YtdlpSettingsChanged, Details: details}, now)
	})
	if err != nil {
		return err
	}
	m.reschedule()
	return nil
}

// Dismiss hides the update banner for version, for one admin. It is a
// display preference, so it isn't audited.
func (m *Manager) Dismiss(ctx context.Context, userID int64, version string) error {
	if !ValidVersion(version) {
		return fmt.Errorf("%w: version", ErrInvalid)
	}
	if m.st == nil {
		return ErrUnmanaged
	}
	return m.st.WriteTx(ctx, func(tx *sql.Tx) error {
		return store.SetSetting(ctx, tx, dismissedKey(userID), version, store.NewTime(m.now()))
	})
}
