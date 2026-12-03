package manager

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

func TestReleasesCache(t *testing.T) {
	e := newEnv(t, nil)
	e.add(current, newer)

	first, err := e.m.Releases(e.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if first.Channel != ChannelStable || len(first.Items) != 2 || first.Items[0].Version != newer || !first.CachedAt.Equal(e.clk.Now()) {
		t.Fatalf("releases = %+v", first)
	}
	if n := e.gh.ListCalls(); n != 1 {
		t.Fatalf("list calls = %d, want 1", n)
	}
	e.clk.Advance(59 * time.Minute)
	if _, err := e.m.Releases(e.ctx, ChannelStable); err != nil {
		t.Fatal(err)
	}
	if n := e.gh.ListCalls(); n != 1 {
		t.Fatalf("list calls within the hour = %d, want 1 (cached)", n)
	}
	e.clk.Advance(2 * time.Minute)
	if _, err := e.m.Releases(e.ctx, ""); err != nil {
		t.Fatal(err)
	}
	if n := e.gh.ListCalls(); n != 2 {
		t.Fatalf("list calls after the hour = %d, want 2", n)
	}
	refreshed := e.clk.Now()

	// GitHub down: the stale list is better than nothing.
	e.gh.SetDown(true)
	e.clk.Advance(3 * time.Hour)
	stale, err := e.m.Releases(e.ctx, "")
	if err != nil {
		t.Fatalf("Releases with GitHub down and a cache: %v", err)
	}
	if len(stale.Items) != 2 || !stale.CachedAt.Equal(refreshed) {
		t.Fatalf("stale list = %+v, want the list cached at %v", stale, refreshed)
	}

	// No cache at all: an upstream error.
	_, err = e.m.Releases(e.ctx, ChannelNightly)
	var ye *Error
	if !errors.As(err, &ye) || ye.Code != "upstream_unavailable" {
		t.Fatalf("Releases(nightly) with GitHub down = %v, want *Error upstream_unavailable", err)
	}
	if _, err := e.m.Releases(e.ctx, "beta"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Releases(beta) = %v, want ErrInvalid", err)
	}
}

func TestReleasesMarkInstalledAndActive(t *testing.T) {
	e := withActive(t, nil)
	e.add(newer)
	e.clk.Advance(2 * time.Hour) // past the list the install cached
	list, err := e.m.Releases(e.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("items = %+v", list.Items)
	}
	n, c := list.Items[0], list.Items[1]
	if n.Version != newer || n.Installed || n.Active || n.Title != "yt-dlp "+newer ||
		n.NotesURL != "https://github.com/yt-dlp/yt-dlp/releases/tag/"+newer || n.Channel != ChannelStable {
		t.Errorf("newer = %+v", n)
	}
	if c.Version != current || !c.Installed || !c.Active {
		t.Errorf("current = %+v", c)
	}
}

// Exit criterion: a pinned version isn't auto-updated.
func TestPinnedVersionIsNotAutoUpdated(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.m.UpdateSettings(e.ctx, ModeInstall, ChannelStable, admin); err != nil {
		t.Fatal(err)
	}
	e.add(current, newer)
	e.mustInstall(current, true)
	e.mustInstall(newer, true)
	if _, err := e.m.Check(e.ctx, admin); err != nil {
		t.Fatal(err)
	}
	// Rolling back to current, older than the latest, pins it.
	if err := e.m.Activate(e.ctx, current, admin); err != nil {
		t.Fatal(err)
	}
	if s := e.state(); !s.Pinned || s.Active != current {
		t.Fatalf("state = %+v, want %s pinned", s, current)
	}

	e.add(newest)
	downloads := e.gh.Downloads()
	res, err := e.m.Check(e.ctx, audit.Scheduler)
	if err != nil {
		t.Fatal(err)
	}
	if !res.UpdateAvailable || res.Latest != newest || res.Installing || res.Done != nil {
		t.Fatalf("check = %+v, want an update but no install", res)
	}
	if e.m.installed(newest) || e.gh.Downloads() != downloads {
		t.Fatal("the pinned version was updated anyway")
	}
	if s := e.state(); s.Active != current || !s.Pinned || s.Latest != newest {
		t.Fatalf("state = %+v", s)
	}
	ev := e.pub.all(t, EventUpdateAvailable)
	if len(ev) != 1 || ev[0]["from_version"] != current || ev[0]["to_version"] != newest {
		t.Fatalf("%s events = %v", EventUpdateAvailable, ev)
	}
	var between []string
	for _, r := range ev[0]["releases_between"].([]any) {
		between = append(between, r.(map[string]any)["version"].(string))
	}
	if strings.Join(between, ",") != newest+","+newer {
		t.Fatalf("releases_between = %v, want newest first", between)
	}
	checks := e.audits(audit.YtdlpChecked)
	if last := checks[len(checks)-1]; last["update_available"] != true || last["latest"] != newest || last["actor_type"] != audit.ActorScheduler {
		t.Fatalf("checked audit = %v", last)
	}
}

func TestUnpinnedVersionIsAutoUpdatedInInstallMode(t *testing.T) {
	e := withActive(t, nil)
	if err := e.m.UpdateSettings(e.ctx, ModeInstall, ChannelStable, admin); err != nil {
		t.Fatal(err)
	}
	e.add(newer)
	res, err := e.m.Check(e.ctx, audit.Scheduler)
	if err != nil {
		t.Fatal(err)
	}
	if !res.UpdateAvailable || !res.Installing || res.Done == nil {
		t.Fatalf("check = %+v, want an automatic install", res)
	}
	if err := e.wait(res.Done); err != nil {
		t.Fatal(err)
	}
	if s := e.state(); s.Active != newer || s.Previous != current || s.Pinned {
		t.Fatalf("state = %+v", s)
	}
	up := e.pub.all(t, EventUpdated)
	if last := up[len(up)-1]; last["from_version"] != current || last["to_version"] != newer || last["actor_type"] != audit.ActorScheduler {
		t.Fatalf("%s = %v", EventUpdated, last)
	}
	acts := e.audits(audit.YtdlpActivated)
	if last := acts[len(acts)-1]; last["from"] != current || last["to"] != newer || last["actor_type"] != audit.ActorScheduler {
		t.Fatalf("activated audit = %v", last)
	}
	if st := e.status(0); st.UpdateAvailable || st.Update != nil {
		t.Fatalf("status after the update = %+v", st)
	}
}

func TestNotifyModeOnlyAnnounces(t *testing.T) {
	e := withActive(t, nil)
	e.add(newer)
	res, err := e.m.Check(e.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if !res.UpdateAvailable || res.Installing || e.m.installed(newer) {
		t.Fatalf("check = %+v, installed = %v", res, e.m.installed(newer))
	}
	if len(e.pub.all(t, EventUpdateAvailable)) != 1 {
		t.Fatal("no update notice")
	}
}

// An auto-install that fails verification leaves the current version
// active and reports the error.
func TestFailedAutoUpdateKeepsCurrent(t *testing.T) {
	e := withActive(t, nil)
	if err := e.m.UpdateSettings(e.ctx, ModeInstall, ChannelStable, admin); err != nil {
		t.Fatal(err)
	}
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, Binary: managertest.FakeBinary("2025.01.01")})
	res, err := e.m.Check(e.ctx, audit.Scheduler)
	if err != nil || !res.Installing {
		t.Fatalf("check = %+v, %v", res, err)
	}
	e.assertRejected(e.wait(res.Done), newer, "smoke_test_failed")
	e.assertStillCurrent()
	if st := e.status(0); st.State != StatusReady || !st.UpdateAvailable {
		t.Fatalf("status = %+v", st)
	}
}

