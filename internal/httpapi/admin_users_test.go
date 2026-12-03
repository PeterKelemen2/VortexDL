package httpapi

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/avatars"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// userID looks a user's ID up by username.
func (s *stack) userID(username string) int64 {
	s.t.Helper()
	u, err := store.GetUserByUsername(context.Background(), s.st.R, username)
	if err != nil {
		s.t.Fatalf("user %q: %v", username, err)
	}
	return u.ID
}

// addUser creates a user through the API and returns a client signed in as them.
func (s *stack) addUser(admin *client, username, role string) *client {
	s.t.Helper()
	admin.must(201, "POST", "/admin/users", map[string]any{"username": username, "role": role, "password": pw})
	c := s.client()
	c.must(200, "POST", "/auth/login", map[string]string{"username": username, "password": pw})
	return c
}

func userPath(id int64, rest string) string {
	return "/admin/users/" + strconv.FormatInt(id, 10) + rest
}

func expectCode(t *testing.T, r resp, status int, code string) {
	t.Helper()
	if r.status != status || r.code() != code {
		t.Fatalf("got %d %s, want %d %s", r.status, r.raw, status, code)
	}
}

// expectFields checks a 422 validation_failed naming these fields.
func expectFields(t *testing.T, r resp, names ...string) {
	t.Helper()
	expectCode(t, r, 422, "validation_failed")
	f, _ := r.body["error"].(map[string]any)["fields"].(map[string]any)
	for _, n := range names {
		if f[n] == nil {
			t.Fatalf("no message for %s: %s", n, r.raw)
		}
	}
}

// expectAdminUser checks that body has exactly the AdminUser fields.
func expectAdminUser(t *testing.T, body map[string]any) {
	t.Helper()
	want := []string{"id", "username", "email", "email_verified", "role", "avatar_url", "active_sessions", "last_seen_at", "created_at", "updated_at"}
	if len(body) != len(want) {
		t.Fatalf("AdminUser has %d fields, want %d: %v", len(body), len(want), body)
	}
	for _, k := range want {
		if _, ok := body[k]; !ok {
			t.Fatalf("AdminUser lacks %s: %v", k, body)
		}
	}
}

func TestAdminUserRoutesAccess(t *testing.T) {
	s := newStack(t, stackOpts{})
	admin := setupAdmin(t, s)
	bob := s.addUser(admin, "bob", "user")
	bobID := s.userID("bob")
	anon := s.client()

	routes := []struct {
		method, path string
		body         any
	}{
		{"GET", "/admin/users", nil},
		{"GET", userPath(bobID, ""), nil},
		{"PATCH", userPath(bobID, ""), map[string]any{"confirm_username": "bob", "role": "admin"}},
		{"DELETE", userPath(bobID, "?confirm_username=bob"), nil},
		{"POST", userPath(bobID, "/password"), map[string]any{"confirm_username": "bob", "generate": true}},
		{"DELETE", userPath(bobID, "/sessions"), nil},
	}
	for _, rt := range routes {
		expectCode(t, anon.do(rt.method, rt.path, rt.body), 401, "unauthenticated")
		expectCode(t, bob.do(rt.method, rt.path, rt.body), 403, "forbidden")
	}
	// Nothing happened to bob.
	bob.must(200, "GET", "/auth/me", nil)
	for _, a := range []audit.Action{audit.UserUpdated, audit.UserRoleChanged, audit.UserDeleted, audit.UserPasswordSet, audit.UserSessionsRevoked} {
		if n := s.auditCount(a); n != 0 {
			t.Fatalf("%s: %d rows after refused requests", a, n)
		}
	}

	// Unknown and malformed IDs.
	for _, id := range []string{"9999", "0", "-1", "abc"} {
		p := "/admin/users/" + id
		expectCode(t, admin.do("GET", p, nil), 404, "not_found")
		expectCode(t, admin.do("PATCH", p, map[string]any{"confirm_username": "x", "role": "user"}), 404, "not_found")
		expectCode(t, admin.do("DELETE", p+"?confirm_username=x", nil), 404, "not_found")
		expectCode(t, admin.do("POST", p+"/password", map[string]any{"confirm_username": "x", "generate": true}), 404, "not_found")
		expectCode(t, admin.do("DELETE", p+"/sessions", nil), 404, "not_found")
	}
	if n := s.auditCount(audit.UserSessionsRevoked) + s.auditCount(audit.UserPasswordSet); n != 0 {
		t.Fatalf("unknown users: %d audit rows", n)
	}
}

