package jobs

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// janitorInterval is how often expired device files are deleted.
const janitorInterval = time.Hour

func (s *Service) janitorLoop(ctx context.Context) {
	s.Janitor(ctx)
	t := time.NewTicker(janitorInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Janitor(ctx)
		}
	}
}

// Janitor deletes expired device files and folders no job owns any more
// (deleted jobs and users, crashed runs). Host destinations are never
// touched.
func (s *Service) Janitor(ctx context.Context) {
	now := store.NewTime(s.now())
	expired, err := store.ExpiredDeviceJobs(ctx, s.st.R, now)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("janitor: list expired files", "err", err)
		}
		return
	}
	for _, e := range expired {
		s.removeDeviceFiles(e.UserID, e.ID)
		if err := store.MarkJobFilesDeleted(ctx, s.st.W, e.ID, now); err != nil {
			s.log.Warn("janitor: mark files deleted", "job_id", e.ID, "err", err)
			continue
		}
		s.publish(e.ID)
	}
	if len(expired) > 0 {
		s.log.Info("expired device downloads deleted", "jobs", len(expired))
	}
	s.removeOrphans(ctx)
	s.cleanStaging()
}

// removeOrphans deletes <user>/<job> folders whose job no longer keeps files.
// Only folders with numeric names are considered, so anything else placed in
// DEVICE_DOWNLOAD_DIR is left alone.
//
// Running jobs are excluded before the database is read: a job that was not
// running then has either committed its files already (so the read sees
// them) or never ran in this process.
func (s *Service) removeOrphans(ctx context.Context) {
	type candidate struct {
		uid, id int64
		path    string
	}
	var candidates []candidate
	users, err := os.ReadDir(s.cfg.DeviceDir)
	if err != nil {
		return
	}
	for _, u := range users {
		uid, err := strconv.ParseInt(u.Name(), 10, 64)
		if err != nil || !u.IsDir() {
			continue
		}
		userDir := filepath.Join(s.cfg.DeviceDir, u.Name())
		jobs, err := os.ReadDir(userDir)
		if err != nil {
			continue
		}
		for _, jd := range jobs {
			id, err := strconv.ParseInt(jd.Name(), 10, 64)
			if err != nil || !jd.IsDir() || s.isActive(id) {
				continue
			}
			candidates = append(candidates, candidate{uid, id, filepath.Join(userDir, jd.Name())})
		}
	}
	if len(candidates) == 0 {
		return
	}
	kept, err := store.KeptDeviceJobs(ctx, s.st.R)
	if err != nil {
		return
	}
	for _, c := range candidates {
		if kept[c.uid][c.id] {
			continue
		}
		if err := os.RemoveAll(c.path); err == nil {
			s.log.Info("janitor: removed device files without a job", "user_id", c.uid, "job_id", c.id)
		}
		_ = os.Remove(filepath.Dir(c.path)) // the user's folder, if now empty
	}
}
