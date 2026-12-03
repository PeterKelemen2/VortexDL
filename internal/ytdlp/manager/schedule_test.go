package manager

import (
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
)

// midnight is the first nightly check after the test clock's start.
var midnight = time.Date(2026, 12, 4, 0, 0, 0, 0, time.Local)

// Exit criterion: on first run with no network, jobs stay held (Ready is
// false) and the install is retried with back-off until it works.
func TestFirstRunWithoutNetworkRetriesWithBackoff(t *testing.T) {
	e := newEnv(t, nil) // RetryMin 1 min, RetryMax 5 min
	e.add(current)
	e.gh.SetDown(true)
	ready := make(chan struct{}, 4)
	e.m.OnReady(func() { ready <- struct{}{} })
	e.start()

	backoff := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	var w timer
	for i, want := range backoff {
		w = e.clk.next(t)
		if w.d != want {
			t.Fatalf("retry %d waits %v, want %v", i+1, w.d, want)
		}
		if e.m.Ready(e.ctx) {
			t.Fatal("Ready while no version is installed")
		}
		st := e.status(0)
		if st.State != StatusError || st.Error == nil || st.Error.Code != "upstream_unavailable" {
			t.Fatalf("status during retries = %s %+v, want error upstream_unavailable", st.State, st.Error)
		}
		if i < len(backoff)-1 {
			e.clk.fire(w)
		}
	}
	select {
	case <-ready:
		t.Fatal("OnReady ran without an install")
	default:
	}

	e.gh.SetDown(false)
	e.clk.fire(w)
	select {
	case <-ready:
	case <-time.After(waitLimit):
		t.Fatal("OnReady did not run after the network came back")
	}
	if !e.m.Ready(e.ctx) {
		t.Fatal("not Ready after the retry installed a version")
	}
	st := e.status(0)
	if st.State != StatusReady || st.Error != nil || st.ActiveVersion == nil || *st.ActiveVersion != current {
		t.Fatalf("status = %+v", st)
	}
	if a := e.audits(audit.YtdlpActivated); len(a) != 1 || a[0]["actor_type"] != audit.ActorScheduler {
		t.Fatalf("activated audit = %v", a)
	}

	// Then the scheduler checks (never checked before) and waits for midnight.
	w = e.clk.next(t)
	if want := midnight.Sub(e.clk.Now()); w.d != want {
		t.Fatalf("scheduler waits %v, want %v", w.d, want)
	}
	if c := e.audits(audit.YtdlpChecked); len(c) != 1 || c[0]["ok"] != true || c[0]["actor_type"] != audit.ActorScheduler {
		t.Fatalf("checked audit = %v", c)
	}
}

func TestSchedulerChecksAtStartupWhenLastCheckIsOld(t *testing.T) {
	e := withActive(t, nil)
	old := e.clk.Now().Add(-25 * time.Hour).UTC()
	e.editState(func(s *State) { s.LastCheckedAt = &old })
	calls := e.gh.ListCalls()
	e.start()

	w := e.clk.next(t)
	if n := e.gh.ListCalls() - calls; n != 1 {
		t.Fatalf("%d list calls at startup, want 1", n)
	}
	if s := e.state(); s.LastCheckedAt == nil || !s.LastCheckedAt.Equal(e.clk.Now()) {
		t.Fatalf("last checked = %v", s.LastCheckedAt)
	}
	if want := midnight.Sub(e.clk.Now()); w.d != want {
		t.Fatalf("next check in %v, want %v", w.d, want)
	}
	if st := e.status(0); st.NextCheckAt == nil || !st.NextCheckAt.Equal(midnight) {
		t.Fatalf("next_check_at = %v, want %v", st.NextCheckAt, midnight)
	}
}

func TestSchedulerWaitsForCheckTime(t *testing.T) {
	e := withActive(t, func(c *Config) { c.CheckTime = "03:15" })
	recent := e.clk.Now().Add(-time.Hour).UTC()
	e.editState(func(s *State) { s.LastCheckedAt = &recent })
	calls := e.gh.ListCalls()
	e.start()

	target := time.Date(2026, 12, 4, 3, 15, 0, 0, time.Local)
	w := e.clk.next(t)
	if want := target.Sub(e.clk.Now()); w.d != want {
		t.Fatalf("first wait %v, want %v (until 03:15 local)", w.d, want)
	}
	if n := e.gh.ListCalls() - calls; n != 0 {
		t.Fatalf("%d list calls; the last check is recent", n)
	}
	if st := e.status(0); st.NextCheckAt == nil || !st.NextCheckAt.Equal(target) {
		t.Fatalf("next_check_at = %v, want %v", st.NextCheckAt, target)
	}

	e.clk.fire(w)
	w = e.clk.next(t)
	if n := e.gh.ListCalls() - calls; n != 1 {
		t.Fatalf("%d list calls after 03:15, want 1", n)
	}
	if want := target.AddDate(0, 0, 1).Sub(target); w.d != want {
		t.Fatalf("second wait %v, want %v", w.d, want)
	}
	if c := e.audits(audit.YtdlpChecked); len(c) != 1 || c[0]["actor_type"] != audit.ActorScheduler {
		t.Fatalf("checked audit = %v", c)
	}
}

