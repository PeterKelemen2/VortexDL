package cli

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

// newYtdlpHarness returns a migrated harness whose `vortexdl ytdlp`
// commands talk to a fake GitHub. The manager is still configured from the
// environment (YTDLP_RELEASES_URL, YTDLP_ASSET, YTDLP_DIR's default); only
// the signing key, which no environment variable can carry, is swapped for
// the fake's through the newYtdlpManager seam.
func newYtdlpHarness(t *testing.T, releases ...managertest.Release) (*harness, *managertest.Server) {
	gh := managertest.New(t)
	for _, r := range releases {
		gh.Add(manager.ChannelStable, r)
	}
	orig := newYtdlpManager
	newYtdlpManager = func(cfg config.Config, st *store.Store, pub manager.Publisher, log *slog.Logger) (*manager.Manager, error) {
		if cfg.Downloads.YtdlpPath != "" {
			return orig(cfg, st, pub, log)
		}
		y := cfg.Ytdlp
		return manager.New(manager.Config{
			Dir: y.Dir, ReleasesURL: y.ReleasesURL, MaxBytes: y.MaxBytes, Asset: y.Asset,
			CheckTime: y.CheckTime, GitHubToken: y.GitHubToken, KeyRing: gh.KeyRing,
		}, st, pub, log)
	}
	t.Cleanup(func() { newYtdlpManager = orig })
	t.Setenv("TMPDIR", t.TempDir()) // the commands create their yt-dlp temp root there
	t.Cleanup(func() { ytdlp.SetTempRoot("") })

	h := newHarness(t)
	h.env = map[string]string{"YTDLP_RELEASES_URL": gh.URL, "YTDLP_ASSET": managertest.Asset}
	return h, gh
}

func rel(version string, day int) managertest.Release {
	return managertest.Release{Version: version, PublishedAt: time.Date(2026, 9, day, 0, 0, 0, 0, time.UTC)}
}

func (h *harness) ytdlpStatus() manager.Status {
	h.t.Helper()
	r := h.mustRun("", "ytdlp", "status", "--json")
	var st manager.Status
	if err := json.Unmarshal([]byte(r.stdout), &st); err != nil {
		h.t.Fatalf("status --json: %v\n%s", err, r.stdout)
	}
	return st
}

