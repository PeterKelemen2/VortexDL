package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/store/storetest"
)

type harness struct {
	t      *testing.T
	dbPath string
	// prompts answers ReadSecret calls in order. A nil slice means stdin is
	// not a terminal.
	prompts []string
	// env holds environment variables besides DATABASE_PATH.
	env map[string]string
}

type result struct {
	code           int
	stdout, stderr string
}

func (h *harness) run(stdin string, args ...string) result {
	h.t.Helper()
	var out, errb bytes.Buffer
	prompts := h.prompts
	env := Env{
		Stdin:           strings.NewReader(stdin),
		Stdout:          &out,
		Stderr:          &errb,
		Getenv:          h.getenv,
		StdinIsTerminal: func() bool { return prompts != nil },
		ReadSecret: func(string) (string, error) {
			if len(prompts) == 0 {
				return "", io.EOF
			}
			p := prompts[0]
			prompts = prompts[1:]
			return p, nil
		},
	}
	code := Run(context.Background(), args, env)
	return result{code, out.String(), errb.String()}
}

func (h *harness) getenv(k string) string {
	if k == "DATABASE_PATH" {
		return h.dbPath
	}
	return h.env[k]
}

func (h *harness) mustRun(stdin string, args ...string) result {
	h.t.Helper()
	r := h.run(stdin, args...)
	if r.code != ExitOK {
		h.t.Fatalf("vortexdl %s: exit %d\nstderr: %s", strings.Join(args, " "), r.code, r.stderr)
	}
	return r
}

func (h *harness) verify(username, pw string) (ok, legacy bool) {
	h.t.Helper()
	st, err := store.Open(context.Background(), h.dbPath)
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close()
	u, err := store.GetUserByUsername(context.Background(), st.R, username)
	if err != nil {
		h.t.Fatal(err)
	}
	ok, _, err = password.Verify(u.PasswordHash, pw)
	if err != nil {
		h.t.Fatal(err)
	}
	return ok, strings.HasPrefix(u.PasswordHash, "$2")
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, dbPath: filepath.Join(t.TempDir(), "app.db")}
	h.mustRun("", "migrate")
	return h
}

func TestUsageErrors(t *testing.T) {
	h := &harness{t: t, dbPath: filepath.Join(t.TempDir(), "x.db")}
	for _, args := range [][]string{
		{},
		{"frobnicate"},
		{"user"},
		{"user", "explode"},
		{"user", "create"}, // no --username
		{"user", "create", "--username", "bob", "hunter2hunter2"}, // password as argument
		{"user", "create", "--username", "bob", "--generate", "--password-stdin"},
		{"user", "set-role", "--username", "bob"}, // no --role
	} {
		if r := h.run("", args...); r.code != ExitUsage {
			t.Errorf("vortexdl %v: exit %d, want %d (stderr %q)", args, r.code, ExitUsage, r.stderr)
		}
	}
	if r := h.run("", "user", "create", "-h"); r.code != ExitOK {
		t.Errorf("-h: exit %d", r.code)
	}
}

