package manager

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
)

// Versions used across the tests: current is installed and active before a
// bad release is tried, so the tests also show that it stays active.
const (
	older   = "2026.09.01"
	current = "2026.10.10"
	newer   = "2026.11.20"
	newest  = "2026.12.01"
)

// withActive installs and activates current.
func withActive(t *testing.T, mod func(*Config)) *env {
	t.Helper()
	e := newEnv(t, mod)
	e.add(current)
	e.mustInstall(current, true)
	return e
}

func (e *env) assertStillCurrent() {
	e.t.Helper()
	if s := e.state(); s.Active != current {
		e.t.Fatalf("active = %q, want %s to stay", s.Active, current)
	}
	if b, err := e.m.Locate(e.ctx); err != nil || b.Version != current {
		e.t.Fatalf("Locate = %+v, %v; want %s", b, err, current)
	}
}

func TestInstallActivatesVerifiedRelease(t *testing.T) {
	e := newEnv(t, nil)
	e.add(current)
	ready := make(chan struct{}, 1)
	e.m.OnReady(func() { ready <- struct{}{} })
	if e.m.Ready(e.ctx) {
		t.Fatal("Ready before any install")
	}
	p, done, err := e.m.Install(e.ctx, InstallRequest{Version: "latest", Activate: true}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if p.Version != current || p.State != StateDownloading || !p.Activate || p.TotalBytes == nil ||
		*p.TotalBytes != int64(len(managertest.FakeBinary(current))) {
		t.Fatalf("progress = %+v", p)
	}
	if err := e.wait(done); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	default:
		t.Fatal("OnReady callback did not run")
	}
	b, err := e.m.Locate(e.ctx)
	if err != nil || b.Version != current || b.Path != filepath.Join(e.cfg.Dir, current, "yt-dlp") {
		t.Fatalf("Locate = %+v, %v", b, err)
	}
	fi, err := os.Stat(b.Path)
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("binary mode = %v, %v", fi, err)
	}
	if !e.m.Ready(e.ctx) {
		t.Fatal("not Ready after install")
	}
	if a := e.audits(audit.YtdlpInstalled); len(a) != 1 || a[0]["version"] != current || a[0]["actor_type"] != audit.ActorUser {
		t.Fatalf("installed audit = %v", a)
	}
	ev := e.pub.all(t, EventInstall)
	if len(ev) < 2 || ev[0]["state"] != StateDownloading || ev[len(ev)-1]["state"] != StateDone {
		t.Fatalf("%s events = %v", EventInstall, ev)
	}
	up := e.pub.all(t, EventUpdated)
	if len(up) != 1 || up[0]["from_version"] != nil || up[0]["to_version"] != current || up[0]["actor_type"] != audit.ActorUser {
		t.Fatalf("%s events = %v", EventUpdated, up)
	}
}

// Exit criterion: a bad checksum is rejected and never activated.
func TestInstallRejectsBadChecksum(t *testing.T) {
	e := withActive(t, nil)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, BadChecksum: true})
	err := e.install(newer, true)
	e.assertRejected(err, newer, "checksum_mismatch")
	e.assertStillCurrent()
}

// Exit criterion: a checksum file signed by another key is rejected.
func TestInstallRejectsSignatureFromAnotherKey(t *testing.T) {
	e := withActive(t, nil)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, BadSignature: true})
	downloads := e.gh.Downloads()
	err := e.install(newer, true)
	e.assertRejected(err, newer, "signature_invalid")
	e.assertStillCurrent()
	if n := e.gh.Downloads() - downloads; n != 0 {
		t.Errorf("the binary was downloaded %d times; the signature is checked first", n)
	}
}

// Exit criterion: a release without SHA2-256SUMS.sig is rejected.
func TestInstallRejectsMissingSignature(t *testing.T) {
	e := withActive(t, nil)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, NoSignature: true})
	err := e.install(newer, true)
	e.assertRejected(err, newer, "signature_invalid")
	e.assertStillCurrent()
}

// Exit criterion: a binary that prints another version fails the smoke test.
func TestInstallRejectsBinaryPrintingWrongVersion(t *testing.T) {
	e := withActive(t, nil)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, Binary: managertest.FakeBinary("2025.01.01")})
	err := e.install(newer, true)
	e.assertRejected(err, newer, "smoke_test_failed")
	e.assertStillCurrent()
}

// Exit criterion: a binary whose --version exits non-zero fails the smoke
// test.
func TestInstallRejectsBinaryExitingNonZero(t *testing.T) {
	e := withActive(t, nil)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, Binary: []byte("#!/bin/sh\necho " + newer + "\nexit 3\n")})
	err := e.install(newer, true)
	e.assertRejected(err, newer, "smoke_test_failed")
	e.assertStillCurrent()
}