// withManager runs fn with a manager built the way the commands build it.
func (h *harness) withManager(fn func(m *manager.Manager)) {
	h.t.Helper()
	ctx := context.Background()
	cfg, err := config.Load(h.getenv)
	if err != nil {
		h.t.Fatal(err)
	}
	st, err := store.Open(ctx, h.dbPath)
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close()
	m, err := newYtdlpManager(cfg, st, nil, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	fn(m)
}

// cliAuditActions lists the audit actions recorded with actor type cli.
func (h *harness) cliAuditActions() []string {
	h.t.Helper()
	st, err := store.Open(context.Background(), h.dbPath)
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.R.QueryContext(context.Background(), `SELECT action FROM audit_logs WHERE actor_type = ? ORDER BY id`, audit.ActorCLI)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func strOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func TestYtdlpInstallUseListStatus(t *testing.T) {
	h, _ := newYtdlpHarness(t, rel("2026.09.01", 1), rel("2026.09.15", 15))

	// Nothing installed yet.
	if st := h.ytdlpStatus(); !st.Managed || st.State != manager.StatusNotInstalled || st.ActiveVersion != nil {
		t.Fatalf("fresh status: %+v", st)
	}

	// An older version, activated straight away (the order the flags come
	// in doesn't matter). The release list already shows a newer one, so
	// it is pinned.
	r := h.mustRun("", "ytdlp", "install", "2026.09.01", "--activate")
	if r.stdout != "2026.09.01\n" {
		t.Fatalf("install stdout %q, want just the version", r.stdout)
	}
	for _, want := range []string{"Downloading yt-dlp 2026.09.01", "Running `yt-dlp --version`", "2026.09.01 is active and pinned"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("install stderr lacks %q:\n%s", want, r.stderr)
		}
	}

	// The latest, installed but not activated.
	r = h.mustRun("", "ytdlp", "install")
	if r.stdout != "2026.09.15\n" || !strings.Contains(r.stderr, "ytdlp use 2026.09.15") {
		t.Fatalf("install latest: stdout %q, stderr %q", r.stdout, r.stderr)
	}
	st := h.ytdlpStatus()
	if strOf(st.ActiveVersion) != "2026.09.01" || !slices.Equal(st.InstalledVersions, []string{"2026.09.15", "2026.09.01"}) {
		t.Fatalf("after installs: active %v, installed %v", strOf(st.ActiveVersion), st.InstalledVersions)
	}

	r = h.mustRun("", "ytdlp", "list")
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "VERSION") ||
		!strings.Contains(lines[1], "2026.09.15") || !strings.Contains(lines[1], "installed") ||
		!strings.Contains(lines[2], "2026.09.01") || !strings.Contains(lines[2], "active") {
		t.Fatalf("list:\n%s", r.stdout)
	}
	r = h.mustRun("", "ytdlp", "list", "--channel", "stable", "--json")
	var list manager.ReleaseList
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
		t.Fatal(err)
	}
	if list.Channel != "stable" || len(list.Items) != 2 || list.Items[0].Version != "2026.09.15" || !list.Items[1].Active {
		t.Fatalf("list --json: %+v", list)
	}

	// Going back to the older version pins it again.
	h.mustRun("", "ytdlp", "use", "2026.09.15")
	h.mustRun("", "ytdlp", "check")
	r = h.mustRun("", "ytdlp", "use", "2026.09.01")
	if !strings.Contains(r.stderr, "active and pinned") {
		t.Fatalf("use older: %q", r.stderr)
	}
	st = h.ytdlpStatus()
	if strOf(st.ActiveVersion) != "2026.09.01" || strOf(st.PreviousVersion) != "2026.09.15" || !st.Pinned || !st.UpdateAvailable {
		t.Fatalf("after rollback: %+v", st)
	}
	r = h.mustRun("", "ytdlp", "status")
	for _, want := range []string{"Active:", "2026.09.01", "Pinned:", "yes", "2026.09.01 → 2026.09.15", "Auto-update:", "notify", "Channel:", "stable"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("status lacks %q:\n%s", want, r.stdout)
		}
	}

	// "use latest" removes the pin.
	r = h.mustRun("", "ytdlp", "use", "latest")
	if st := h.ytdlpStatus(); strOf(st.ActiveVersion) != "2026.09.15" || st.Pinned || !strings.Contains(r.stderr, "not pinned") {
		t.Fatalf("use latest: %+v, %q", st, r.stderr)
	}

	actions := h.cliAuditActions()
	for _, want := range []audit.Action{audit.YtdlpInstalled, audit.YtdlpActivated, audit.YtdlpChecked} {
		if !slices.Contains(actions, string(want)) {
			t.Errorf("no %s audit row with actor cli; got %v", want, actions)
		}
	}
}

func TestYtdlpCheckNotify(t *testing.T) {
	h, gh := newYtdlpHarness(t, rel("2026.09.01", 1))
	h.mustRun("", "ytdlp", "install", "--activate")

	gh.Add(manager.ChannelStable, rel("2026.09.15", 15))
	downloads := gh.Downloads()
	r := h.mustRun("", "ytdlp", "check")
	if !strings.Contains(r.stdout, "Latest:") || !strings.Contains(r.stdout, "2026.09.15") ||
		!strings.Contains(r.stdout, "yes (2026.09.01 → 2026.09.15)") || !strings.Contains(r.stderr, "install latest --activate") {
		t.Fatalf("check: stdout %q, stderr %q", r.stdout, r.stderr)
	}
	if gh.Downloads() != downloads {
		t.Fatal("check in notify mode downloaded something")
	}
	if st := h.ytdlpStatus(); strOf(st.ActiveVersion) != "2026.09.01" || strOf(st.LatestVersion) != "2026.09.15" || st.LastCheckedAt == nil {
		t.Fatalf("after check: %+v", st)
	}
}

func TestYtdlpCheckAutoInstall(t *testing.T) {
	h, gh := newYtdlpHarness(t, rel("2026.09.01", 1))
	h.mustRun("", "ytdlp", "install", "--activate")
	h.withManager(func(m *manager.Manager) {
		if err := m.UpdateSettings(context.Background(), manager.ModeInstall, manager.ChannelStable, audit.CLI); err != nil {
			t.Fatal(err)
		}
	})

	gh.Add(manager.ChannelStable, rel("2026.09.15", 15))
	r := h.mustRun("", "ytdlp", "check")
	if !strings.Contains(r.stderr, "installing yt-dlp 2026.09.15") || !strings.Contains(r.stderr, "2026.09.15 is active") {
		t.Fatalf("check stderr:\n%s", r.stderr)
	}
	// The command waited for the install: it is active as soon as it returns.
	if st := h.ytdlpStatus(); strOf(st.ActiveVersion) != "2026.09.15" || strOf(st.PreviousVersion) != "2026.09.01" {
		t.Fatalf("after auto-install: %+v", st)
	}
}

