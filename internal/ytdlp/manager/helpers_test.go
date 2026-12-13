package manager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
)

// admin is the actor of the installs and activations the tests start.
var admin = audit.Actor{Type: audit.ActorUser, Username: "root"}

// waitLimit bounds every wait for background work.
const waitLimit = 20 * time.Second

// fakeClock replaces time.Now and time.After. Each After call is sent to
// waits, so a test sees every sleep the manager starts and decides when it
// ends.
type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	waits chan timer
}

type timer struct {
	d    time.Duration
	fire chan time.Time
}

func newClock(start time.Time) *fakeClock {
	return &fakeClock{now: start, waits: make(chan timer, 64)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.waits <- timer{d: d, fire: ch}
	return ch
}

// next returns the next sleep the manager started.
func (c *fakeClock) next(t *testing.T) timer {
	t.Helper()
	select {
	case w := <-c.waits:
		return w
	case <-time.After(waitLimit):
		t.Fatal("the manager started no timer")
		return timer{}
	}
}

// fire moves the clock to the end of w and ends it.
func (c *fakeClock) fire(w timer) {
	c.Advance(w.d)
	w.fire <- c.Now()
}

// recorder is a Publisher that keeps every event.
type recorder struct {
	mu     sync.Mutex
	events []published
	// hook, when set, runs for each event in the publishing goroutine.
	hook func(name string)
}

type published struct {
	name string
	data any
}

func (r *recorder) PublishAdmins(name string, data any) {
	r.mu.Lock()
	r.events = append(r.events, published{name, data})
	hook := r.hook
	r.mu.Unlock()
	if hook != nil {
		hook(name)
	}
}

func (r *recorder) setHook(fn func(name string)) {
	r.mu.Lock()
	r.hook = fn
	r.mu.Unlock()
}

// all returns the data of every event called name, as JSON objects.
func (r *recorder) all(t *testing.T, name string) []map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []map[string]any
	for _, e := range r.events {
		if e.name != name {
			continue
		}
		b, err := json.Marshal(e.data)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

type env struct {
	t   *testing.T
	ctx context.Context
	st  *store.Store
	gh  *managertest.Server
	m   *Manager
	pub *recorder
	clk *fakeClock
	cfg Config
}

// newEnv returns a manager on a fresh database, talking to a fake GitHub.
// The clock starts at 15:30 local time on 3 December 2026.
func newEnv(t *testing.T, mod func(*Config)) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	gh := managertest.New(t)
	cfg := Config{
		Dir: filepath.Join(dir, "yt-dlp"), ReleasesURL: gh.URL, Asset: managertest.Asset, KeyRing: gh.KeyRing,
		RetryMin: time.Minute, RetryMax: 5 * time.Minute,
	}
	if mod != nil {
		mod(&cfg)
	}
	pub := &recorder{}
	m, err := New(cfg, st, pub, nil)
	if err != nil {
		t.Fatal(err)
	}
	clk := newClock(time.Date(2026, 12, 3, 15, 30, 0, 0, time.Local))
	m.now, m.after = clk.Now, clk.After
	return &env{t: t, ctx: ctx, st: st, gh: gh, m: m, pub: pub, clk: clk, cfg: m.cfg}
}

// add publishes stable releases with working binaries, as the asset the
// manager is set up to use.
func (e *env) add(versions ...string) {
	for _, v := range versions {
		e.gh.Add(ChannelStable, managertest.Release{Version: v, AssetName: e.cfg.Asset})
	}
}

// install installs version and waits for the outcome.
func (e *env) install(version string, activate bool) error {
	e.t.Helper()
	_, done, err := e.m.Install(e.ctx, InstallRequest{Version: version, Activate: activate}, admin)
	if err != nil {
		return err
	}
	return e.wait(done)
}

func (e *env) wait(done <-chan error) error {
	e.t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(waitLimit):
		e.t.Fatal("install did not finish")
		return nil
	}
}

