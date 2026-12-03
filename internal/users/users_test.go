package users_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

const goodPassword = "a-good-long-password"

func setup(t *testing.T) (*store.Store, *users.Service) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return st, users.NewService(st)
}

func create(t *testing.T, svc *users.Service, username, role string) users.User {
	t.Helper()
	u, err := svc.Create(context.Background(), audit.CLI, users.CreateParams{
		Username: username, Role: role, Password: goodPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func addSession(t *testing.T, st *store.Store, userID int64, token string) {
	t.Helper()
	now := store.NewTime(time.Now())
	_, err := st.W.Exec(`INSERT INTO sessions (user_id, token_hash, created_at, last_seen_at, idle_expires_at, absolute_expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`, userID, []byte(token), now, now, now, now)
	if err != nil {
		t.Fatal(err)
	}
}

func activeSessions(t *testing.T, st *store.Store, userID int64) int {
	t.Helper()
	var n int
	if err := st.R.QueryRow(`SELECT count(*) FROM sessions WHERE user_id = ? AND revoked_at IS NULL`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func auditActions(t *testing.T, st *store.Store) []string {
	t.Helper()
	rows, err := st.R.Query(`SELECT action || ':' || actor_type FROM audit_logs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestCreate(t *testing.T) {
	ctx := context.Background()
	st, svc := setup(t)

	u, err := svc.Create(ctx, audit.CLI, users.CreateParams{
		Username: "alice", Email: "  Alice@Example.COM ", Role: "admin", Password: goodPassword, EmailVerified: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "alice@example.com" || u.Role != "admin" || !u.EmailVerified {
		t.Fatalf("created %+v", u)
	}

	row, err := store.GetUserByUsername(ctx, st.R, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if ok, rehash, err := password.Verify(row.PasswordHash, goodPassword); !ok || rehash || err != nil {
		t.Fatalf("stored hash doesn't verify: %v %v %v", ok, rehash, err)
	}

	cases := []struct {
		p    users.CreateParams
		want error
	}{
		{users.CreateParams{Username: "alice", Role: "user", Password: goodPassword}, users.ErrUsernameTaken},
		{users.CreateParams{Username: "alice2", Email: "ALICE@example.com", Role: "user", Password: goodPassword}, users.ErrEmailTaken},
		{users.CreateParams{Username: "a", Role: "user", Password: goodPassword}, users.ErrInvalidUsername},
		{users.CreateParams{Username: "bad name", Role: "user", Password: goodPassword}, users.ErrInvalidUsername},
		{users.CreateParams{Username: "carol", Email: "Carol <c@x.io>", Role: "user", Password: goodPassword}, users.ErrInvalidEmail},
		{users.CreateParams{Username: "carol", Role: "root", Password: goodPassword}, users.ErrInvalidRole},
	}
	for _, c := range cases {
		if _, err := svc.Create(ctx, audit.CLI, c.p); !errors.Is(err, c.want) {
			t.Errorf("Create(%+v) = %v, want %v", c.p, err, c.want)
		}
	}

	var pe *password.PolicyError
	if _, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "dave", Role: "user", Password: "short"}); !errors.As(err, &pe) {
		t.Fatalf("weak password: %v, want PolicyError", err)
	}
	if _, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "dave", Role: "user", Password: "short", SkipPolicy: true}); err != nil {
		t.Fatalf("SkipPolicy: %v", err)
	}

	got := auditActions(t, st)
	want := []string{"admin.user_created:cli", "admin.user_created:cli"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("audit = %v, want %v (failed creates must not leave rows)", got, want)
	}
}

func TestSetPasswordRevokesSessions(t *testing.T) {
	ctx := context.Background()
	st, svc := setup(t)
	u := create(t, svc, "alice", "user")
	addSession(t, st, u.ID, "t1")
	addSession(t, st, u.ID, "t2")

	n, err := svc.SetPassword(ctx, audit.CLI, users.SetPasswordParams{Username: "alice", Password: "another-long-password"})
	if err != nil || n != 2 {
		t.Fatalf("SetPassword = %d, %v; want 2 revoked", n, err)
	}
	if activeSessions(t, st, u.ID) != 0 {
		t.Fatal("sessions still active")
	}
	row, _ := store.GetUserByUsername(ctx, st.R, "alice")
	if ok, _, _ := password.Verify(row.PasswordHash, "another-long-password"); !ok {
		t.Fatal("new password doesn't verify")
	}

	addSession(t, st, u.ID, "t3")
	if n, err := svc.SetPassword(ctx, audit.CLI, users.SetPasswordParams{
		Username: "alice", Password: "third-long-password", KeepSessions: true,
	}); err != nil || n != 0 || activeSessions(t, st, u.ID) != 1 {
		t.Fatalf("KeepSessions: n=%d err=%v active=%d", n, err, activeSessions(t, st, u.ID))
	}

	if _, err := svc.SetPassword(ctx, audit.CLI, users.SetPasswordParams{Username: "nobody", Password: goodPassword}); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
}

func TestLastAdminRule(t *testing.T) {
	ctx := context.Background()
	st, svc := setup(t)
	a := create(t, svc, "root", "admin")
	addSession(t, st, a.ID, "s")

	if _, err := svc.SetRole(ctx, audit.CLI, "root", "user", false); !errors.Is(err, users.ErrLastAdmin) {
		t.Fatalf("demoting the only admin: %v, want ErrLastAdmin", err)
	}
	if activeSessions(t, st, a.ID) != 1 {
		t.Fatal("refused change still revoked sessions")
	}

	create(t, svc, "second", "admin")
	changed, err := svc.SetRole(ctx, audit.CLI, "root", "user", false)
	if err != nil || !changed {
		t.Fatalf("demote with another admin present: %v %v", changed, err)
	}
	if activeSessions(t, st, a.ID) != 0 {
		t.Fatal("role change didn't revoke sessions")
	}
	if changed, err := svc.SetRole(ctx, audit.CLI, "root", "user", false); err != nil || changed {
		t.Fatalf("no-op role change: %v %v", changed, err)
	}

	if _, err := svc.SetRole(ctx, audit.CLI, "second", "user", true); err != nil {
		t.Fatalf("--force demotion of the last admin: %v", err)
	}
}

func TestBootstrapAdmin(t *testing.T) {
	ctx := context.Background()
	st, svc := setup(t)

	create(t, svc, "taken", "user")
	if res, err := svc.BootstrapAdmin(ctx, "taken", "", goodPassword); err != nil || res != users.BootstrapSkippedUsernameTaken {
		t.Fatalf("taken username: %v %v", res, err)
	}
	if res, err := svc.BootstrapAdmin(ctx, "boss", "boss@example.com", goodPassword); err != nil || res != users.BootstrapCreated {
		t.Fatalf("first bootstrap: %v %v", res, err)
	}
	if res, err := svc.BootstrapAdmin(ctx, "boss2", "", goodPassword); err != nil || res != users.BootstrapSkippedAdminExists {
		t.Fatalf("second bootstrap: %v %v", res, err)
	}
	var pe *password.PolicyError
	st2, svc2 := setup(t)
	_ = st2
	if _, err := svc2.BootstrapAdmin(ctx, "boss", "", "weak"); !errors.As(err, &pe) {
		t.Fatalf("weak bootstrap password: %v, want PolicyError", err)
	}
	if got := auditActions(t, st); got[len(got)-1] != "admin.user_created:system" {
		t.Fatalf("bootstrap audit actor: %v", got)
	}
}

func TestTokens(t *testing.T) {
	ctx := context.Background()
	st, svc := setup(t)
	u, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "bob", Role: "user", Password: goodPassword, Email: "bob@example.com"})
	if err != nil {
		t.Fatal(err)
	}

	token, _, err := svc.IssuePasswordReset(ctx, "BOB@example.com", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	_ = st.R.QueryRow(`SELECT password_reset_token FROM users WHERE id = ?`, u.ID).Scan(&stored)
	if stored == token || len(stored) != 64 {
		t.Fatalf("stored token %q; want the hex SHA-256 only", stored)
	}
	if err := svc.VerifyEmail(ctx, audit.System, token); !errors.Is(err, users.ErrInvalidToken) {
		t.Fatalf("reset token used for verification: %v", err)
	}
	// A newer token replaces the older one.
	token2, _, _ := svc.IssuePasswordReset(ctx, "bob@example.com", time.Hour)
	if err := svc.ResetPassword(ctx, audit.System, token, "another-good-password"); !errors.Is(err, users.ErrInvalidToken) {
		t.Fatalf("superseded token: %v", err)
	}
	if err := svc.ResetPassword(ctx, audit.System, token2, "another-good-password"); err != nil {
		t.Fatal(err)
	}

	expired, _, _ := svc.IssuePasswordReset(ctx, "bob@example.com", -time.Minute)
	if err := svc.ResetPassword(ctx, audit.System, expired, "a-third-good-password"); !errors.Is(err, users.ErrInvalidToken) {
		t.Fatalf("expired token: %v", err)
	}
	if _, _, err := svc.IssuePasswordReset(ctx, "nobody@example.com", time.Hour); !errors.Is(err, users.ErrNotFound) {
		t.Fatalf("unknown address: %v", err)
	}
	if err := svc.ResetPassword(ctx, audit.System, "", "a-third-good-password"); !errors.Is(err, users.ErrInvalidToken) {
		t.Fatalf("empty token: %v", err)
	}
}

func TestAuthenticate(t *testing.T) {
	ctx := context.Background()
	st, svc := setup(t)
	create(t, svc, "alice", "user")
	if _, err := svc.Authenticate(ctx, audit.System, "alice", goodPassword); err != nil {
		t.Fatal(err)
	}
	// Usernames match exactly, as in the Python backend.
	for _, c := range [][2]string{{"alice", "wrong-password-xx"}, {"Alice", goodPassword}, {"ghost", goodPassword}, {"", ""}} {
		if _, err := svc.Authenticate(ctx, audit.System, c[0], c[1]); !errors.Is(err, users.ErrInvalidCredentials) {
			t.Errorf("%q: %v, want ErrInvalidCredentials", c[0], err)
		}
	}
	var n int
	_ = st.R.QueryRow(`SELECT count(*) FROM audit_logs WHERE action = 'user.login_failed'`).Scan(&n)
	if n != 4 {
		t.Fatalf("%d failure rows, want 4", n)
	}
}

func TestRegister(t *testing.T) {
	ctx := context.Background()
	_, svc := setup(t)
	u, first, err := svc.Register(ctx, audit.System, users.RegisterParams{Username: "root", Password: goodPassword})
	if err != nil || !first || u.Role != "admin" || !u.EmailVerified {
		t.Fatalf("first: %+v %v %v", u, first, err)
	}
	if _, _, err := svc.Register(ctx, audit.System, users.RegisterParams{Username: "bob", Password: goodPassword}); !errors.Is(err, users.ErrRegistrationClosed) {
		t.Fatalf("closed: %v", err)
	}
	if _, _, err := svc.Register(ctx, audit.System, users.RegisterParams{Username: "bob", Password: goodPassword, Open: true, EmailEnabled: true}); !errors.Is(err, users.ErrEmailRequired) {
		t.Fatalf("email required: %v", err)
	}
	u, first, err = svc.Register(ctx, audit.System, users.RegisterParams{Username: "bob", Email: "b@x.io", Password: goodPassword, Open: true, EmailEnabled: true})
	if err != nil || first || u.Role != "user" || u.EmailVerified {
		t.Fatalf("open: %+v %v %v", u, first, err)
	}
}

// Any password change cancels a pending reset link, so whoever holds the
// link (someone in the user's mailbox, say) can't undo it.
func TestPasswordChangeCancelsResetLink(t *testing.T) {
	ctx := context.Background()
	_, svc := setup(t)
	u, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "bob", Role: "user", Password: goodPassword, Email: "bob@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, audit.CLI, users.CreateParams{Username: "root", Role: "admin", Password: goodPassword}); err != nil {
		t.Fatal(err)
	}
	current := goodPassword
	for name, change := range map[string]func(pw string) error{
		"own change": func(pw string) error {
			_, err := svc.ChangePassword(ctx, audit.System, u.ID, current, pw, 0)
			return err
		},
		"admin set": func(pw string) error {
			_, err := svc.AdminSetPassword(ctx, audit.System, u.ID, "bob", pw, false)
			return err
		},
		"cli set": func(pw string) error {
			_, err := svc.SetPassword(ctx, audit.CLI, users.SetPasswordParams{Username: "bob", Password: pw})
			return err
		},
	} {
		token, _, err := svc.IssuePasswordReset(ctx, "bob@example.com", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		next := "changed-by-" + strings.ReplaceAll(name, " ", "-") + "-pw"
		if err := change(next); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		current = next
		if err := svc.ResetPassword(ctx, audit.System, token, "attacker-chosen-password"); !errors.Is(err, users.ErrInvalidToken) {
			t.Fatalf("%s: the old reset link still works: %v", name, err)
		}
	}
}