func TestAdminListAndGetUsers(t *testing.T) {
	s := newStack(t, stackOpts{})
	admin := setupAdmin(t, s)
	r := admin.must(201, "POST", "/admin/users", map[string]any{"username": "Carol_1", "email": "carol@example.com", "role": "user", "password": pw})
	created := r.body["user"].(map[string]any)
	expectAdminUser(t, created)
	if created["avatar_url"] != nil || created["active_sessions"] != float64(0) || created["last_seen_at"] != nil || created["email"] != "carol@example.com" {
		t.Fatalf("created: %v", created)
	}
	s.expectAudit("adminCreateUser", audit.UserCreated, s.userID("admin"), audit.UserTarget(s.userID("Carol_1")))
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "Carol1", "role": "user", "password": pw})
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "dave", "role": "admin", "password": pw})

	carolID := s.userID("Carol_1")
	carol := s.client()
	carol.must(200, "POST", "/auth/login", map[string]string{"username": "Carol_1", "password": pw})
	carol2 := s.client()
	carol2.must(200, "POST", "/auth/login", map[string]string{"username": "Carol_1", "password": pw})
	carol2.must(204, "POST", "/auth/logout", nil)

	// An active profile image, as the avatars service stores it.
	updated := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	res, err := s.st.W.Exec(`INSERT INTO user_images (user_id, file_path, original_filename, mime_type, is_active, created_at, updated_at, storage_version)
		VALUES (?, 'x', 'x.jpg', 'image/jpeg', 1, ?, ?, 2)`, carolID, store.NewTime(updated), store.NewTime(updated))
	if err != nil {
		t.Fatal(err)
	}
	imgID, _ := res.LastInsertId()

	r = admin.must(200, "GET", userPath(carolID, ""), nil)
	expectAdminUser(t, r.body)
	if r.body["username"] != "Carol_1" || r.body["role"] != "user" || r.body["email_verified"] != true ||
		r.body["active_sessions"] != float64(1) || r.body["last_seen_at"] == nil ||
		r.body["avatar_url"] != avatars.URL(imgID, "avatar", updated) {
		t.Fatalf("get: %v", r.body)
	}

	names := func(r resp) string {
		var out []string
		for _, it := range r.body["items"].([]any) {
			out = append(out, it.(map[string]any)["username"].(string))
		}
		return strings.Join(out, ",")
	}
	r = admin.must(200, "GET", "/admin/users", nil)
	if names(r) != "admin,Carol_1,Carol1,dave" || r.body["total"] != float64(4) || r.body["page"] != float64(1) || r.body["page_size"] != float64(20) {
		t.Fatalf("list: %s", r.raw)
	}
	for _, it := range r.body["items"].([]any) {
		expectAdminUser(t, it.(map[string]any))
	}
	for q, want := range map[string]string{
		"carol":       "Carol_1,Carol1",
		"CAROL_":      "Carol_1",
		"EXAMPLE.com": "Carol_1",
		"%":           "",
		"zzz":         "",
	} {
		r := admin.must(200, "GET", "/admin/users?q="+url.QueryEscape(q), nil)
		if names(r) != want || r.body["total"] != float64(strings.Count(want, ",")+min(len(want), 1)) {
			t.Errorf("q=%q: %s", q, r.raw)
		}
	}
	r = admin.must(200, "GET", "/admin/users?page=2&page_size=3", nil)
	if names(r) != "dave" || r.body["total"] != float64(4) || r.body["page"] != float64(2) || r.body["page_size"] != float64(3) {
		t.Fatalf("page 2: %s", r.raw)
	}
	if r := admin.must(200, "GET", "/admin/users?page=9", nil); string(r.raw) == "" || len(r.body["items"].([]any)) != 0 {
		t.Fatalf("past the end: %s", r.raw)
	}
	expectFields(t, admin.do("GET", "/admin/users?page=0", nil), "page")
	expectFields(t, admin.do("GET", "/admin/users?page_size=101", nil), "page_size")
	expectFields(t, admin.do("GET", "/admin/users?q="+strings.Repeat("x", 256), nil), "q")
}

