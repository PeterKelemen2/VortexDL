package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
)

// specRequired returns the required: list of a schema in api/openapi.yaml.
func specRequired(t *testing.T, schema string) []string {
	t.Helper()
	f, err := os.Open(specPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	in := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "    "+schema+":":
			in = true
		case in && strings.HasPrefix(line, "      required: ["):
			list := strings.TrimSuffix(strings.TrimPrefix(line, "      required: ["), "]")
			out := strings.Split(list, ", ")
			slices.Sort(out)
			return out
		case in && strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "     "):
			t.Fatalf("schema %s has no required list", schema)
		}
	}
	t.Fatalf("schema %s not found", schema)
	return nil
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (c *client) myID() int64 {
	c.t.Helper()
	return int64(c.must(200, "GET", "/auth/me", nil).body["id"].(float64))
}

// auditItems fetches a page of the audit log.
func auditItems(c *client, query string) (items []map[string]any, body map[string]any) {
	c.t.Helper()
	r := c.must(200, "GET", "/admin/audit-logs"+query, nil)
	for _, it := range r.body["items"].([]any) {
		items = append(items, it.(map[string]any))
	}
	return items, r.body
}

func actionsOf(items []map[string]any) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it["action"].(string)
	}
	return out
}

func TestAuditLogEndpoint(t *testing.T) {
	s := newStack(t, stackOpts{mode: config.RegistrationOpen})
	admin := setupAdmin(t, s)
	adminID := admin.myID()
	bob := s.client()
	bob.must(201, "POST", "/auth/register", map[string]any{"username": "bob", "password": pw})
	bobID := bob.myID()

	// Only admins may read it.
	s.client().must(401, "GET", "/admin/audit-logs", nil)
	if r := bob.do("GET", "/admin/audit-logs", nil); r.status != 403 || r.code() != "forbidden" {
		t.Fatalf("non-admin: %d %s", r.status, r.raw)
	}

	ctx := context.Background()
	// The CLI changes bob's role: about bob, but not by him, and no details.
	if err := audit.Record(ctx, s.st.W, audit.CLI, audit.Event{Action: audit.UserRoleChanged, Target: audit.UserTarget(bobID)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Rows the Python version wrote, older than everything else.
	old := store.NewTime(time.Now().Add(-24 * time.Hour))
	for _, a := range []string{"user.login", "user.2fa_enabled"} {
		if _, err := s.st.W.Exec(`INSERT INTO audit_logs (user_id, username, action, detail, ip_address, created_at)
			VALUES (?, 'bob', ?, 'name=laptop', '10.0.0.9', ?)`, bobID, a, old); err != nil {
			t.Fatal(err)
		}
	}

	items, body := auditItems(admin, "")
	want := []string{"admin.user_role_changed", "user.login", "user.register", "user.login", "user.register", "user.2fa_enabled", "user.login"}
	if !slices.Equal(actionsOf(items), want) {
		t.Fatalf("newest first: %v, want %v", actionsOf(items), want)
	}
	if body["total"] != float64(len(want)) || body["page"] != float64(1) || body["page_size"] != float64(50) {
		t.Fatalf("page meta: %v", body)
	}
	if got, spec := keysOf(body), []string{"items", "page", "page_size", "total"}; !slices.Equal(got, spec) {
		t.Fatalf("page keys %v, want %v", got, spec)
	}
	for _, it := range items {
		if got, spec := keysOf(it), specRequired(t, "AuditEvent"); !slices.Equal(got, spec) {
			t.Fatalf("event keys %v, want %v", got, spec)
		}
		if _, err := time.Parse(time.RFC3339Nano, it["created_at"].(string)); err != nil {
			t.Fatalf("created_at: %v", err)
		}
	}

	// A row this version wrote.
	reg := items[2]
	if reg["actor_type"] != "user" || reg["actor_id"] != float64(bobID) || reg["actor_username"] != "bob" ||
		reg["target_type"] != "user" || reg["target_id"] != strconv.FormatInt(bobID, 10) || reg["ip_address"] != "127.0.0.1" ||
		reg["details"].(map[string]any)["first_user"] != false {
		t.Fatalf("register event: %v", reg)
	}
	// No details: an empty object, never null.
	cli := items[0]
	if cli["actor_type"] != "cli" || cli["actor_id"] != nil || cli["actor_username"] != nil || cli["ip_address"] != nil ||
		len(cli["details"].(map[string]any)) != 0 || cli["target_id"] != strconv.FormatInt(bobID, 10) {
		t.Fatalf("cli event: %v", cli)
	}
	// Python-era rows: the name is kept, the free-form text is in details.
	legacy := items[5]
	if legacy["action"] != "user.2fa_enabled" || legacy["actor_type"] != "user" || legacy["actor_id"] != float64(bobID) ||
		legacy["target_type"] != nil || legacy["target_id"] != nil || legacy["ip_address"] != "10.0.0.9" ||
		legacy["details"].(map[string]any)["legacy_detail"] != "name=laptop" {
		t.Fatalf("legacy event: %v", legacy)
	}

	// Filters.
	items, body = auditItems(admin, "?action=user.login")
	if !slices.Equal(actionsOf(items), []string{"user.login", "user.login", "user.login"}) || body["total"] != float64(3) {
		t.Fatalf("action filter: %v", actionsOf(items))
	}
	items, _ = auditItems(admin, "?user_id="+strconv.FormatInt(bobID, 10))
	if want := []string{"admin.user_role_changed", "user.login", "user.register", "user.2fa_enabled", "user.login"}; !slices.Equal(actionsOf(items), want) {
		t.Fatalf("bob's events: %v, want %v", actionsOf(items), want)
	}
	items, _ = auditItems(admin, "?user_id="+strconv.FormatInt(adminID, 10)+"&action=user.login")
	if len(items) != 1 || items[0]["actor_id"] != float64(adminID) {
		t.Fatalf("admin's logins: %v", items)
	}
	items, body = auditItems(admin, "?page=2&page_size=3")
	if !slices.Equal(actionsOf(items), want[3:6]) || body["total"] != float64(len(want)) || body["page"] != float64(2) || body["page_size"] != float64(3) {
		t.Fatalf("page 2: %v %v", actionsOf(items), body)
	}
	if items, body = auditItems(admin, "?page=9"); len(items) != 0 || body["total"] != float64(len(want)) {
		t.Fatalf("past the end: %v", body)
	}
	if _, body = auditItems(admin, "?page_size=200"); body["page_size"] != float64(200) {
		t.Fatalf("max page size: %v", body)
	}

	for q, field := range map[string]string{
		"?action=user.2fa_enabled": "action", // recorded, but not an action this version knows
		"?action=nope":             "action",
		"?user_id=0":               "user_id",
		"?user_id=x":               "user_id",
		"?page=0":                  "page",
		"?page_size=0":             "page_size",
		"?page_size=201":           "page_size",
	} {
		r := admin.do("GET", "/admin/audit-logs"+q, nil)
		if r.status != 422 || r.code() != "validation_failed" || fieldsOf(r)[field] == nil {
			t.Errorf("%s: %d %s, want 422 on %s", q, r.status, r.raw, field)
		}
	}
}

func TestAdminSettingsEndpoint(t *testing.T) {
	gh := managertest.New(t)
	s := newStack(t, stackOpts{jobs: true, email: true, ytdlpGH: gh, trusted: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}})
	admin := setupAdmin(t, s)

	r := admin.must(200, "GET", "/admin/settings", nil)
	if got, spec := keysOf(r.body), specRequired(t, "EffectiveSettings"); !slices.Equal(got, spec) {
		t.Fatalf("keys %v, want %v", got, spec)
	}
	want := map[string]any{
		"version": "test", "registration_mode": "first-user", "email_enabled": true, "cookie_secure": "auto",
		"trusted_proxies": []any{"10.0.0.0/8"}, "destinations": []any{"Videos"}, "allow_create_folders": true,
		"device_download_retention_seconds": float64(3600), "device_download_quota_bytes": float64(1 << 30),
		"min_free_bytes": float64(0), "allow_private_download_targets": false, "job_worker_concurrency": float64(2),
		"playlist_max_items": float64(10), "ytdlp_managed": true,
	}
	for k, v := range want {
		got, _ := json.Marshal(r.body[k])
		exp, _ := json.Marshal(v)
		if string(got) != string(exp) {
			t.Errorf("%s = %s, want %s", k, got, exp)
		}
	}

	bob := s.client()
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "bob", "role": "user", "password": pw})
	bob.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": pw})
	if r := bob.do("GET", "/admin/settings", nil); r.status != 403 {
		t.Fatalf("non-admin: %d", r.status)
	}
	s.client().must(401, "GET", "/admin/settings", nil)

	// Without email, downloads or the version manager.
	for _, tc := range []struct {
		o       stackOpts
		managed bool
	}{{stackOpts{}, false}, {stackOpts{ytdlpPath: "/opt/yt-dlp"}, false}} {
		s := newStack(t, tc.o)
		r := setupAdmin(t, s).must(200, "GET", "/admin/settings", nil)
		if r.body["email_enabled"] != false || r.body["ytdlp_managed"] != tc.managed ||
			len(r.body["destinations"].([]any)) != 0 || len(r.body["trusted_proxies"].([]any)) != 0 {
			t.Errorf("%+v: %s", tc.o, r.raw)
		}
	}
}