func TestCheckFailureIsAudited(t *testing.T) {
	e := withActive(t, nil)
	e.gh.SetDown(true)
	_, err := e.m.Check(e.ctx, audit.Scheduler)
	if errCode(err) != "upstream_unavailable" {
		t.Fatalf("Check with GitHub down = %v", err)
	}
	checks := e.audits(audit.YtdlpChecked)
	if last := checks[len(checks)-1]; last["ok"] != false || last["error"] != "upstream_unavailable" {
		t.Fatalf("checked audit = %v", last)
	}
}

// A check that times out (GitHub hangs) still leaves its audit row.
func TestCheckTimeoutIsAudited(t *testing.T) {
	release := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer hang.Close()
	defer close(release)
	e := newEnv(t, func(c *Config) { c.ReleasesURL = hang.URL })
	ctx, cancel := context.WithTimeout(e.ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := e.m.Check(ctx, audit.Scheduler); errCode(err) != "upstream_unavailable" {
		t.Fatalf("Check = %v, want upstream_unavailable", err)
	}
	checks := e.audits(audit.YtdlpChecked)
	if len(checks) != 1 || checks[0]["ok"] != false {
		t.Fatalf("checked audit rows = %v, want one failed check", checks)
	}
}

func TestStatusFields(t *testing.T) {
	e := newEnv(t, nil)
	st := e.status(0)
	if !st.Managed || st.State != StatusNotInstalled || st.ActiveVersion != nil || st.InstalledVersions == nil ||
		len(st.InstalledVersions) != 0 || st.Channel != ChannelStable || st.AutoUpdate != ModeNotify ||
		st.UpdateAvailable || st.Update != nil || st.Install != nil || st.Error != nil {
		t.Fatalf("initial status = %+v", st)
	}

	e.add(current, "2026.10.20", "2026.11.01", newer)
	e.mustInstall(current, true)
	if _, err := e.m.Check(e.ctx, admin); err != nil {
		t.Fatal(err)
	}
	st = e.status(0)
	if st.State != StatusReady || *st.ActiveVersion != current || st.PreviousVersion != nil || *st.LatestVersion != newer ||
		!st.UpdateAvailable || st.LastCheckedAt == nil || !st.LastCheckedAt.Equal(e.clk.Now()) {
		t.Fatalf("status = %+v", st)
	}
	if st.Update == nil || st.Update.FromVersion != current || st.Update.ToVersion != newer {
		t.Fatalf("update = %+v", st.Update)
	}
	var between []string
	for _, r := range st.Update.ReleasesBetween {
		between = append(between, r.Version)
	}
	if strings.Join(between, ",") != newer+",2026.11.01,2026.10.20" {
		t.Fatalf("releases_between = %v, want newest first, without the active one", between)
	}

	// Dismissal is per admin.
	if err := e.m.Dismiss(e.ctx, 7, newer); err != nil {
		t.Fatal(err)
	}
	if d := e.status(7).DismissedVersion; d == nil || *d != newer {
		t.Errorf("admin 7 dismissed = %v", d)
	}
	if d := e.status(8).DismissedVersion; d != nil {
		t.Errorf("admin 8 dismissed = %v", *d)
	}
	if d := e.status(0).DismissedVersion; d != nil {
		t.Errorf("no admin dismissed = %v", *d)
	}
	if err := e.m.Dismiss(e.ctx, 7, "latest"); !errors.Is(err, ErrInvalid) {
		t.Errorf("Dismiss(latest) = %v, want ErrInvalid", err)
	}

	// Every field of the YtdlpStatus schema is present, and no other.
	b, err := json.Marshal(e.status(7))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"active_version", "auto_update", "channel", "dismissed_version", "error", "install", "installed_versions",
		"last_checked_at", "latest_version", "managed", "next_check_at", "pinned", "previous_version", "state",
		"update", "update_available"}
	if !slices.Equal(keys, want) {
		t.Errorf("status JSON keys = %v, want %v", keys, want)
	}
}