func TestSchedulerOffModeDoesNotCheck(t *testing.T) {
	e := withActive(t, nil)
	if err := e.m.UpdateSettings(e.ctx, ModeOff, ChannelStable, admin); err != nil {
		t.Fatal(err)
	}
	calls := e.gh.ListCalls()
	e.start()

	w := e.clk.next(t)
	if w.d < 24*time.Hour*365 {
		t.Fatalf("mode off sleeps %v", w.d)
	}
	if st := e.status(0); st.NextCheckAt != nil {
		t.Fatalf("next_check_at = %v in mode off", *st.NextCheckAt)
	}
	w.fire <- e.clk.Now() // a year later, without moving the clock
	if w = e.clk.next(t); w.d < 24*time.Hour*365 {
		t.Fatalf("mode off sleeps %v", w.d)
	}
	if n := e.gh.ListCalls() - calls; n != 0 {
		t.Fatalf("%d list calls in mode off", n)
	}

	// Turning checks back on runs the overdue check at once.
	if err := e.m.UpdateSettings(e.ctx, ModeNotify, ChannelStable, admin); err != nil {
		t.Fatal(err)
	}
	w = e.clk.next(t)
	if n := e.gh.ListCalls() - calls; n != 1 {
		t.Fatalf("%d list calls after mode notify, want 1", n)
	}
	if want := midnight.Sub(e.clk.Now()); w.d != want {
		t.Fatalf("next check in %v, want %v", w.d, want)
	}
	if st := e.status(0); st.NextCheckAt == nil {
		t.Fatal("next_check_at is null in mode notify")
	}
}

func TestSchedulerChecksWhenChannelChanges(t *testing.T) {
	e := withActive(t, nil)
	recent := e.clk.Now().Add(-time.Hour).UTC()
	e.editState(func(s *State) { s.LastCheckedAt = &recent })
	const nightly = "2026.11.25.123456"
	e.gh.Add(ChannelNightly, managertest.Release{Version: nightly})
	e.start()

	if w := e.clk.next(t); w.d != midnight.Sub(e.clk.Now()) {
		t.Fatalf("first wait %v", w.d)
	}
	if err := e.m.UpdateSettings(e.ctx, ModeNotify, ChannelNightly, admin); err != nil {
		t.Fatal(err)
	}
	e.clk.next(t) // the check has run when the scheduler sleeps again
	s := e.state()
	if s.Channel != ChannelNightly || s.Latest != nightly || s.LastCheckedAt == nil {
		t.Fatalf("state = %+v, want the nightly channel checked", s)
	}
	c := e.audits(audit.YtdlpChecked)
	if len(c) != 1 || c[0]["channel"] != ChannelNightly || c[0]["update_available"] != true {
		t.Fatalf("checked audit = %v", c)
	}
}

func TestSchedulerRetriesFailedCheckAfterAnHour(t *testing.T) {
	e := withActive(t, nil)
	e.gh.SetDown(true)
	e.start()

	w := e.clk.next(t)
	if w.d != checkRetry {
		t.Fatalf("after a failed check the scheduler waits %v, want %v", w.d, checkRetry)
	}
	if c := e.audits(audit.YtdlpChecked); len(c) != 1 || c[0]["ok"] != false {
		t.Fatalf("checked audit = %v", c)
	}
	e.gh.SetDown(false)
	e.clk.fire(w)
	if w = e.clk.next(t); w.d != midnight.Sub(e.clk.Now()) {
		t.Fatalf("after the retry the scheduler waits %v", w.d)
	}
	if c := e.audits(audit.YtdlpChecked); len(c) != 2 || c[1]["ok"] != true {
		t.Fatalf("checked audit = %v", c)
	}
}

func TestNextCheckAfter(t *testing.T) {
	m := &Manager{cfg: Config{CheckTime: "00:00"}}
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.Local)
	cases := []struct {
		now, want time.Time
	}{
		{day.Add(15 * time.Hour), day.AddDate(0, 0, 1)},
		{day.AddDate(0, 0, 1).Add(-time.Second), day.AddDate(0, 0, 1)},
		{day, day.AddDate(0, 0, 1)}, // exactly at the check time: the next one
	}
	for _, c := range cases {
		if got := m.nextCheckAfter(c.now); !got.Equal(c.want) {
			t.Errorf("nextCheckAfter(%v) = %v, want %v", c.now, got, c.want)
		}
	}

	m.cfg.CheckTime = "23:30"
	if got, want := m.nextCheckAfter(day.Add(time.Hour)), day.Add(23*time.Hour+30*time.Minute); !got.Equal(want) {
		t.Errorf("23:30: got %v, want %v", got, want)
	}

	m.cfg.CheckTime, m.cfg.CheckJitter = "00:00", 15*time.Minute
	base := day.AddDate(0, 0, 1)
	for range 100 {
		got := m.nextCheckAfter(day.Add(time.Hour))
		if got.Before(base) || !got.Before(base.Add(15*time.Minute)) {
			t.Fatalf("with jitter: %v, want within 15 min after %v", got, base)
		}
	}
}