func TestUnmigratedDatabaseIsNotTouched(t *testing.T) {
	h := &harness{t: t, dbPath: filepath.Join(t.TempDir(), "x.db")}
	r := h.run("long-enough-password", "user", "create", "--username", "bob", "--password-stdin")
	if r.code != ExitError || !strings.Contains(r.stderr, "vortexdl migrate") {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestCreateWithStdinAndList(t *testing.T) {
	h := newHarness(t)
	// There is no --email any more: VortexDL sends no email.
	if r := h.run("first-admin-password\n", "user", "create", "--username", "root", "--email", "root@example.com", "--role", "admin", "--password-stdin"); r.code != ExitUsage {
		t.Fatalf("--email: exit %d, want %d (stderr %q)", r.code, ExitUsage, r.stderr)
	}
	h.mustRun("first-admin-password\n", "user", "create", "--username", "root", "--role", "admin", "--password-stdin")
	if ok, _ := h.verify("root", "first-admin-password"); !ok {
		t.Fatal("trailing newline was not stripped, or the password wasn't stored")
	}

	if r := h.run("another-password-1", "user", "create", "--username", "root", "--password-stdin"); r.code != ExitError {
		t.Fatalf("duplicate create: exit %d", r.code)
	}
	r := h.mustRun("", "user", "create", "--username", "root", "--if-not-exists")
	if !strings.Contains(r.stderr, "already exists") {
		t.Fatalf("--if-not-exists: %q", r.stderr)
	}

	r = h.mustRun("", "user", "list", "--json")
	var list []userJSON
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Username != "root" || list[0].Role != "admin" {
		t.Fatalf("list: %+v", list)
	}
	if r := h.mustRun("", "user", "list"); !strings.Contains(r.stdout, "root") || !strings.Contains(r.stdout, "USERNAME") || strings.Contains(r.stdout, "EMAIL") {
		t.Fatalf("table: %q", r.stdout)
	}
}

func TestGenerateAndPolicy(t *testing.T) {
	h := newHarness(t)
	r := h.mustRun("", "user", "create", "--username", "alice", "--generate")
	pw := strings.TrimSpace(r.stdout)
	if len(pw) != password.GeneratedLength {
		t.Fatalf("stdout should be just the generated password, got %q", r.stdout)
	}
	if ok, _ := h.verify("alice", pw); !ok {
		t.Fatal("generated password doesn't verify")
	}

	if r := h.run("short", "user", "set-password", "--username", "alice", "--password-stdin"); r.code != ExitPolicy {
		t.Fatalf("weak password: exit %d, want %d", r.code, ExitPolicy)
	}
	h.mustRun("short", "user", "set-password", "--username", "alice", "--password-stdin", "--force")
	if ok, _ := h.verify("alice", "short"); !ok {
		t.Fatal("--force didn't set the password")
	}
	if r := h.run("long-enough-password", "user", "set-password", "--username", "ghost", "--password-stdin"); r.code != ExitNotFound {
		t.Fatalf("unknown user: exit %d, want %d", r.code, ExitNotFound)
	}
}

func TestInteractivePrompt(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", "user", "create", "--username", "alice", "--generate")

	h.prompts = []string{"typed-at-the-prompt", "typed-at-the-prompt"}
	h.mustRun("", "user", "set-password", "--username", "alice")
	if ok, _ := h.verify("alice", "typed-at-the-prompt"); !ok {
		t.Fatal("prompted password not stored")
	}

	h.prompts = []string{"typed-at-the-prompt", "different-at-prompt"}
	if r := h.run("", "user", "set-password", "--username", "alice"); r.code != ExitError || !strings.Contains(r.stderr, "do not match") {
		t.Fatalf("mismatch: %d %q", r.code, r.stderr)
	}

	h.prompts = []string{"short"} // rejected before the second prompt
	if r := h.run("", "user", "set-password", "--username", "alice"); r.code != ExitPolicy {
		t.Fatalf("weak prompted password: exit %d", r.code)
	}

	h.prompts = nil // not a terminal
	if r := h.run("", "user", "set-password", "--username", "alice"); r.code != ExitUsage || !strings.Contains(r.stderr, "--password-stdin") {
		t.Fatalf("no terminal: %d %q", r.code, r.stderr)
	}
}

func TestSetRoleLastAdmin(t *testing.T) {
	h := newHarness(t)
	h.mustRun("", "user", "create", "--username", "root", "--role", "admin", "--generate")
	h.mustRun("", "user", "create", "--username", "bob", "--generate")

	if r := h.run("", "user", "set-role", "--username", "root", "--role", "user"); r.code != ExitRefused || !strings.Contains(r.stderr, "--force") {
		t.Fatalf("last admin: %d %q", r.code, r.stderr)
	}
	h.mustRun("", "user", "set-role", "--username", "bob", "--role", "admin")
	h.mustRun("", "user", "set-role", "--username", "root", "--role", "user")
	if r := h.run("", "user", "set-role", "--username", "bob", "--role", "superuser"); r.code != ExitError {
		t.Fatalf("bad role: exit %d", r.code)
	}
	h.mustRun("", "user", "revoke-sessions", "--username", "bob")
}

// TestLegacyDatabaseSeedAndReset is the phase 1 exit criterion: on a database
// from the Python backend, the CLI migrates it, reads the legacy accounts,
// resets a legacy password and seeds a new admin.
func TestLegacyDatabaseSeedAndReset(t *testing.T) {
	h := &harness{t: t, dbPath: storetest.NewLegacyDB(t, store.LegacyAlembicHead)}

	if r := h.run("", "user", "list"); r.code != ExitError {
		t.Fatalf("list before migrate: exit %d", r.code)
	}
	h.mustRun("", "migrate")

	if ok, legacy := h.verify(storetest.LegacyUser, storetest.LegacyUserPassword); !ok || !legacy {
		t.Fatal("legacy bcrypt password doesn't verify after migration")
	}

	h.mustRun("bob-new-password-2026", "user", "set-password", "--username", storetest.LegacyUser, "--password-stdin")
	if ok, legacy := h.verify(storetest.LegacyUser, "bob-new-password-2026"); !ok || legacy {
		t.Fatalf("reset password: ok=%v legacy=%v, want an argon2id hash", ok, legacy)
	}

	h.mustRun("", "user", "create", "--username", "newadmin", "--role", "admin", "--generate")
	r := h.mustRun("", "user", "list", "--json")
	var list []userJSON
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("users after seeding: %+v", list)
	}

	r = h.mustRun("", "migrate", "--status")
	if strings.Contains(r.stdout, "pending") || !strings.Contains(r.stdout, "00002_go_foundation    applied") {
		t.Fatalf("migrate --status:\n%s", r.stdout)
	}
}

func TestOutdatedLegacyDatabase(t *testing.T) {
	h := &harness{t: t, dbPath: storetest.NewLegacyDB(t, "0012_add_user_remote_machines")}
	r := h.run("", "migrate")
	if r.code != ExitError || !strings.Contains(r.stderr, "0012") {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestHealthURL(t *testing.T) {
	cases := map[string]string{
		":8080":         "http://127.0.0.1:8080/health",
		"0.0.0.0:9000":  "http://127.0.0.1:9000/health",
		"[::]:8080":     "http://127.0.0.1:8080/health",
		"10.0.0.5:8080": "http://10.0.0.5:8080/health",
		"[::1]:8080":    "http://[::1]:8080/health",
	}
	for in, want := range cases {
		if got, err := healthURL(in); err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// TestDatabaseBusy holds the write lock from another connection, as a running
// server in the middle of a long write would, and checks the busy exit code.
// It waits out the full busy timeout, so it takes about 5 s.
func TestDatabaseBusy(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the busy timeout")
	}
	h := newHarness(t)
	h.mustRun("", "user", "create", "--username", "alice", "--generate")

	st, err := store.Open(context.Background(), h.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tx, err := st.W.Begin() // BEGIN IMMEDIATE: takes the write lock
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	r := h.run("long-enough-password", "user", "set-password", "--username", "alice", "--password-stdin")
	if r.code != ExitBusy || !strings.Contains(r.stderr, "locked by another process") {
		t.Fatalf("exit %d, stderr %q; want %d", r.code, r.stderr, ExitBusy)
	}
	if code := report(errors.New("plain"), Env{Stderr: io.Discard}); code != ExitError {
		t.Fatalf("plain error mapped to %d", code)
	}
}
