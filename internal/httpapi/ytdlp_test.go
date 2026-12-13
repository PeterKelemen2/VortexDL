package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

const (
	ytOld = "2026.10.10"
	ytNew = "2026.11.20"
)

// ytdlpStack is a stack with the yt-dlp manager, a fake GitHub with two
// stable releases, a signed-in admin and a signed-in regular user.
func ytdlpStack(t *testing.T, jobs bool) (*stack, *managertest.Server, *client, *client) {
	t.Helper()
	gh := managertest.New(t)
	gh.Add("stable", managertest.Release{Version: ytOld, AssetName: managertest.ArchiveAsset, PublishedAt: time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)})
	gh.Add("stable", managertest.Release{Version: ytNew, AssetName: managertest.ArchiveAsset, PublishedAt: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)})
	s := newStack(t, stackOpts{ytdlpGH: gh, jobs: jobs})
	admin := setupAdmin(t, s)
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "bob", "role": "user", "password": pw})
	bob := s.client()
	bob.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": pw})
	return s, gh, admin, bob
}

// waitInstall polls the status until the install of version has ended, then
// waits for the manager's background work, so the next install can start.
func (s *stack) waitInstall(c *client, version string) map[string]any {
	c.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		st := c.must(200, "GET", "/admin/ytdlp", nil).body
		if in, ok := st["install"].(map[string]any); ok && in["version"] == version && (in["state"] == "done" || in["state"] == "failed") {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.ytdlp.Wait(ctx); err != nil {
				c.t.Fatal(err)
			}
			return c.must(200, "GET", "/admin/ytdlp", nil).body
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("install of %s didn't end: %v", version, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type auditRow struct {
	ActorType string
	UserID    int64
	Details   map[string]any
}

// auditRows returns the audit rows with this action, oldest first.
func (s *stack) auditRows(action string) []auditRow {
	s.t.Helper()
	rows, err := s.st.R.Query(`SELECT actor_type, COALESCE(user_id, 0), COALESCE(details, '{}') FROM audit_logs WHERE action = ? ORDER BY id`, action)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var a auditRow
		var details string
		if err := rows.Scan(&a.ActorType, &a.UserID, &details); err != nil {
			s.t.Fatal(err)
		}
		_ = json.Unmarshal([]byte(details), &a.Details)
		out = append(out, a)
	}
	return out
}

// lastAudit checks that the newest row with action was written by the user
// and returns its details.
func (s *stack) lastAudit(action string, userID float64) map[string]any {
	s.t.Helper()
	rows := s.auditRows(action)
	if len(rows) == 0 {
		s.t.Fatalf("no %s audit row", action)
	}
	a := rows[len(rows)-1]
	if a.ActorType != "user" || a.UserID != int64(userID) {
		s.t.Fatalf("%s: actor %s/%d, want user/%v", action, a.ActorType, a.UserID, userID)
	}
	return a.Details
}

func fieldsOf(r resp) map[string]any {
	e, _ := r.body["error"].(map[string]any)
	f, _ := e["fields"].(map[string]any)
	return f
}

var ytdlpEndpoints = []struct {
	method, path string
	body         any
}{
	{"GET", "/admin/ytdlp", nil},
	{"GET", "/admin/ytdlp/releases", nil},
	{"POST", "/admin/ytdlp/install", map[string]any{"version": "latest"}},
	{"POST", "/admin/ytdlp/activate", map[string]any{"version": ytNew}},
	{"POST", "/admin/ytdlp/check", nil},
	{"PUT", "/admin/ytdlp/settings", map[string]any{"auto_update": "notify", "channel": "stable"}},
	{"POST", "/admin/ytdlp/dismiss", map[string]any{"version": ytNew}},
}

func TestYtdlpAdminOnly(t *testing.T) {
	s, gh, _, bob := ytdlpStack(t, false)
	anon := s.client()
	for _, rt := range ytdlpEndpoints {
		if r := bob.do(rt.method, rt.path, rt.body); r.status != 403 || r.code() != "forbidden" {
			t.Errorf("user %s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
		if r := anon.do(rt.method, rt.path, rt.body); r.status != 401 || r.code() != "unauthenticated" {
			t.Errorf("anonymous %s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
	}
	if n := gh.ListCalls() + gh.Downloads(); n != 0 {
		t.Fatalf("rejected requests reached GitHub %d times", n)
	}
}

func TestYtdlpFlow(t *testing.T) {
	s, _, admin, _ := ytdlpStack(t, false)
	adminID := admin.must(200, "GET", "/auth/me", nil).body["id"].(float64)

	st := admin.must(200, "GET", "/admin/ytdlp", nil).body
	if st["managed"] != true || st["state"] != "not_installed" || st["active_version"] != nil ||
		len(st["installed_versions"].([]any)) != 0 || st["channel"] != "stable" || st["auto_update"] != "notify" || st["install"] != nil {
		t.Fatalf("initial status: %v", st)
	}

	rel := admin.must(200, "GET", "/admin/ytdlp/releases", nil).body
	items := rel["items"].([]any)
	if rel["channel"] != "stable" || rel["cached_at"] == nil || len(items) != 2 || items[0].(map[string]any)["version"] != ytNew ||
		items[0].(map[string]any)["installed"] != false || items[1].(map[string]any)["version"] != ytOld {
		t.Fatalf("releases: %v", rel)
	}
	if r := admin.must(200, "GET", "/admin/ytdlp/releases?channel=nightly", nil); r.body["channel"] != "nightly" || len(r.body["items"].([]any)) != 0 {
		t.Fatalf("nightly releases: %s", r.raw)
	}

	// Install the latest release; it is activated by default.
	r := admin.must(202, "POST", "/admin/ytdlp/install", map[string]any{"version": "latest"})
	if r.body["version"] != ytNew || r.body["state"] != "downloading" || r.body["activate"] != true || r.body["error"] != nil {
		t.Fatalf("install: %s", r.raw)
	}
	st = s.waitInstall(admin, ytNew)
	if st["state"] != "ready" || st["active_version"] != ytNew || st["install"].(map[string]any)["state"] != "done" ||
		st["pinned"] != false || st["update_available"] != false {
		t.Fatalf("after install: %v", st)
	}
	if d := s.lastAudit("ytdlp.installed", adminID); d["version"] != ytNew {
		t.Fatalf("installed audit: %v", d)
	}
	s.expectAudit("installYtdlp", audit.YtdlpInstalled, int64(adminID), audit.VersionTarget(ytNew))
	if d := s.lastAudit("ytdlp.activated", adminID); d["to"] != ytNew {
		t.Fatalf("activated audit: %v", d)
	}

	// A check records the latest version; nothing newer is out.
	st = admin.must(200, "POST", "/admin/ytdlp/check", nil).body
	if st["latest_version"] != ytNew || st["update_available"] != false || st["last_checked_at"] == nil {
		t.Fatalf("first check: %v", st)
	}
	if d := s.lastAudit("ytdlp.checked", adminID); d["ok"] != true || d["latest"] != ytNew {
		t.Fatalf("checked audit: %v", d)
	}
	s.expectAudit("checkYtdlpUpdates", audit.YtdlpChecked, int64(adminID), audit.Target{})

	// Install the older one without activating it, then roll back to it.
	admin.must(202, "POST", "/admin/ytdlp/install", map[string]any{"version": ytOld, "channel": "stable", "activate": false})
	st = s.waitInstall(admin, ytOld)
	if st["active_version"] != ytNew || len(st["installed_versions"].([]any)) != 2 {
		t.Fatalf("after second install: %v", st)
	}
	st = admin.must(200, "POST", "/admin/ytdlp/activate", map[string]any{"version": ytOld}).body
	if st["active_version"] != ytOld || st["previous_version"] != ytNew || st["pinned"] != true {
		t.Fatalf("after rollback: %v", st)
	}
	if d := s.lastAudit("ytdlp.activated", adminID); d["from"] != ytNew || d["to"] != ytOld || d["pinned"] != true {
		t.Fatalf("rollback audit: %v", d)
	}
	s.expectAudit("activateYtdlp", audit.YtdlpActivated, int64(adminID), audit.VersionTarget(ytOld))

	// The check now finds an update.
	st = admin.must(200, "POST", "/admin/ytdlp/check", nil).body
	u, _ := st["update"].(map[string]any)
	if st["update_available"] != true || u == nil || u["from_version"] != ytOld || u["to_version"] != ytNew {
		t.Fatalf("second check: %v", st)
	}
	between := u["releases_between"].([]any)
	if len(between) != 1 || between[0].(map[string]any)["version"] != ytNew || between[0].(map[string]any)["installed"] != true {
		t.Fatalf("releases_between: %v", between)
	}
	if d := s.lastAudit("ytdlp.checked", adminID); d["update_available"] != true {
		t.Fatalf("second checked audit: %v", d)
	}

	// Dismissing hides the banner for this admin only.
	admin.must(204, "POST", "/admin/ytdlp/dismiss", map[string]any{"version": ytNew})
	if st := admin.must(200, "GET", "/admin/ytdlp", nil).body; st["dismissed_version"] != ytNew {
		t.Fatalf("after dismiss: %v", st)
	}
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "admin2", "role": "admin", "password": pw})
	admin2 := s.client()
	admin2.must(200, "POST", "/auth/login", map[string]string{"username": "admin2", "password": pw})
	if st := admin2.must(200, "GET", "/admin/ytdlp", nil).body; st["dismissed_version"] != nil || st["update_available"] != true {
		t.Fatalf("other admin: %v", st)
	}

	// Settings: switching the channel forgets the latest version.
	st = admin.must(200, "PUT", "/admin/ytdlp/settings", map[string]any{"auto_update": "off", "channel": "nightly"}).body
	if st["auto_update"] != "off" || st["channel"] != "nightly" || st["latest_version"] != nil || st["next_check_at"] != nil {
		t.Fatalf("after settings: %v", st)
	}
	d := s.lastAudit("ytdlp.settings_changed", adminID)
	if to, _ := d["to"].(map[string]any); to["auto_update"] != "off" || to["channel"] != "nightly" {
		t.Fatalf("settings audit: %v", d)
	}
	s.expectAudit("updateYtdlpSettings", audit.YtdlpSettingsChanged, int64(adminID), audit.Target{})

	// Errors: unknown and missing versions.
	if r := admin.do("POST", "/admin/ytdlp/activate", map[string]any{"version": "2025.01.01"}); r.status != 404 || r.code() != "version_not_installed" {
		t.Fatalf("activate missing: %d %s", r.status, r.raw)
	}
	if r := admin.do("POST", "/admin/ytdlp/install", map[string]any{"version": "2025.01.01", "channel": "stable"}); r.status != 404 || r.code() != "version_not_found" {
		t.Fatalf("install unknown: %d %s", r.status, r.raw)
	}
	if a, i, f := s.auditCount(audit.YtdlpActivated), s.auditCount(audit.YtdlpInstalled), s.auditCount(audit.YtdlpInstallFailed); a != 2 || i != 2 || f != 0 {
		t.Fatalf("refused requests audited: %d activated, %d installed, %d failed rows", a, i, f)
	}
}

func TestYtdlpInstallFailure(t *testing.T) {
	s, gh, admin, _ := ytdlpStack(t, false)
	adminID := admin.must(200, "GET", "/auth/me", nil).body["id"].(float64)
	gh.Add("stable", managertest.Release{Version: "2026.11.21", AssetName: managertest.ArchiveAsset, BadChecksum: true})

	admin.must(202, "POST", "/admin/ytdlp/install", map[string]any{"version": "latest"})
	st := s.waitInstall(admin, "2026.11.21")
	in := st["install"].(map[string]any)
	e, _ := in["error"].(map[string]any)
	if in["state"] != "failed" || e["code"] != "checksum_mismatch" || st["state"] != "error" || st["active_version"] != nil ||
		len(st["installed_versions"].([]any)) != 0 {
		t.Fatalf("after tampered install: %v", st)
	}
	if d := s.lastAudit("ytdlp.install_failed", adminID); d["version"] != "2026.11.21" || d["code"] != "checksum_mismatch" {
		t.Fatalf("install_failed audit: %v", d)
	}
	s.expectAudit("installYtdlp", audit.YtdlpInstallFailed, int64(adminID), audit.VersionTarget("2026.11.21"))
	if rows := s.auditRows("ytdlp.installed"); len(rows) != 0 {
		t.Fatalf("tampered release audited as installed: %v", rows)
	}
}

func TestYtdlpValidation(t *testing.T) {
	_, _, admin, _ := ytdlpStack(t, false)
	for _, tc := range []struct {
		method, path string
		body         any
		status       int
		fields       []string
	}{
		{"POST", "/admin/ytdlp/install", map[string]any{"version": "latest", "force": true}, 400, nil},
		{"POST", "/admin/ytdlp/install", map[string]any{"version": 2026}, 400, nil},
		{"POST", "/admin/ytdlp/install", map[string]any{"version": "1.2"}, 422, []string{"version"}},
		{"POST", "/admin/ytdlp/install", map[string]any{"version": "../../bin"}, 422, []string{"version"}},
		{"POST", "/admin/ytdlp/install", map[string]any{"version": "latest", "channel": "beta"}, 422, []string{"channel"}},
		{"POST", "/admin/ytdlp/install", map[string]any{}, 422, []string{"version"}},
		{"POST", "/admin/ytdlp/activate", map[string]any{"version": "latest"}, 422, []string{"version"}},
		{"POST", "/admin/ytdlp/activate", map[string]any{"version": ytNew, "pin": true}, 400, nil},
		{"POST", "/admin/ytdlp/dismiss", map[string]any{"version": "x"}, 422, []string{"version"}},
		{"POST", "/admin/ytdlp/dismiss", nil, 400, nil},
		{"PUT", "/admin/ytdlp/settings", map[string]any{"auto_update": "sometimes", "channel": "beta"}, 422, []string{"auto_update", "channel"}},
		{"PUT", "/admin/ytdlp/settings", map[string]any{"auto_update": "off"}, 422, []string{"channel"}},
		{"GET", "/admin/ytdlp/releases?channel=beta", nil, 422, []string{"channel"}},
	} {
		r := admin.do(tc.method, tc.path, tc.body)
		f := fieldsOf(r)
		ok := r.status == tc.status && len(f) == len(tc.fields)
		for _, name := range tc.fields {
			ok = ok && f[name] != nil
		}
		if !ok {
			t.Errorf("%s %s %v: %d %s, want %d with fields %v", tc.method, tc.path, tc.body, r.status, r.raw, tc.status, tc.fields)
		}
	}
}

func TestYtdlpUpstreamDown(t *testing.T) {
	s, gh, admin, _ := ytdlpStack(t, false)
	adminID := admin.must(200, "GET", "/auth/me", nil).body["id"].(float64)
	gh.SetDown(true)
	for _, rt := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/admin/ytdlp/releases", nil},
		{"POST", "/admin/ytdlp/check", nil},
		{"POST", "/admin/ytdlp/install", map[string]any{"version": "latest"}},
	} {
		if r := admin.do(rt.method, rt.path, rt.body); r.status != 502 || r.code() != "upstream_unavailable" {
			t.Errorf("%s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
	}
	if d := s.lastAudit("ytdlp.checked", adminID); d["ok"] != false || d["error"] != "upstream_unavailable" {
		t.Fatalf("failed check audit: %v", d)
	}

	// A cached list is used while GitHub is down.
	gh.SetDown(false)
	admin.must(200, "GET", "/admin/ytdlp/releases", nil)
	gh.SetDown(true)
	if r := admin.must(200, "GET", "/admin/ytdlp/releases", nil); len(r.body["items"].([]any)) != 2 {
		t.Fatalf("cached releases: %s", r.raw)
	}
}

func TestYtdlpUnmanaged(t *testing.T) {
	s := newStack(t, stackOpts{ytdlpPath: ytdlptest.Binary(t)})
	admin := setupAdmin(t, s)
	st := admin.must(200, "GET", "/admin/ytdlp", nil).body
	if st["managed"] != false || st["state"] != "ready" || st["active_version"] != ytdlptest.Version {
		t.Fatalf("unmanaged status: %v", st)
	}
	for _, rt := range ytdlpEndpoints[1:] {
		if r := admin.do(rt.method, rt.path, rt.body); r.status != 409 || r.code() != "ytdlp_unmanaged" {
			t.Errorf("%s %s: %d %s", rt.method, rt.path, r.status, r.raw)
		}
	}
	for _, a := range s.auditActions() {
		if strings.HasPrefix(a, "ytdlp.") {
			t.Fatalf("unmanaged request audited: %s", a)
		}
	}
}

func TestYtdlpEvents(t *testing.T) {
	old := sseHeartbeat
	sseHeartbeat = 200 * time.Millisecond
	t.Cleanup(func() { sseHeartbeat = old })

	s, _, admin, bob := ytdlpStack(t, true)
	adminEv, bobEv := admin.events(), bob.events()
	for _, ev := range []*sseReader{adminEv, bobEv} {
		if name, _, ok := ev.next(); !ok || name != "ready" {
			t.Fatalf("first event: %q", name)
		}
	}

	admin.must(202, "POST", "/admin/ytdlp/install", map[string]any{"version": "latest"})
	states := map[string]bool{}
	updated := false
	for !states["done"] || !updated {
		name, data, ok := adminEv.next()
		if !ok {
			t.Fatalf("admin stream ended; states %v", states)
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			t.Fatalf("%s: %q", name, data)
		}
		switch name {
		case "ytdlp_install":
			if v["version"] != ytNew || states["failed"] {
				t.Fatalf("ytdlp_install: %q", data)
			}
			states[v["state"].(string)] = true
		case "ytdlp_updated":
			if v["from_version"] != nil || v["to_version"] != ytNew || v["actor_type"] != "user" {
				t.Fatalf("ytdlp_updated: %q", data)
			}
			updated = true
		}
	}
	if !states["downloading"] || !states["verifying"] || !states["testing"] {
		t.Fatalf("install states seen: %v", states)
	}
	s.waitInstall(admin, ytNew)

	// The regular user's stream got none of it: the next event is the
	// end of the session.
	bob.must(204, "POST", "/auth/logout", nil)
	for {
		name, data, ok := bobEv.next()
		if !ok {
			t.Fatal("user stream ended without session_revoked")
		}
		if strings.HasPrefix(name, "ytdlp_") {
			t.Fatalf("user got %s: %q", name, data)
		}
		if name == "session_revoked" {
			break
		}
	}
}