func TestAdminUpdateUserHTTP(t *testing.T) {
	old := sseHeartbeat
	sseHeartbeat = 100 * time.Millisecond
	t.Cleanup(func() { sseHeartbeat = old })

	s := newStack(t, stackOpts{jobs: true})
	admin := setupAdmin(t, s)
	adminID := s.userID("admin")
	bob := s.addUser(admin, "bob", "user")
	bobID := s.userID("bob")
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "taken", "email": "taken@example.com", "role": "user", "password": pw})
	p := userPath(bobID, "")

	// Refused requests change nothing and audit nothing.
	expectFields(t, admin.do("PATCH", p, map[string]any{"username": "bobby"}), "confirm_username")
	expectFields(t, admin.do("PATCH", p, map[string]any{"confirm_username": "bob"}), "username")
	expectCode(t, admin.do("PATCH", p, map[string]any{"confirm_username": "Bob", "username": "bobby"}), 422, "confirmation_mismatch")
	expectFields(t, admin.do("PATCH", p, map[string]any{"confirm_username": "bob", "username": "b!"}), "username")
	expectFields(t, admin.do("PATCH", p, map[string]any{"confirm_username": "bob", "email": "nope"}), "email")
	expectFields(t, admin.do("PATCH", p, map[string]any{"confirm_username": "bob", "role": "root"}), "role")
	expectCode(t, admin.do("PATCH", p, map[string]any{"confirm_username": "bob", "username": "taken"}), 409, "username_taken")
	expectCode(t, admin.do("PATCH", p, map[string]any{"confirm_username": "bob", "email": "taken@example.com"}), 409, "email_taken")
	expectCode(t, admin.do("PATCH", p, map[string]any{"confirm_username": "bob", "password": "x"}), 400, "invalid_request")
	if n := s.auditCount(audit.UserUpdated) + s.auditCount(audit.UserRoleChanged); n != 0 {
		t.Fatalf("refused updates wrote %d audit rows", n)
	}
	bob.must(200, "GET", "/auth/me", nil)

	// Rename and set an email: bob stays signed in.
	r := admin.must(200, "PATCH", p, map[string]any{"confirm_username": "bob", "username": " bobby ", "email": "Bobby@Example.com"})
	expectAdminUser(t, r.body)
	if r.body["username"] != "bobby" || r.body["email"] != "bobby@example.com" || r.body["email_verified"] != true || r.body["active_sessions"] != float64(1) {
		t.Fatalf("rename: %v", r.body)
	}
	d := s.expectAudit("adminUpdateUser", audit.UserUpdated, adminID, audit.UserTarget(bobID)).Details
	if d["old_username"] != "bob" || d["new_username"] != "bobby" || len(d["fields"].([]any)) != 2 {
		t.Fatalf("update audit: %v", d)
	}
	bob.must(200, "GET", "/auth/me", nil)

	// Same values again: 200, no audit row.
	admin.must(200, "PATCH", p, map[string]any{"confirm_username": "bobby", "username": "bobby", "email": "bobby@example.com", "role": "user"})
	if s.auditCount(audit.UserUpdated) != 1 || s.auditCount(audit.UserRoleChanged) != 0 {
		t.Fatal("a no-op update was audited")
	}
	// email: null removes the address.
	if r := admin.must(200, "PATCH", p, map[string]any{"confirm_username": "bobby", "email": nil}); r.body["email"] != nil {
		t.Fatalf("remove email: %v", r.body)
	}

	// Promotion ends bob's sessions at once: requests get 401 and the
	// event stream ends with session_revoked.
	ev := bob.events()
	ev.next() // ready
	r = admin.must(200, "PATCH", p, map[string]any{"confirm_username": "bobby", "role": "admin"})
	if r.body["role"] != "admin" || r.body["active_sessions"] != float64(0) {
		t.Fatalf("promote: %v", r.body)
	}
	d = s.expectAudit("adminUpdateUser", audit.UserRoleChanged, adminID, audit.UserTarget(bobID)).Details
	if d["from"] != "user" || d["to"] != "admin" || d["sessions_revoked"] != float64(1) {
		t.Fatalf("role audit: %v", d)
	}
	expectCode(t, bob.do("GET", "/auth/me", nil), 401, "unauthenticated")
	if name, _, ok := ev.next(); !ok || name != "session_revoked" {
		t.Fatalf("event stream after the role change: %q %v", name, ok)
	}

	// The last admin can't be demoted, even by themselves.
	admin.must(200, "PATCH", p, map[string]any{"confirm_username": "bobby", "role": "user"})
	before := s.auditCount(audit.UserRoleChanged)
	expectCode(t, admin.do("PATCH", userPath(adminID, ""), map[string]any{"confirm_username": "admin", "role": "user"}), 409, "last_admin")
	if s.auditCount(audit.UserRoleChanged) != before {
		t.Fatal("refused demotion audited")
	}
	admin.must(200, "GET", "/auth/me", nil)
}

