package jobs

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// ErrJobsStillRunning means a user's jobs were canceled but a worker had not
// stopped yet when the wait ended.
var ErrJobsStillRunning = errors.New("jobs are still stopping")

// purgeWait bounds how long StopUserJobs waits for running jobs.
var purgeWait = 15 * time.Second

// StopUserJobs prepares deleting a user: it cancels all of the user's queued
// and running jobs, kills the running downloads, and waits (up to purgeWait,
// or until ctx ends) until no worker runs a job of the user.
//
// A job that is moving files into a host destination can't be canceled; it
// is waited for like the others. If the wait ends first, ErrJobsStillRunning
// is returned. Deleting the user is still safe then: every write a worker
// makes at the end of a job requires the job row (status 'running'), and a
// worker whose row is gone removes the device files it produced.
func (s *Service) StopUserJobs(ctx context.Context, userID int64) error {
	var canceled []int64
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		canceled, err = store.CancelUserJobs(ctx, tx, userID, store.NewTime(s.now()))
		return err
	})
	if err != nil {
		return err
	}
	if len(canceled) > 0 {
		s.log.Info("jobs canceled for user deletion", "user_id", userID, "count", len(canceled))
	}
	s.cancelActiveOf(userID)

	deadline := time.NewTimer(purgeWait)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for s.hasActiveOf(userID) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return ErrJobsStillRunning
		case <-tick.C:
		}
	}
	return nil
}

// cancelActiveOf stops every job of userID that a worker runs. A job that
// is already moving files into a host destination doesn't notice (the move
// doesn't watch the context), so this never leaves half a playlist behind.
func (s *Service) cancelActiveOf(userID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.active {
		if a.job.UserID == userID {
			a.cancel(errUserCanceled)
		}
	}
}

func (s *Service) hasActiveOf(userID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.active {
		if a.job.UserID == userID {
			return true
		}
	}
	return false
}

// RemoveUserFiles deletes a deleted user's device download folder. Call it
// after the user's rows are gone. Any job of the user that a worker
// claimed in the meantime is stopped first; such a worker can't record its
// result any more and removes its own files. Host destinations are never
// touched.
func (s *Service) RemoveUserFiles(userID int64) error {
	if userID <= 0 {
		return errors.New("jobs: bad user id")
	}
	s.cancelActiveOf(userID)
	return os.RemoveAll(filepath.Join(s.cfg.DeviceDir, strconv.FormatInt(userID, 10)))
}
