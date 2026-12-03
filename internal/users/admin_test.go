package users_test

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

func adminActor(u users.User) audit.Actor {
	return audit.Actor{Type: audit.ActorUser, UserID: u.ID, Username: u.Username}
}

func strp(s string) *string { return &s }

func auditCount(t *testing.T, st *store.Store, action audit.Action) int {
	t.Helper()
	var n int
	if err := st.R.QueryRow(`SELECT count(*) FROM audit_logs WHERE action = ?`, string(action)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func roleOf(t *testing.T, st *store.Store, id int64) string {
	t.Helper()
	u, err := store.GetUserByID(context.Background(), st.R, id)
	if err != nil {
		t.Fatal(err)
	}
	return u.Role
}

func insertSession(t *testing.T, st *store.Store, userID int64, token string, lastSeen time.Time, expires time.Time, revoked bool) {
	t.Helper()
	var rev sql.Null[store.Time]
	if revoked {
		rev = sql.Null[store.Time]{V: store.NewTime(lastSeen), Valid: true}
	}
	_, err := st.W.Exec(`INSERT INTO sessions (user_id, token_hash, created_at, last_seen_at, idle_expires_at, absolute_expires_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, userID, []byte(token), store.NewTime(lastSeen), store.NewTime(lastSeen),
		store.NewTime(expires), store.NewTime(expires), rev)
	if err != nil {
		t.Fatal(err)
	}
}

func insertImage(t *testing.T, st *store.Store, userID int64, active bool, version int, updated time.Time) int64 {
	t.Helper()
	res, err := st.W.Exec(`INSERT INTO user_images (user_id, file_path, original_filename, mime_type, is_active, created_at, updated_at, storage_version)
		VALUES (?, 'x', 'x.jpg', 'image/jpeg', ?, ?, ?, ?)`, userID, active, store.NewTime(updated), store.NewTime(updated), version)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestAdminListAndGet(t *testing.T) {
	st, svc := setup(t)
	ctx := context.Background()
	alice, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "Alice", Email: "alice@example.com", Role: "admin", Password: goodPassword})
	if err != nil {
		t.Fatal(err)
	}
	xy := create(t, svc, "x_y", "user")
	create(t, svc, "xay", "user")
	pct, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "pct", Email: "50%off@example.com", Role: "user", Password: goodPassword})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	insertSession(t, st, alice.ID, "a1", now.Add(-time.Hour), now.Add(time.Hour), false)
	insertSession(t, st, alice.ID, "a2", now.Add(-time.Minute), now.Add(time.Hour), false)
	insertSession(t, st, alice.ID, "a3", now.Add(-time.Second), now.Add(time.Hour), true) // revoked, but the newest activity
	insertSession(t, st, alice.ID, "a4", now.Add(-2*time.Hour), now.Add(-time.Minute), false)
	insertImage(t, st, alice.ID, false, 2, now)
	img := insertImage(t, st, alice.ID, true, 2, now.Add(-time.Minute))
	insertImage(t, st, xy.ID, true, 1, now) // not imported yet: no avatar

	a, err := svc.AdminGet(ctx, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.ActiveSessions != 2 || a.LastSeenAt == nil || !a.LastSeenAt.Equal(store.NewTime(now.Add(-time.Second)).Time) ||
		a.AvatarID != img || !a.AvatarUpdatedAt.Equal(store.NewTime(now.Add(-time.Minute)).Time) || a.Email != "alice@example.com" {
		t.Fatalf("alice: %+v", a)
	}
	x, err := svc.AdminGet(ctx, xy.ID)
	if err != nil || x.ActiveSessions != 0 || x.LastSeenAt != nil || x.AvatarID != 0 {
		t.Fatalf("x_y: %+v %v", x, err)
	}
	if _, err := svc.AdminGet(ctx, 9999); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}

	names := func(list []users.AdminUser) string {
		var out []string
		for _, u := range list {
			out = append(out, u.Username)
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct {
		q, want string
		total   int
	}{
		{"", "Alice,x_y,xay,pct", 4},
		{"ALI", "Alice", 1},
		{"EXAMPLE.COM", "Alice,pct", 2},
		{"x_y", "x_y", 1}, // _ is not a wildcard
		{"%", "pct", 1},   // nor is %
		{"nobody", "", 0},
	} {
		list, total, err := svc.AdminList(ctx, tc.q, 1, 20)
		if err != nil || names(list) != tc.want || total != tc.total {
			t.Errorf("q=%q: %q total %d %v, want %q total %d", tc.q, names(list), total, err, tc.want, tc.total)
		}
	}
	list, total, err := svc.AdminList(ctx, "", 2, 3)
	if err != nil || total != 4 || len(list) != 1 || list[0].ID != pct.ID {
		t.Fatalf("page 2: %+v %d %v", list, total, err)
	}
}

func TestAdminUpdate(t *testing.T) {
	st, svc := setup(t)
	ctx := context.Background()
	admin := create(t, svc, "admin", "admin")
	bob := create(t, svc, "bob", "user")
	create(t, svc, "taken", "user")
	if _, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "other", Email: "used@example.com", Role: "user", Password: goodPassword}); err != nil {
		t.Fatal(err)
	}
	act := adminActor(admin)

	for _, tc := range []struct {
		upd  users.AdminUpdate
		want error
	}{
		{users.AdminUpdate{ConfirmUsername: "Bob", Username: strp("bobby")}, users.ErrConfirmationMismatch},
		{users.AdminUpdate{ConfirmUsername: "bob", Username: strp("b")}, users.ErrInvalidUsername},
		{users.AdminUpdate{ConfirmUsername: "bob", Email: strp("nope")}, users.ErrInvalidEmail},
		{users.AdminUpdate{ConfirmUsername: "bob", Role: strp("root")}, users.ErrInvalidRole},
		{users.AdminUpdate{ConfirmUsername: "bob", Username: strp("taken")}, users.ErrUsernameTaken},
		{users.AdminUpdate{ConfirmUsername: "bob", Email: strp("USED@example.com")}, users.ErrEmailTaken},
		// A failing part rolls back the parts before it.
		{users.AdminUpdate{ConfirmUsername: "bob", Username: strp("bobby"), Email: strp("used@example.com")}, users.ErrEmailTaken},
	} {
		if _, err := svc.AdminUpdate(ctx, act, bob.ID, tc.upd); !errors.Is(err, tc.want) {
			t.Errorf("%+v: %v, want %v", tc.upd, err, tc.want)
		}
	}
	if _, err := svc.AdminUpdate(ctx, act, 9999, users.AdminUpdate{ConfirmUsername: "x", Role: strp("user")}); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if n := auditCount(t, st, audit.UserUpdated) + auditCount(t, st, audit.UserRoleChanged); n != 0 {
		t.Fatalf("refused updates wrote %d audit rows", n)
	}
	if u, _ := svc.GetByID(ctx, bob.ID); u.Username != "bob" || u.Email != "" {
		t.Fatalf("bob changed: %+v", u)
	}

	// A pending reset link (sent to the old address) stops working.
	if err := store.SetToken(ctx, st.W, store.TokenPasswordReset, bob.ID, "hash", sql.Null[store.Time]{V: store.NewTime(time.Now().Add(time.Hour)), Valid: true}); err != nil {
		t.Fatal(err)
	}
	addSession(t, st, bob.ID, "bob-1")
	res, err := svc.AdminUpdate(ctx, act, bob.ID, users.AdminUpdate{ConfirmUsername: "bob", Username: strp("bobby"), Email: strp(" Bob@Example.com ")})
	if err != nil || res.RoleChanged {
		t.Fatalf("rename: %+v %v", res, err)
	}
	u, _ := svc.GetByID(ctx, bob.ID)
	if u.Username != "bobby" || u.Email != "bob@example.com" || !u.EmailVerified {
		t.Fatalf("after rename: %+v", u)
	}
	if _, _, err := store.GetUserByToken(ctx, st.R, store.TokenPasswordReset, "hash"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reset token kept: %v", err)
	}
	if activeSessions(t, st, bob.ID) != 1 {
		t.Fatal("a rename revoked sessions")
	}
	var details string
	if err := st.R.QueryRow(`SELECT details FROM audit_logs WHERE action = ?`, string(audit.UserUpdated)).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if details != `{"email_removed":false,"fields":["username","email"],"new_username":"bobby","old_username":"bob"}` {
		t.Fatalf("details: %s", details)
	}

	// Same values: nothing changes and nothing is audited.
	if _, err := svc.AdminUpdate(ctx, act, bob.ID, users.AdminUpdate{ConfirmUsername: "bobby", Username: strp("bobby"), Email: strp("bob@example.com"), Role: strp("user")}); err != nil {
		t.Fatal(err)
	}
	if auditCount(t, st, audit.UserUpdated) != 1 || auditCount(t, st, audit.UserRoleChanged) != 0 {
		t.Fatal("a no-op update was audited")
	}

	// Removing the email.
	if _, err := svc.AdminUpdate(ctx, act, bob.ID, users.AdminUpdate{ConfirmUsername: "bobby", Email: strp("")}); err != nil {
		t.Fatal(err)
	}
	if u, _ := svc.GetByID(ctx, bob.ID); u.Email != "" {
		t.Fatalf("email not removed: %+v", u)
	}

	// Promotion revokes the sessions.
	res, err = svc.AdminUpdate(ctx, act, bob.ID, users.AdminUpdate{ConfirmUsername: "bobby", Role: strp("admin")})
	if err != nil || !res.RoleChanged || res.SessionsRevoked != 1 || activeSessions(t, st, bob.ID) != 0 || roleOf(t, st, bob.ID) != "admin" {
		t.Fatalf("promote: %+v %v", res, err)
	}
	if err := st.R.QueryRow(`SELECT details FROM audit_logs WHERE action = ?`, string(audit.UserRoleChanged)).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if details != `{"from":"user","sessions_revoked":1,"to":"admin"}` {
		t.Fatalf("role details: %s", details)
	}
}

func TestAdminLastAdminRule(t *testing.T) {
	st, svc := setup(t)
	ctx := context.Background()
	admin := create(t, svc, "admin", "admin")
	user := create(t, svc, "user", "user")
	addSession(t, st, admin.ID, "admin-1")

	// Demoting oneself as the only admin.
	if _, err := svc.AdminUpdate(ctx, adminActor(admin), admin.ID, users.AdminUpdate{ConfirmUsername: "admin", Username: strp("renamed"), Role: strp("user")}); !errors.Is(err, users.ErrLastAdmin) {
		t.Fatalf("demote last admin: %v", err)
	}
	if u, _ := svc.GetByID(ctx, admin.ID); u.Role != "admin" || u.Username != "admin" || activeSessions(t, st, admin.ID) != 1 {
		t.Fatalf("refused demotion changed something: %+v", u)
	}
	// Deleting the only admin (only possible for an actor who is no longer
	// an admin by the time the transaction runs).
	called := false
	prepare := func(context.Context) error { called = true; return nil }
	if _, err := svc.AdminDelete(ctx, adminActor(user), admin.ID, "admin", prepare); !errors.Is(err, users.ErrLastAdmin) || called {
		t.Fatalf("delete last admin: %v (prepare called: %v)", err, called)
	}
	if n := auditCount(t, st, audit.UserRoleChanged) + auditCount(t, st, audit.UserUpdated) + auditCount(t, st, audit.UserDeleted); n != 0 {
		t.Fatalf("refused requests wrote %d audit rows", n)
	}

	// With a second admin, both work.
	second := create(t, svc, "second", "admin")
	if _, err := svc.AdminUpdate(ctx, adminActor(second), admin.ID, users.AdminUpdate{ConfirmUsername: "admin", Role: strp("user")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AdminUpdate(ctx, adminActor(second), second.ID, users.AdminUpdate{ConfirmUsername: "second", Role: strp("user")}); !errors.Is(err, users.ErrLastAdmin) {
		t.Fatalf("demote the remaining admin: %v", err)
	}
}

// TestConcurrentMutualDemotion has two admins demote each other at the same
// time, many times over: one of them must always remain.
func TestConcurrentMutualDemotion(t *testing.T) {
	st, svc := setup(t)
	ctx := context.Background()
	a := create(t, svc, "aaa", "admin")
	b := create(t, svc, "bbb", "admin")
	for round := range 20 {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, pair := range [][2]users.User{{a, b}, {b, a}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = svc.AdminUpdate(ctx, adminActor(pair[0]), pair[1].ID,
					users.AdminUpdate{ConfirmUsername: pair[1].Username, Role: strp("user")})
			}()
		}
		wg.Wait()
		admins, err := store.CountAdmins(ctx, st.R, 0)
		if err != nil {
			t.Fatal(err)
		}
		lastAdmin := 0
		for _, err := range errs {
			if errors.Is(err, users.ErrLastAdmin) {
				lastAdmin++
			} else if err != nil {
				t.Fatal(err)
			}
		}
		if admins != 1 || lastAdmin != 1 {
			t.Fatalf("round %d: %d admins, %d refusals", round, admins, lastAdmin)
		}
		// Promote both again for the next round.
		for _, u := range []users.User{a, b} {
			if roleOf(t, st, u.ID) == "user" {
				if _, err := svc.SetRole(ctx, audit.CLI, u.Username, "admin", false); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestAdminSetPasswordAndRevoke(t *testing.T) {
	st, svc := setup(t)
	ctx := context.Background()
	admin := create(t, svc, "admin", "admin")
	bob := create(t, svc, "bob", "user")
	act := adminActor(admin)
	addSession(t, st, bob.ID, "bob-1")
	addSession(t, st, bob.ID, "bob-2")

	var pe *password.PolicyError
	if _, err := svc.AdminSetPassword(ctx, act, bob.ID, "bob", "short", false); !errors.As(err, &pe) {
		t.Fatalf("weak password: %v", err)
	}
	if _, err := svc.AdminSetPassword(ctx, act, bob.ID, "BOB", "another-long-password", false); !errors.Is(err, users.ErrConfirmationMismatch) {
		t.Fatalf("mismatch: %v", err)
	}
	if _, err := svc.AdminSetPassword(ctx, act, 9999, "bob", "another-long-password", false); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if auditCount(t, st, audit.UserPasswordSet) != 0 || activeSessions(t, st, bob.ID) != 2 {
		t.Fatal("refused password change had an effect")
	}
	n, err := svc.AdminSetPassword(ctx, act, bob.ID, "bob", "another-long-password", true)
	if err != nil || n != 2 || activeSessions(t, st, bob.ID) != 0 {
		t.Fatalf("set: %d %v", n, err)
	}
	if _, err := svc.Authenticate(ctx, audit.Actor{}, "bob", "another-long-password"); err != nil {
		t.Fatalf("new password: %v", err)
	}
	var details string
	_ = st.R.QueryRow(`SELECT details FROM audit_logs WHERE action = ?`, string(audit.UserPasswordSet)).Scan(&details)
	if details != `{"generated":true,"sessions_revoked":2}` {
		t.Fatalf("details: %s", details)
	}

	addSession(t, st, bob.ID, "bob-3")
	if n, err := svc.AdminRevokeSessions(ctx, act, bob.ID); err != nil || n != 1 || activeSessions(t, st, bob.ID) != 0 {
		t.Fatalf("revoke: %d %v", n, err)
	}
	if n, err := svc.AdminRevokeSessions(ctx, act, bob.ID); err != nil || n != 0 || auditCount(t, st, audit.UserSessionsRevoked) != 2 {
		t.Fatalf("revoke none: %d %v", n, err)
	}
	if _, err := svc.AdminRevokeSessions(ctx, act, 9999); !errors.Is(err, users.ErrNotFound) || auditCount(t, st, audit.UserSessionsRevoked) != 2 {
		t.Fatalf("unknown: %v", err)
	}
}

func count(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.R.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func TestAdminDelete(t *testing.T) {
	st, svc := setup(t)
	ctx := context.Background()
	admin := create(t, svc, "admin", "admin")
	bob := create(t, svc, "bob", "user")
	keep := create(t, svc, "keep", "user")
	act := adminActor(admin)

	// Rows in every table that points at users, for bob and for keep.
	now := store.NewTime(time.Now())
	for _, u := range []users.User{bob, keep} {
		addSession(t, st, u.ID, "s-"+u.Username)
		insertImage(t, st, u.ID, true, 2, time.Now())
		for _, q := range []string{
			`INSERT INTO refresh_tokens (user_id, token_hash, expires_at, created_at) VALUES (?, 'h-` + u.Username + `', ?, ?)`,
			`INSERT INTO api_keys (user_id, name, prefix, key_hash, created_at) VALUES (?, 'k', 'p', 'kh-` + u.Username + `', ?)`,
			`INSERT INTO jobs (user_id, job_type, status, created_at) VALUES (?, 'download', 'finished', ?)`,
		} {
			args := []any{u.ID, now}
			if strings.Count(q, "?") == 3 {
				args = append(args, now)
			}
			if _, err := st.W.Exec(q, args...); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		if _, err := st.W.Exec(`INSERT INTO job_files (job_id, idx, path, size_bytes) SELECT id, 0, 'f', 1 FROM jobs WHERE user_id = ?`, u.ID); err != nil {
			t.Fatal(err)
		}
		if err := store.SetSetting(ctx, st.W, store.DismissedSettingKey(u.ID), "2026.01.01", now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.W.Exec(`INSERT INTO remote_machines (name, host, username, download_folder, created_at, updated_at) VALUES ('m', 'h', 'u', '/', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.Exec(`INSERT INTO user_remote_machines (user_id, remote_machine_id, created_at) SELECT ?, id, ? FROM remote_machines`, bob.ID, now); err != nil {
		t.Fatal(err)
	}
	// Something bob did, which stays in the log.
	if err := audit.Record(ctx, st.W, adminActor(bob), audit.Event{Action: audit.Logout, Target: audit.UserTarget(bob.ID)}, time.Now()); err != nil {
		t.Fatal(err)
	}

	called := 0
	prepare := func(context.Context) error { called++; return nil }
	for _, tc := range []struct {
		actor   audit.Actor
		id      int64
		confirm string
		want    error
	}{
		{act, bob.ID, "Bob", users.ErrConfirmationMismatch},
		{act, 9999, "bob", users.ErrNotFound},
		{act, admin.ID, "admin", users.ErrCannotDeleteSelf},
	} {
		if _, err := svc.AdminDelete(ctx, tc.actor, tc.id, tc.confirm, prepare); !errors.Is(err, tc.want) {
			t.Errorf("delete %d %q: %v, want %v", tc.id, tc.confirm, err, tc.want)
		}
	}
	if called != 0 || auditCount(t, st, audit.UserDeleted) != 0 {
		t.Fatalf("refused deletes: prepare called %d times, %d audit rows", called, auditCount(t, st, audit.UserDeleted))
	}
	// prepare's error stops the delete.
	boom := errors.New("boom")
	if _, err := svc.AdminDelete(ctx, act, bob.ID, "bob", func(context.Context) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("prepare error: %v", err)
	}

	u, err := svc.AdminDelete(ctx, act, bob.ID, "bob", prepare)
	if err != nil || u.ID != bob.ID || called != 1 {
		t.Fatalf("delete: %+v %v (prepare called %d times)", u, err, called)
	}
	for _, tbl := range store.UserOwnedTables {
		if n := count(t, st, `SELECT count(*) FROM `+tbl.Table+` WHERE `+tbl.Column+` = ?`, bob.ID); n != 0 {
			t.Errorf("%s: %d rows of bob left", tbl.Table, n)
		}
		if n := count(t, st, `SELECT count(*) FROM `+tbl.Table+` WHERE `+tbl.Column+` = ?`, keep.ID); tbl.Table != "user_remote_machines" && n != 1 {
			t.Errorf("%s: %d rows of keep, want 1", tbl.Table, n)
		}
	}
	if n := count(t, st, `SELECT count(*) FROM job_files`); n != 1 {
		t.Errorf("job_files: %d rows, want keep's 1", n)
	}
	if n := count(t, st, `SELECT count(*) FROM settings WHERE key LIKE 'ytdlp.dismissed.%'`); n != 1 {
		t.Errorf("dismissed settings: %d, want keep's 1", n)
	}
	if n := count(t, st, `SELECT count(*) FROM users WHERE id = ?`, bob.ID); n != 0 {
		t.Error("user row left")
	}
	if n := count(t, st, `SELECT count(*) FROM audit_logs WHERE action = ? AND user_id IS NULL AND username = 'bob'`, string(audit.Logout)); n != 1 {
		t.Error("bob's own audit row was not kept (unlinked, with the username)")
	}
	var details, target string
	_ = st.R.QueryRow(`SELECT details, target_id FROM audit_logs WHERE action = ? AND user_id = ?`, string(audit.UserDeleted), admin.ID).Scan(&details, &target)
	if details != `{"username":"bob"}` || target != strconv.FormatInt(bob.ID, 10) {
		t.Fatalf("audit: %s %s", details, target)
	}
	if _, err := svc.AdminDelete(ctx, act, bob.ID, "bob", prepare); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

// TestUserOwnedTablesComplete fails when a migration adds a table that
// points at users without DeleteUserData knowing about it.
func TestUserOwnedTablesComplete(t *testing.T) {
	st, _ := setup(t)
	rows, err := st.R.Query(`SELECT m.name, f."from" FROM sqlite_master m, pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' AND f."table" = 'users' ORDER BY m.name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var tbl, col string
		if err := rows.Scan(&tbl, &col); err != nil {
			t.Fatal(err)
		}
		got = append(got, tbl+"."+col)
	}
	want := []string{"audit_logs.user_id"}
	for _, t := range store.UserOwnedTables {
		want = append(want, t.Table+"."+t.Column)
	}
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("tables pointing at users: %v\nhandled: %v", got, want)
	}
}