// TestConcurrentMutualDemotionHTTP: two admins demote each other at the
// same moment. One request wins; the other is refused (409 last_admin, or
// 401 if its session was already revoked by the winner).
func TestConcurrentMutualDemotionHTTP(t *testing.T) {
	s := newStack(t, stackOpts{})
	a := setupAdmin(t, s)
	b := s.addUser(a, "admin2", "admin")
	aID, bID := s.userID("admin"), s.userID("admin2")

	for round := range 10 {
		statuses := make([]int, 2)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, req := range []struct {
			c      *client
			target int64
			name   string
		}{{a, bID, "admin2"}, {b, aID, "admin"}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				statuses[i] = req.c.do("PATCH", userPath(req.target, ""), map[string]any{"confirm_username": req.name, "role": "user"}).status
			}()
		}
		close(start)
		wg.Wait()
		admins, err := store.CountAdmins(context.Background(), s.st.R, 0)
		if err != nil {
			t.Fatal(err)
		}
		ok := 0
		for _, st := range statuses {
			switch st {
			case 200:
				ok++
			case 409, 401, 403:
			default:
				t.Fatalf("round %d: status %d", round, st)
			}
		}
		if admins != 1 || ok != 1 {
			t.Fatalf("round %d: %d admins left, statuses %v", round, admins, statuses)
		}
		// Reset: both are admins again and sign in again.
		for _, name := range []string{"admin", "admin2"} {
			if _, err := s.st.W.Exec(`UPDATE users SET role_id = (SELECT id FROM roles WHERE name = 'admin') WHERE username = ?`, name); err != nil {
				t.Fatal(err)
			}
		}
		a = s.client()
		a.must(200, "POST", "/auth/login", map[string]string{"username": "admin", "password": pw})
		b = s.client()
		b.must(200, "POST", "/auth/login", map[string]string{"username": "admin2", "password": pw})
	}
}

func TestAdminSetUserPasswordHTTP(t *testing.T) {
	s := newStack(t, stackOpts{})
	admin := setupAdmin(t, s)
	adminID := s.userID("admin")
	bob := s.addUser(admin, "bob", "user")
	bobID := s.userID("bob")
	p := userPath(bobID, "/password")

	expectFields(t, admin.do("POST", p, map[string]any{"confirm_username": "bob"}), "new_password")
	expectFields(t, admin.do("POST", p, map[string]any{"confirm_username": "bob", "new_password": "another-long-password", "generate": true}), "new_password")
	expectFields(t, admin.do("POST", p, map[string]any{"generate": true}), "confirm_username")
	expectFields(t, admin.do("POST", p, map[string]any{"confirm_username": "bob", "new_password": "short"}), "new_password")
	expectFields(t, admin.do("POST", p, map[string]any{"confirm_username": "bob", "new_password": "password1234"}), "new_password")
	expectCode(t, admin.do("POST", p, map[string]any{"confirm_username": "bobby", "generate": true}), 422, "confirmation_mismatch")
	if s.auditCount(audit.UserPasswordSet) != 0 {
		t.Fatal("refused password change audited")
	}
	bob.must(200, "GET", "/auth/me", nil)

	// A chosen password: no generated_password in the response.
	r := admin.must(200, "POST", p, map[string]any{"confirm_username": "bob", "new_password": "another-long-password"})
	if len(r.body) != 0 {
		t.Fatalf("set: %s", r.raw)
	}
	d := s.expectAudit("adminSetUserPassword", audit.UserPasswordSet, adminID, audit.UserTarget(bobID)).Details
	if d["generated"] != false || d["sessions_revoked"] != float64(1) {
		t.Fatalf("audit: %v", d)
	}
	expectCode(t, bob.do("GET", "/auth/me", nil), 401, "unauthenticated")
	if r := s.client().login("bob", pw); r.status != 401 {
		t.Fatalf("old password still works: %d", r.status)
	}
	bob.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": "another-long-password"})

	// A generated one, shown once.
	r = admin.must(200, "POST", p, map[string]any{"confirm_username": "bob", "generate": true})
	gen, _ := r.body["generated_password"].(string)
	if len(r.body) != 1 || len(gen) < 12 {
		t.Fatalf("generate: %s", r.raw)
	}
	d = s.expectAudit("adminSetUserPassword", audit.UserPasswordSet, adminID, audit.UserTarget(bobID)).Details
	if d["generated"] != true || d["sessions_revoked"] != float64(1) {
		t.Fatalf("audit: %v", d)
	}
	var details string
	_ = s.st.R.QueryRow(`SELECT details FROM audit_logs WHERE action = ? ORDER BY id DESC LIMIT 1`, string(audit.UserPasswordSet)).Scan(&details)
	if strings.Contains(details, gen) {
		t.Fatal("the generated password is in the audit log")
	}
	expectCode(t, bob.do("GET", "/auth/me", nil), 401, "unauthenticated")
	bob.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": gen})
}

