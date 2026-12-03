package manager

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
)

// "latest" is the newest release that has this CPU's asset, as in Check;
// a newer release without it is skipped.
func TestInstallLatestSkipsReleaseWithoutAsset(t *testing.T) {
	e := newEnv(t, nil)
	e.add(current)
	e.gh.Add(ChannelStable, managertest.Release{Version: newer, AssetName: "yt-dlp_other"})

	e.mustInstall("latest", true)
	if s := e.state(); s.Active != current {
		t.Fatalf("active = %q, want %s (the newest release with the asset)", s.Active, current)
	}
}

// An admin switching the channel while a check fetches the old channel's
// list must not end up with the old channel's version as "latest".
func TestCheckRestartsWhenChannelChangesDuringFetch(t *testing.T) {
	const nightly = "2026.11.25.101010"
	var e *env
	var switched atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/yt-dlp/yt-dlp/releases") && switched.CompareAndSwap(false, true) {
			if err := e.m.UpdateSettings(context.Background(), ModeNotify, ChannelNightly, admin); err != nil {
				t.Error(err)
			}
		}
		target, _ := url.Parse(e.gh.URL)
		httputil.NewSingleHostReverseProxy(target).ServeHTTP(w, r)
	}))
	defer proxy.Close()
	e = newEnv(t, func(c *Config) { c.ReleasesURL = proxy.URL })
	e.add(newer)
	e.gh.Add(ChannelNightly, managertest.Release{Version: nightly})

	res, err := e.m.Check(e.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if !switched.Load() {
		t.Fatal("the channel was never switched")
	}
	s := e.state()
	if s.Channel != ChannelNightly || s.Latest != nightly || res.Latest != nightly {
		t.Fatalf("state channel=%s latest=%s, result latest=%s; want nightly %s", s.Channel, s.Latest, res.Latest, nightly)
	}
}

// Activate holds the YTDLP_DIR lock, so a cleanup can't remove the version
// between the installed check and the commit.
func TestActivateWaitsForTheLock(t *testing.T) {
	e := withActive(t, nil)
	e.add(newer)
	e.mustInstall(newer, false)

	unlock, err := lockDir(e.cfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var released atomic.Bool
	go func() {
		time.Sleep(200 * time.Millisecond)
		released.Store(true)
		unlock()
	}()
	if err := e.m.Activate(e.ctx, newer, admin); err != nil {
		t.Fatal(err)
	}
	if !released.Load() {
		t.Fatal("Activate committed while another holder had the lock")
	}
	if s := e.state(); s.Active != newer {
		t.Fatalf("active = %q, want %s", s.Active, newer)
	}
}

func TestActivateWithNothingInstalled(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.m.Activate(e.ctx, current, admin); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Activate = %v, want ErrNotInstalled", err)
	}
}

// A reschedule (a settings change, an activation) keeps tonight's check
// time; recomputing it would draw a new random delay, or skip the night when
// it lands between CheckTime and the delay.
func TestRescheduleKeepsPlannedCheck(t *testing.T) {
	e := withActive(t, func(c *Config) { c.CheckJitter = time.Hour })
	recent := e.clk.Now().Add(-time.Hour).UTC()
	e.editState(func(s *State) { s.LastCheckedAt = &recent })
	e.start()

	w := e.clk.next(t)
	planned := e.clk.Now().Add(w.d)
	e.clk.Advance(w.d / 2)
	e.m.reschedule()
	w2 := e.clk.next(t)
	if got := e.clk.Now().Add(w2.d); !got.Equal(planned) {
		t.Fatalf("after a reschedule the check is at %v, want the planned %v", got, planned)
	}
}