// bigBinary is a working fake binary of more than 64 KiB.
func bigBinary(version string) []byte {
	return append(managertest.FakeBinary(version), "\n# "+strings.Repeat("x", 64<<10)+"\n"...)
}

// smallCap allows the ordinary fake binary (a few KiB) but not bigBinary.
func smallCap(c *Config) { c.MaxBytes = 32 << 10 }

// Exit criterion: an asset the listing reports as too large is rejected
// before it is downloaded.
func TestInstallRejectsOversizedAssetReportedInListing(t *testing.T) {
	e := withActive(t, smallCap)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, Binary: bigBinary(newer)})
	downloads := e.gh.Downloads()
	err := e.install(newer, true)
	e.assertRejected(err, newer, "asset_too_large")
	e.assertStillCurrent()
	if n := e.gh.Downloads() - downloads; n != 0 {
		t.Errorf("the asset was downloaded %d times", n)
	}
}

// Exit criterion: when the listing understates the size, the response's
// Content-Length stops the download.
func TestInstallRejectsOversizedAssetWithUnderstatedSize(t *testing.T) {
	e := withActive(t, smallCap)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, Binary: bigBinary(newer), ReportedSize: 1000})
	err := e.install(newer, true)
	e.assertRejected(err, newer, "asset_too_large")
	e.assertStillCurrent()
	if n := e.status(0).Install.DownloadedBytes; n != 0 {
		t.Errorf("%d bytes read; the Content-Length alone should stop the download", n)
	}
}

// Exit criterion: with an understated size and no Content-Length, the
// streaming cap stops the download.
func TestInstallRejectsOversizedAssetWithHiddenLength(t *testing.T) {
	e := withActive(t, smallCap)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, Binary: bigBinary(newer), ReportedSize: 1000, HideLength: true})
	err := e.install(newer, true)
	e.assertRejected(err, newer, "asset_too_large")
	e.assertStillCurrent()
	if n := e.status(0).Install.DownloadedBytes; n == 0 || n > e.cfg.MaxBytes+1 {
		t.Errorf("%d bytes read, want some and at most MaxBytes+1", n)
	}
}

// The cap is not too strict: an asset of exactly MaxBytes installs, also
// when it is streamed without a length.
func TestInstallAcceptsAssetAtSizeCap(t *testing.T) {
	bin := managertest.FakeBinary(newer)
	e := newEnv(t, func(c *Config) { c.MaxBytes = int64(len(bin)) })
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, HideLength: true})
	e.mustInstall(newer, true)
}

func TestInstallRequestValidation(t *testing.T) {
	e := newEnv(t, nil)
	e.add(current)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, AssetName: "yt-dlp_linux_aarch64"})
	cases := []struct {
		req  InstallRequest
		want error
	}{
		{InstallRequest{Version: "../../etc"}, ErrInvalid},
		{InstallRequest{Version: "2026.11.20; rm -rf /"}, ErrInvalid},
		{InstallRequest{Version: current, Channel: "beta"}, ErrInvalid},
		{InstallRequest{Version: "2020.01.01"}, ErrVersionNotFound},
		{InstallRequest{Version: newer}, ErrVersionNotFound}, // no yt-dlp_linux asset
	}
	for _, c := range cases {
		if _, _, err := e.m.Install(e.ctx, c.req, admin); !errors.Is(err, c.want) {
			t.Errorf("Install(%+v) = %v, want %v", c.req, err, c.want)
		}
	}

	noArch := newEnv(t, func(c *Config) { c.Asset, c.Arch = "", "riscv64" })
	noArch.add(current)
	if _, _, err := noArch.m.Install(noArch.ctx, InstallRequest{Version: "latest"}, admin); errCode(err) != "no_asset_for_arch" {
		t.Errorf("Install on riscv64 = %v, want no_asset_for_arch", err)
	}
}

func TestAssetName(t *testing.T) {
	for arch, want := range map[string]string{"amd64": "yt-dlp_linux.zip", "arm64": "yt-dlp_linux_aarch64.zip", "arm": "", "386": ""} {
		m := &Manager{cfg: Config{Arch: arch}}
		if got := m.assetName(); got != want {
			t.Errorf("assetName(%s) = %q, want %q", arch, got, want)
		}
	}
	m := &Manager{cfg: Config{Arch: "amd64", Asset: "custom"}}
	if got := m.assetName(); got != "custom" {
		t.Errorf("YTDLP_ASSET ignored: %q", got)
	}
}