func TestAdminRevokeUserSessionsHTTP(t *testing.T) {
	s := newStack(t, stackOpts{})
	admin := setupAdmin(t, s)
	bob := s.addUser(admin, "bob", "user")
	bob2 := s.client()
	bob2.must(200, "POST", "/auth/login", map[string]string{"username": "bob", "password": pw})
	bobID := s.userID("bob")

	admin.must(204, "DELETE", userPath(bobID, "/sessions"), nil)
	d := s.expectAudit("adminRevokeUserSessions", audit.UserSessionsRevoked, s.userID("admin"), audit.UserTarget(bobID)).Details
	if d["sessions_revoked"] != float64(2) {
		t.Fatalf("audit: %v", d)
	}
	expectCode(t, bob.do("GET", "/auth/me", nil), 401, "unauthenticated")
	expectCode(t, bob2.do("GET", "/auth/me", nil), 401, "unauthenticated")
	admin.must(200, "GET", "/auth/me", nil)
	if r := admin.must(200, "GET", userPath(bobID, ""), nil); r.body["active_sessions"] != float64(0) {
		t.Fatalf("after revoke: %v", r.body)
	}
}

func pidAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestAdminDeleteUserHTTP(t *testing.T) {
	old := sseHeartbeat
	sseHeartbeat = 100 * time.Millisecond
	t.Cleanup(func() { sseHeartbeat = old })

	s := newStack(t, stackOpts{jobs: true})
	admin := setupAdmin(t, s)
	adminID := s.userID("admin")
	// bob is an admin, so he can also save to a host destination.
	bob := s.addUser(admin, "bob", "admin")
	bobID := s.userID("bob")
	ctx := context.Background()

	// A finished device job with files, a finished host job, a running job.
	dev := bob.waitJob(bob.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok"}).body["id"].(float64), done)
	host := bob.waitJob(bob.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/ok", "destination": "Videos"}).body["id"].(float64), done)
	if dev["status"] != "finished" || host["status"] != "finished" {
		t.Fatalf("jobs: %v %v", dev, host)
	}
	hostFile := filepath.Join(s.cfg.Destinations[0].Path, "Fake Video.mp4")
	deviceDir := filepath.Join(s.cfg.DeviceDir, strconv.FormatInt(bobID, 10))
	if !exists(t, hostFile) || !exists(t, deviceDir) {
		t.Fatal("job files missing before the delete")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	running := bob.must(202, "POST", "/jobs/downloads", map[string]any{"url": "https://media.example/slow?pid=" + pidFile}).body["id"].(float64)
	var pid int
	for deadline := time.Now().Add(10 * time.Second); pid == 0; {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if time.Now().After(deadline) {
			t.Fatal("slow job did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Profile image rows and files (as the avatars service lays them out),
	// and the dismissed yt-dlp notice.
	res, err := s.st.W.Exec(`INSERT INTO user_images (user_id, file_path, original_filename, mime_type, is_active, created_at, updated_at, storage_version)
		VALUES (?, 'x', 'x.jpg', 'image/jpeg', 1, ?, ?, 2)`, bobID, store.NewTime(time.Now()), store.NewTime(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	imgID, _ := res.LastInsertId()
	avatarDir := filepath.Join(s.avatarCfg.Dir, strconv.FormatInt(bobID, 10))
	if err := os.MkdirAll(filepath.Join(avatarDir, strconv.FormatInt(imgID, 10)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(avatarDir, strconv.FormatInt(imgID, 10), "avatar.jpg"), []byte("jpg"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSetting(ctx, s.st.W, store.DismissedSettingKey(bobID), "2026.01.01", store.NewTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	// bob also has an open event stream.
	ev := bob.events()
	ev.next() // ready

	// Refused deletes touch nothing: the running job keeps running.
	p := userPath(bobID, "")
	expectFields(t, admin.do("DELETE", p, nil), "confirm_username")
	expectFields(t, admin.do("DELETE", p+"?confirm_username=", nil), "confirm_username")
	expectCode(t, admin.do("DELETE", p+"?confirm_username=Bob", nil), 422, "confirmation_mismatch")
	expectCode(t, admin.do("DELETE", userPath(adminID, "?confirm_username=admin"), nil), 409, "cannot_delete_self")
	if s.auditCount(audit.UserDeleted) != 0 {
		t.Fatal("refused delete audited")
	}
	if j := bob.must(200, "GET", "/jobs/"+jsonNum(running), nil).body; j["status"] != "running" || !pidAlive(pid) {
		t.Fatalf("a refused delete stopped the job: %v", j)
	}

	admin.must(204, "DELETE", p+"?confirm_username=bob", nil)
	d := s.expectAudit("adminDeleteUser", audit.UserDeleted, adminID, audit.UserTarget(bobID)).Details
	if d["username"] != "bob" {
		t.Fatalf("audit: %v", d)
	}

	// The user and everything of theirs is gone.
	expectCode(t, admin.do("GET", p, nil), 404, "not_found")
	expectCode(t, bob.do("GET", "/auth/me", nil), 401, "unauthenticated")
	// The canceled job's last job_update may come first.
	name, _, ok := ev.next()
	for ok && name == "job_update" {
		name, _, ok = ev.next()
	}
	if !ok || name != "session_revoked" {
		t.Fatalf("event stream after the delete: %q %v", name, ok)
	}
	if _, _, ok := ev.next(); ok {
		t.Fatal("the stream went on after session_revoked")
	}
	for _, tbl := range store.UserOwnedTables {
		var n int
		if err := s.st.R.QueryRow(`SELECT count(*) FROM `+tbl.Table+` WHERE `+tbl.Column+` = ?`, bobID).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d rows left (%v)", tbl.Table, n, err)
		}
	}
	var n int
	if err := s.st.R.QueryRow(`SELECT count(*) FROM job_files f LEFT JOIN jobs j ON j.id = f.job_id WHERE j.id IS NULL`).Scan(&n); err != nil || n != 0 {
		t.Errorf("orphaned job_files: %d %v", n, err)
	}
	var found bool
	if ok, err := store.GetSetting(ctx, s.st.R, store.DismissedSettingKey(bobID), &found); ok || err != nil {
		t.Errorf("dismissed setting left: %v %v", ok, err)
	}
	for deadline := time.Now().Add(10 * time.Second); pidAlive(pid); {
		if time.Now().After(deadline) {
			t.Fatal("the running job's process survived the delete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if exists(t, deviceDir) {
		t.Error("device downloads left behind")
	}
	if exists(t, avatarDir) {
		t.Error("profile images left behind")
	}
	if !exists(t, hostFile) {
		t.Error("a file in a host destination was deleted")
	}
	// bob's earlier audit rows stay, with his name.
	if err := s.st.R.QueryRow(`SELECT count(*) FROM audit_logs WHERE username = 'bob' AND user_id IS NULL`).Scan(&n); err != nil || n == 0 {
		t.Errorf("bob's audit rows: %d %v", n, err)
	}
	// The name is free again.
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "bob", "role": "user", "password": pw})
}