// The configuration holds secrets; none may reach GET /admin/settings.
func TestEffectiveSettingsHasNoSecrets(t *testing.T) {
	secrets := []string{"smtp-password-s3cret", "ghp_github-token-s3cret", "initial-admin-s3cret", "smtp-user-s3cret"}
	cfg := config.Config{
		DatabasePath:     "/data/app.db",
		RegistrationMode: config.RegistrationOpen,
		CookieSecure:     "true",
		TrustedProxies:   []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("::1/128")},
		Bootstrap:        config.BootstrapAdmin{Username: "root", Email: "root@example.com", Password: secrets[2]},
		SMTP:             config.SMTP{Host: "smtp.example.com", Port: 587, Username: secrets[3], Password: secrets[0]},
		Downloads: config.Downloads{
			Retention: 90 * time.Minute, Quota: 5 << 30, MinFreeBytes: 1 << 20, Workers: 3, PlaylistMaxItems: 50,
			AllowPrivateTargets: true, AllowCreateFolders: true,
			Destinations: []config.Destination{{Name: "Movies", Path: "/mnt/secret-host-path"}},
		},
		Ytdlp: config.Ytdlp{GitHubToken: secrets[1], Dir: "/data/yt-dlp"},
	}
	b, err := json.Marshal(effectiveSettings(cfg, "2.0.0", true, true, []string{"Movies"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append(secrets, "/mnt/secret-host-path", "root@example.com") {
		if strings.Contains(string(b), s) {
			t.Errorf("response contains %q: %s", s, b)
		}
	}
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	if got, spec := keysOf(got), specRequired(t, "EffectiveSettings"); !slices.Equal(got, spec) {
		t.Fatalf("keys %v, want %v", got, spec)
	}
	want := `{"version":"2.0.0","registration_mode":"open","email_enabled":true,"cookie_secure":"true",` +
		`"trusted_proxies":["172.16.0.0/12","::1/128"],"destinations":["Movies"],"allow_create_folders":true,` +
		`"device_download_retention_seconds":5400,"device_download_quota_bytes":5368709120,"min_free_bytes":1048576,` +
		`"allow_private_download_targets":true,"job_worker_concurrency":3,"playlist_max_items":50,"ytdlp_managed":true}`
	if string(b) != want {
		t.Fatalf("settings:\n%s\nwant\n%s", b, want)
	}
}