func (e *env) mustInstall(version string, activate bool) {
	e.t.Helper()
	if err := e.install(version, activate); err != nil {
		e.t.Fatalf("install %s: %v", version, err)
	}
}

func (e *env) state() State {
	e.t.Helper()
	s, err := e.m.LoadState(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// editState changes the persisted state directly.
func (e *env) editState(fn func(*State)) {
	e.t.Helper()
	s := e.state()
	fn(&s)
	if err := store.SetSetting(e.ctx, e.st.W, stateKey, s, store.NewTime(e.clk.Now())); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) status(userID int64) Status {
	e.t.Helper()
	st, err := e.m.Status(e.ctx, userID)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// audits returns the details of the audit rows of action, oldest first,
// with the actor type under "actor_type".
func (e *env) audits(action audit.Action) []map[string]any {
	e.t.Helper()
	rows, err := e.st.R.QueryContext(e.ctx,
		`SELECT actor_type, COALESCE(details, '{}') FROM audit_logs WHERE action = ? ORDER BY id`, action)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var actor, details string
		if err := rows.Scan(&actor, &details); err != nil {
			e.t.Fatal(err)
		}
		m := map[string]any{}
		if err := json.Unmarshal([]byte(details), &m); err != nil {
			e.t.Fatal(err)
		}
		m["actor_type"] = actor
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// start runs the background work until the test ends. A reschedule left
// over from setup installs is dropped first, so the first sleep a test sees
// is the one it expects.
func (e *env) start() {
	e.t.Helper()
	select {
	case <-e.m.resched:
	default:
	}
	ctx, cancel := context.WithCancel(e.ctx)
	e.m.Start(ctx)
	e.t.Cleanup(func() {
		cancel()
		wctx, wcancel := context.WithTimeout(context.Background(), waitLimit)
		defer wcancel()
		if err := e.m.Wait(wctx); err != nil {
			e.t.Errorf("Wait: %v", err)
		}
	})
}

// errCode returns the code of an *Error, or "" for any other error.
func errCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// assertRejected checks the outcome of an install that verification must
// stop: the right error code, nothing of version in YTDLP_DIR, version not
// active, and a ytdlp.install_failed audit row with the code.
func (e *env) assertRejected(err error, version, code string) {
	e.t.Helper()
	if got := errCode(err); got != code {
		e.t.Fatalf("install error = %v (code %q), want code %q", err, got, code)
	}
	if e.m.installed(version) {
		e.t.Errorf("%s is installed", version)
	}
	if _, err := os.Stat(filepath.Join(e.cfg.Dir, version)); !errors.Is(err, os.ErrNotExist) {
		e.t.Errorf("%s/%s exists (stat: %v)", e.cfg.Dir, version, err)
	}
	entries, _ := os.ReadDir(e.cfg.Dir)
	for _, d := range entries {
		if strings.HasPrefix(d.Name(), ".install-") {
			e.t.Errorf("leftover %s in YTDLP_DIR", d.Name())
		}
	}
	if s := e.state(); s.Active == version {
		e.t.Errorf("%s is active", version)
	}
	if b, err := e.m.Locate(e.ctx); err == nil && b.Version == version {
		e.t.Errorf("Locate returns %s", version)
	}
	found := false
	for _, a := range e.audits(audit.YtdlpInstallFailed) {
		if a["version"] == version && a["code"] == code {
			found = true
		}
	}
	if !found {
		e.t.Errorf("no %s audit row for %s with code %s; rows: %v", audit.YtdlpInstallFailed, version, code,
			e.audits(audit.YtdlpInstallFailed))
	}
	st := e.status(0)
	if st.Install == nil || st.Install.State != StateFailed || st.Install.Error == nil || st.Install.Error.Code != code {
		e.t.Errorf("status install = %+v, want failed with %s", st.Install, code)
	}
	for _, ev := range e.pub.all(e.t, EventUpdated) {
		if ev["to_version"] == version {
			e.t.Errorf("%s published for %s", EventUpdated, version)
		}
	}
}