func TestStatusShowsFailedInstall(t *testing.T) {
	e := newEnv(t, nil)
	e.gh.Add(ChannelStable, managertest.Release{Version: current, BadChecksum: true})
	if err := e.install(current, true); errCode(err) != "checksum_mismatch" {
		t.Fatal(err)
	}
	st := e.status(0)
	if st.State != StatusError || st.Error == nil || st.Error.Code != "checksum_mismatch" {
		t.Fatalf("status = %+v", st)
	}
}

func TestUpdateSettings(t *testing.T) {
	e := withActive(t, nil)
	if _, err := e.m.Check(e.ctx, admin); err != nil {
		t.Fatal(err)
	}
	if err := e.m.UpdateSettings(e.ctx, "always", ChannelStable, admin); !errors.Is(err, ErrInvalid) {
		t.Errorf("mode always = %v", err)
	}
	if err := e.m.UpdateSettings(e.ctx, ModeNotify, "beta", admin); !errors.Is(err, ErrInvalid) {
		t.Errorf("channel beta = %v", err)
	}
	// No change: no audit row.
	if err := e.m.UpdateSettings(e.ctx, ModeNotify, ChannelStable, admin); err != nil {
		t.Fatal(err)
	}
	if n := len(e.audits(audit.YtdlpSettingsChanged)); n != 0 {
		t.Fatalf("%d settings audit rows for no change", n)
	}
	if err := e.m.UpdateSettings(e.ctx, ModeOff, ChannelNightly, admin); err != nil {
		t.Fatal(err)
	}
	s := e.state()
	if s.AutoUpdate != ModeOff || s.Channel != ChannelNightly || s.Latest != "" || s.LastCheckedAt != nil || s.Active != current {
		t.Fatalf("state = %+v; a channel change forgets the latest version and the last check", s)
	}
	a := e.audits(audit.YtdlpSettingsChanged)
	if len(a) != 1 || a[0]["to"].(map[string]any)["channel"] != ChannelNightly || a[0]["from"].(map[string]any)["auto_update"] != ModeNotify {
		t.Fatalf("settings audit = %v", a)
	}
}