// slowBinary prints version only once gate exists, so an install stays in
// the smoke test until the test lets it go.
func slowBinary(version, gate string) []byte {
	return []byte("#!/bin/sh\ni=0\nwhile [ ! -e '" + gate + "' ]; do sleep 0.02; i=$((i+1)); [ $i -gt 400 ] && exit 1; done\necho " + version + "\n")
}

func TestConcurrentInstallIsRefused(t *testing.T) {
	e := newEnv(t, nil)
	gate := filepath.Join(t.TempDir(), "gate")
	e.gh.Add(ChannelStable, managertest.Release{Version: current, Binary: slowBinary(current, gate)})
	_, done, err := e.m.Install(e.ctx, InstallRequest{Version: current, Activate: true}, admin)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(waitLimit)
	for st := e.status(0); st.Install == nil || st.Install.State != StateTesting; st = e.status(0) {
		if time.Now().After(deadline) {
			t.Fatalf("install never reached %s: %+v", StateTesting, st.Install)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := e.status(0); st.State != StatusInstalling {
		t.Errorf("status state = %s, want %s", st.State, StatusInstalling)
	}
	if _, _, err := e.m.Install(e.ctx, InstallRequest{Version: current}, admin); !errors.Is(err, ErrInstallInProgress) {
		t.Fatalf("second Install = %v, want ErrInstallInProgress", err)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.wait(done); err != nil {
		t.Fatal(err)
	}
	if s := e.state(); s.Active != current {
		t.Fatalf("active = %q", s.Active)
	}
	// The flag is cleared, so the next install may start.
	if err := e.install(current, false); err != nil {
		t.Fatalf("install after the first finished: %v", err)
	}
}

func TestInstallRefusedWhileAnotherProcessHoldsTheLock(t *testing.T) {
	saved := lockWait
	lockWait = 100 * time.Millisecond // not the real 3 s: only the refusal is tested
	t.Cleanup(func() { lockWait = saved })
	e := newEnv(t, nil)
	e.add(current)
	unlock, err := lockDir(e.cfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	err = e.install(current, true)
	unlock()
	e.assertRejected(err, current, "install_in_progress")
	e.mustInstall(current, true)
}

func TestActivatePinsAndCleansUp(t *testing.T) {
	e := newEnv(t, nil)
	e.add(older, current, newer)

	e.mustInstall(older, true)
	e.mustInstall(current, true)
	// newer is in the cached release list, so current counts as a pin.
	if s := e.state(); s.Active != current || s.Previous != older || !s.Pinned || s.Latest != newer {
		t.Fatalf("state = %+v", s)
	}

	// A running job uses older, so it survives the next cleanup.
	uid, err := store.InsertUser(e.ctx, e.st.W, store.NewUser{Username: "alice", PasswordHash: "x", Role: "user", Now: store.NewTime(e.clk.Now())})
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.InsertJob(e.ctx, e.st.W, store.NewJob{UserID: uid, Payload: "{}", Destination: store.DestinationDevice, Now: store.NewTime(e.clk.Now())})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.ExecContext(e.ctx, `UPDATE jobs SET status = 'running' WHERE id = ?`, job); err != nil {
		t.Fatal(err)
	}
	if err := store.SetJobYtdlpVersion(e.ctx, e.st.W, job, older); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(e.cfg.Dir, ".install-123")
	other := filepath.Join(e.cfg.Dir, "notes")
	for _, d := range []string{leftover, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	e.mustInstall(newer, true)
	if s := e.state(); s.Active != newer || s.Previous != current {
		t.Fatalf("state = %+v", s)
	}
	if got := strings.Join(e.m.InstalledVersions(), ","); got != newer+","+current+","+older {
		t.Fatalf("installed = %s; the running job's version must be kept", got)
	}
	if _, err := os.Stat(leftover); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("leftover install folder not removed: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a folder that isn't a version was removed: %v", err)
	}

	// Once the job ends, the next cleanup removes older.
	if _, err := e.st.W.ExecContext(e.ctx, `UPDATE jobs SET status = 'finished' WHERE id = ?`, job); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Check(e.ctx, admin); err != nil {
		t.Fatal(err)
	}
	e.m.cleanup(e.ctx)
	if !e.m.installed(older) {
		t.Fatal("a version installed in the last 24 h was removed")
	}
	e.age(older)
	e.m.cleanup(e.ctx)
	if got := strings.Join(e.m.InstalledVersions(), ","); got != newer+","+current {
		t.Fatalf("installed after cleanup = %s", got)
	}

	// Rolling back to an older version than the latest pins it.
	if err := e.m.Activate(e.ctx, current, admin); err != nil {
		t.Fatal(err)
	}
	if s := e.state(); s.Active != current || s.Previous != newer || !s.Pinned {
		t.Fatalf("after rollback state = %+v, want %s active, %s previous, pinned", s, current, newer)
	}
	if got := strings.Join(e.m.InstalledVersions(), ","); got != newer+","+current {
		t.Fatalf("installed after rollback = %s", got)
	}
	// "Use latest" removes the pin.
	if err := e.m.Activate(e.ctx, newer, admin); err != nil {
		t.Fatal(err)
	}
	if s := e.state(); s.Active != newer || s.Previous != current || s.Pinned {
		t.Fatalf("after use-latest state = %+v", s)
	}

	acts := e.audits(audit.YtdlpActivated)
	if len(acts) != 5 {
		t.Fatalf("%d activated audit rows, want 5: %v", len(acts), acts)
	}
	if a := acts[3]; a["from"] != newer || a["to"] != current || a["pinned"] != true || a["actor_type"] != audit.ActorUser {
		t.Errorf("rollback audit = %v", a)
	}
	if a := acts[4]; a["from"] != current || a["to"] != newer || a["pinned"] != false {
		t.Errorf("use-latest audit = %v", a)
	}
	up := e.pub.all(t, EventUpdated)
	if last := up[len(up)-1]; last["from_version"] != current || last["to_version"] != newer {
		t.Errorf("last %s = %v", EventUpdated, last)
	}

	for _, v := range []string{older, "2020.01.01", "../" + newer, ""} {
		if err := e.m.Activate(e.ctx, v, admin); !errors.Is(err, ErrNotInstalled) {
			t.Errorf("Activate(%q) = %v, want ErrNotInstalled", v, err)
		}
	}
}

func TestInstallWithoutActivateKeepsActive(t *testing.T) {
	e := withActive(t, nil)
	e.add(newer)
	e.mustInstall(newer, false)
	e.assertStillCurrent()
	if !e.m.installed(newer) {
		t.Fatal("newer not installed")
	}
	if st := e.status(0); st.Install == nil || st.Install.State != StateDone || st.Install.Activate {
		t.Fatalf("install progress = %+v", st.Install)
	}
}

// An install keeps the YTDLP_DIR lock until its version is active, so a
// cleanup (in this process or in a `vortexdl ytdlp` command) can't delete
// the new version between the download and the activation.
func TestInstallHoldsLockUntilActivated(t *testing.T) {
	e := withActive(t, nil)
	e.add(older, newer)
	var lockedDuringActivation, sawActivation bool
	e.pub.setHook(func(name string) {
		if name != EventUpdated {
			return
		}
		sawActivation = true
		unlock, err := lockDir(e.cfg.Dir)
		if err == nil {
			unlock()
		}
		lockedDuringActivation = errors.Is(err, errLocked)
	})
	e.mustInstall(newer, true)
	if !sawActivation || !lockedDuringActivation {
		t.Fatalf("activation seen = %v, lock held during it = %v; want both", sawActivation, lockedDuringActivation)
	}
	// The cleanup after the activation still ran (it needs the lock).
	e.pub.setHook(nil)
	e.mustInstall(older, false) // not active, not previous
	e.age(older)                // and not installed recently
	if err := e.m.Activate(e.ctx, newer, admin); err != nil {
		t.Fatal(err)
	}
	if e.m.installed(older) {
		t.Fatal("cleanup did not run after the activation")
	}
}

// age backdates an installed version past the cleanup's grace period.
func (e *env) age(version string) {
	e.t.Helper()
	old := e.clk.Now().Add(-2 * keepFresh)
	if err := os.Chtimes(filepath.Join(e.cfg.Dir, version), old, old); err != nil {
		e.t.Fatal(err)
	}
}

func TestCleanupKeepsNewerAndFreshVersions(t *testing.T) {
	e := withActive(t, nil)
	e.add(older, newer)
	e.mustInstall(newer, false)
	e.mustInstall(older, false)
	e.age(newer)
	e.m.cleanup(e.ctx)
	if !e.m.installed(newer) || !e.m.installed(older) {
		t.Fatalf("installed = %v; a newer version and a fresh install must stay", e.m.InstalledVersions())
	}
	e.age(older)
	e.m.cleanup(e.ctx)
	if !e.m.installed(newer) || e.m.installed(older) {
		t.Fatalf("installed = %v; want the old, unused version removed", e.m.InstalledVersions())
	}
}
