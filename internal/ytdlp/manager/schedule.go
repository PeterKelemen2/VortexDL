package manager

import (
	"context"
	"errors"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
)

// startupCheckAge: at startup, a check runs if the last one is older.
const startupCheckAge = 24 * time.Hour

// checkRetry is how soon a failed scheduled check is tried again.
const checkRetry = time.Hour

// checkTimeout bounds one scheduled check.
const checkTimeout = time.Minute

// Start runs the background work until ctx ends: the first-run install
// (retried with back-off) and the update checks. Installs started later
// also stop when ctx ends. Wait blocks until all of it has finished.
func (m *Manager) Start(ctx context.Context) {
	if !m.Managed() {
		return
	}
	m.mu.Lock()
	m.bg = ctx
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if !m.firstRunInstall(ctx) {
			return
		}
		m.schedule(ctx)
	}()
}

// Wait blocks until the scheduler and any install have stopped, or ctx ends.
func (m *Manager) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// reschedule wakes the scheduler, so it re-reads the settings.
func (m *Manager) reschedule() {
	select {
	case m.resched <- struct{}{}:
	default:
	}
}

// sleep waits for d, a reschedule or the end of ctx. It reports false when
// ctx ended.
func (m *Manager) sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-m.after(d):
	case <-m.resched:
	}
	return true
}

// firstRunInstall installs the latest version while none is active,
// retrying with back-off (RetryMin doubling up to RetryMax). It returns
// false when ctx ended first.
func (m *Manager) firstRunInstall(ctx context.Context) bool {
	backoff := m.cfg.RetryMin
	for !m.Ready(ctx) {
		if ctx.Err() != nil {
			return false
		}
		if m.assetName() == "" {
			e := noAssetError(m.cfg.Arch)
			m.setFirstRun(e)
			m.log.Error("yt-dlp can't be installed automatically", "err", e.Message)
			if !m.sleep(ctx, 24*365*time.Hour) {
				return false
			}
			continue
		}
		m.log.Info("no yt-dlp version installed: installing the latest release")
		_, done, err := m.Install(ctx, InstallRequest{Version: "latest", Activate: true}, audit.Scheduler)
		if err == nil {
			select {
			case err = <-done:
			case <-ctx.Done():
				return false
			}
		}
		switch {
		case err == nil && m.Ready(ctx):
			m.setFirstRun(nil)
			return true
		case errors.Is(err, ErrInstallInProgress):
			// An admin started one; wait for it.
			if !m.sleep(ctx, m.cfg.RetryMin) {
				return false
			}
			continue
		case err == nil:
			err = errors.New("the installed version is not active")
		}
		var e *Error
		if !errors.As(err, &e) {
			e = &Error{Code: "install_failed", Message: err.Error()}
		}
		m.setFirstRun(e)
		m.log.Warn("yt-dlp first-run install failed; retrying", "in", backoff.String(), "code", e.Code, "err", e.Message)
		if !m.sleep(ctx, backoff) {
			return false
		}
		backoff = min(backoff*2, m.cfg.RetryMax)
	}
	m.setFirstRun(nil)
	return true
}

func (m *Manager) setFirstRun(e *Error) {
	m.mu.Lock()
	m.firstRun = e
	m.mu.Unlock()
}

func (m *Manager) setNextCheck(t time.Time) {
	m.mu.Lock()
	m.nextCheck = t
	m.mu.Unlock()
}

// schedule runs the update checks: one at startup when the last check is
// more than a day old (or the channel changed), then every night at
// CheckTime plus the random delay. Mode off stops the checks.
func (m *Manager) schedule(ctx context.Context) {
	// planned is tonight's check time. It survives reschedules, so a
	// settings change between CheckTime and the random delay doesn't move
	// the check to the next night.
	var retryAt, planned time.Time
	for {
		s, err := m.loadState(ctx, m.st.R)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			m.log.Warn("yt-dlp scheduler: read state", "err", err)
			if !m.sleep(ctx, time.Minute) {
				return
			}
			continue
		}
		if s.AutoUpdate == ModeOff {
			planned = time.Time{}
			m.setNextCheck(time.Time{})
			if !m.sleep(ctx, 24*365*time.Hour) {
				return
			}
			continue
		}
		now := m.now()
		due := s.LastCheckedAt == nil || now.Sub(*s.LastCheckedAt) > startupCheckAge
		if due && (retryAt.IsZero() || !now.Before(retryAt)) {
			retryAt = time.Time{}
			if !m.runCheck(ctx) {
				retryAt = now.Add(checkRetry)
			}
			continue
		}
		if planned.IsZero() {
			planned = m.nextCheckAfter(now)
		}
		next := planned
		if !retryAt.IsZero() && retryAt.Before(next) {
			next = retryAt
		}
		m.setNextCheck(next)
		select {
		case <-ctx.Done():
			return
		case <-m.resched:
			retryAt = time.Time{} // settings changed: a due check runs now
			continue
		case <-m.after(next.Sub(now)):
		}
		if !next.Before(planned) {
			planned = time.Time{}
		}
		retryAt = time.Time{}
		if !m.runCheck(ctx) {
			retryAt = m.now().Add(checkRetry)
		}
	}
}

// runCheck runs one scheduled check and the cleanup of old versions. It
// reports whether the check succeeded.
func (m *Manager) runCheck(ctx context.Context) bool {
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	_, err := m.Check(cctx, audit.Scheduler)
	m.cleanup(ctx)
	return err == nil
}