func TestUnmanaged(t *testing.T) {
	ctx := context.Background()
	m := NewUnmanaged(ytdlptest.Binary(t))
	if m.Managed() {
		t.Fatal("Managed() = true")
	}
	if !m.Ready(ctx) {
		t.Fatal("Ready() = false")
	}
	st, err := m.Status(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if st.Managed || st.State != StatusReady || st.ActiveVersion == nil || *st.ActiveVersion != ytdlptest.Version ||
		st.InstalledVersions == nil || st.NextCheckAt != nil {
		t.Fatalf("status = %+v", st)
	}
	b, err := m.Locate(ctx)
	if err != nil || b.Version != ytdlptest.Version {
		t.Fatalf("Locate = %+v, %v", b, err)
	}

	if _, _, err := m.Install(ctx, InstallRequest{Version: "latest", Activate: true}, admin); !errors.Is(err, ErrUnmanaged) {
		t.Errorf("Install = %v", err)
	}
	if err := m.Activate(ctx, ytdlptest.Version, admin); !errors.Is(err, ErrUnmanaged) {
		t.Errorf("Activate = %v", err)
	}
	if _, err := m.Check(ctx, admin); !errors.Is(err, ErrUnmanaged) {
		t.Errorf("Check = %v", err)
	}
	if _, err := m.Releases(ctx, ""); !errors.Is(err, ErrUnmanaged) {
		t.Errorf("Releases = %v", err)
	}
	if err := m.UpdateSettings(ctx, ModeNotify, ChannelStable, admin); !errors.Is(err, ErrUnmanaged) {
		t.Errorf("UpdateSettings = %v", err)
	}
	if _, err := m.LoadState(ctx); !errors.Is(err, ErrUnmanaged) {
		t.Errorf("LoadState = %v", err)
	}
	if err := m.Dismiss(ctx, 1, newer); !errors.Is(err, ErrUnmanaged) {
		t.Errorf("Dismiss = %v", err)
	}
	m.Start(ctx) // no-op
	if err := m.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	missing := NewUnmanaged("/nonexistent/yt-dlp")
	if st, err := missing.Status(ctx, 0); err != nil || st.State != StatusError || st.Error == nil || st.ActiveVersion != nil {
		t.Fatalf("status of a missing binary = %+v, %v", st, err)
	}
}

// While no version is active, the setup error admins see is the latest
// one: a failed Retry replaces the first-run error.
func TestStatusShowsLatestSetupError(t *testing.T) {
	e := newEnv(t, nil)
	e.m.setFirstRun(&Error{Code: "upstream_unavailable", Message: "offline"})
	e.gh.Add(ChannelStable, managertest.Release{Version: current, BadChecksum: true})
	if err := e.install(current, true); err == nil {
		t.Fatal("tampered release installed")
	}
	if st := e.status(0); st.State != StatusError || st.Error == nil || st.Error.Code != "checksum_mismatch" {
		t.Fatalf("status = %s %+v, want error checksum_mismatch", st.State, st.Error)
	}
}

// A custom release server never gets GITHUB_TOKEN, and its release-note
// links must be web URLs, because the UI renders them as links.
func TestMirrorGetsNoTokenAndOnlyWebNotes(t *testing.T) {
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "2026.11.20", "name": "a", "html_url": "javascript:alert(1)", "published_at": "2026-11-20T00:00:00Z"},
			{"tag_name": "2026.11.19", "name": "b", "html_url": "https://mirror.example/notes/2026.11.19", "published_at": "2026-11-19T00:00:00Z"},
		})
	}))
	defer srv.Close()

	rs, err := newClient(srv.URL, "secret-token", 0).releases(context.Background(), ChannelStable)
	if err != nil {
		t.Fatal(err)
	}
	if len(auth) != 1 || auth[0] != "" {
		t.Fatalf("Authorization headers sent to the mirror: %q", auth)
	}
	if len(rs) != 2 || rs[0].NotesURL != "" || rs[1].NotesURL != "https://mirror.example/notes/2026.11.19" {
		t.Fatalf("releases = %+v", rs)
	}
}