func TestYtdlpTamperedRelease(t *testing.T) {
	bad := rel("2026.09.15", 15)
	bad.BadChecksum = true
	h, _ := newYtdlpHarness(t, rel("2026.09.01", 1), bad)
	h.mustRun("", "ytdlp", "install", "2026.09.01", "--activate")

	r := h.run("", "ytdlp", "install", "latest", "--activate")
	if r.code != ExitError || !strings.Contains(r.stderr, "checksum_mismatch") || r.stdout != "" {
		t.Fatalf("tampered install: exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	st := h.ytdlpStatus()
	if strOf(st.ActiveVersion) != "2026.09.01" || slices.Contains(st.InstalledVersions, "2026.09.15") {
		t.Fatalf("after tampered install: %+v", st)
	}
	if !slices.Contains(h.cliAuditActions(), string(audit.YtdlpInstallFailed)) {
		t.Fatal("the failed install wasn't audited")
	}
}

func TestYtdlpErrors(t *testing.T) {
	h, _ := newYtdlpHarness(t, rel("2026.09.01", 1))

	for _, args := range [][]string{
		{"ytdlp"},
		{"ytdlp", "frobnicate"},
		{"ytdlp", "install", "not-a-version"},
		{"ytdlp", "install", "latest", "2026.09.01"},
		{"ytdlp", "install", "--channel", "beta"},
		{"ytdlp", "list", "--channel", "beta"},
		{"ytdlp", "use"},
		{"ytdlp", "use", "../../bin/sh"},
		{"ytdlp", "status", "extra"},
		{"ytdlp", "check", "--force"},
	} {
		if r := h.run("", args...); r.code != ExitUsage {
			t.Errorf("vortexdl %v: exit %d, want %d (stderr %q)", args, r.code, ExitUsage, r.stderr)
		}
	}
	if r := h.run("", "ytdlp", "install", "-h"); r.code != ExitOK {
		t.Errorf("install -h: exit %d", r.code)
	}

	if r := h.run("", "ytdlp", "install", "2020.01.01"); r.code != ExitNotFound || !strings.Contains(r.stderr, "ytdlp list") {
		t.Errorf("unknown release: exit %d, stderr %q", r.code, r.stderr)
	}
	if r := h.run("", "ytdlp", "use", "2026.09.01"); r.code != ExitNotFound || !strings.Contains(r.stderr, "ytdlp install 2026.09.01") {
		t.Errorf("not installed: exit %d, stderr %q", r.code, r.stderr)
	}
	if r := h.run("", "ytdlp", "use", "latest"); r.code != ExitError || !strings.Contains(r.stderr, "ytdlp check") {
		t.Errorf("use latest before a check: exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestYtdlpUnmanaged(t *testing.T) {
	h, gh := newYtdlpHarness(t, rel("2026.09.01", 1))
	h.env["YTDLP_PATH"] = ytdlptest.Binary(t)

	r := h.mustRun("", "ytdlp", "status")
	if !strings.Contains(r.stdout, "off (YTDLP_PATH=") || !strings.Contains(r.stdout, ytdlptest.Version) {
		t.Fatalf("status:\n%s", r.stdout)
	}
	if st := h.ytdlpStatus(); st.Managed || strOf(st.ActiveVersion) != ytdlptest.Version {
		t.Fatalf("status --json: %+v", st)
	}
	for _, args := range [][]string{
		{"ytdlp", "install", "--activate"},
		{"ytdlp", "use", "2026.09.01"},
		{"ytdlp", "check"},
		{"ytdlp", "list"},
	} {
		r := h.run("", args...)
		if r.code != ExitRefused || !strings.Contains(r.stderr, "YTDLP_PATH") {
			t.Errorf("vortexdl %v: exit %d, want %d (stderr %q)", args, r.code, ExitRefused, r.stderr)
		}
	}
	if gh.ListCalls() != 0 {
		t.Fatal("an unmanaged command contacted GitHub")
	}
	if actions := h.cliAuditActions(); len(actions) != 0 {
		t.Fatalf("refused commands wrote audit rows: %v", actions)
	}
}

func TestYtdlpUnmigratedDatabase(t *testing.T) {
	h := &harness{t: t, dbPath: filepath.Join(t.TempDir(), "x.db")}
	for _, args := range [][]string{{"ytdlp", "status"}, {"ytdlp", "install"}} {
		r := h.run("", args...)
		if r.code != ExitError || !strings.Contains(r.stderr, "vortexdl migrate") {
			t.Errorf("vortexdl %v: exit %d, stderr %q", args, r.code, r.stderr)
		}
	}
}
