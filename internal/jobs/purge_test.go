package jobs

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

func processGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("process %d still running", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func jobStatus(t *testing.T, st *store.Store, id int64) string {
	t.Helper()
	j, err := store.GetJob(context.Background(), st.R, id)
	if err != nil {
		t.Fatal(err)
	}
	return j.Status
}

func TestStopUserJobsAndRemoveFiles(t *testing.T) {
	e := newEnv(t, func(c *config.Downloads) { c.Workers = 1 })
	e.start()
	ctx := context.Background()

	finished := e.wait(e.create("https://media.example/ok", ytdlp.Options{}).ID, terminal)
	if finished.Status != "finished" {
		t.Fatalf("first job: %+v", finished)
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	running := e.create("https://media.example/slow?pid="+pidFile, ytdlp.Options{})
	pid := readPID(t, pidFile)
	queued := e.create("https://media.example/ok", ytdlp.Options{}) // waits for the only worker

	// Another user's queued job is left alone.
	bob := e.addUser("bob")
	other, err := e.svc.Create(ctx, Requester{UserID: bob}, CreateRequest{URL: "https://media.example/ok"})
	if err != nil {
		t.Fatal(err)
	}

	if err := e.svc.StopUserJobs(ctx, e.userID); err != nil {
		t.Fatal(err)
	}
	if e.svc.isActive(running.ID) {
		t.Fatal("worker still runs the job after StopUserJobs")
	}
	processGone(t, pid)
	if s := jobStatus(t, e.st, running.ID); s != "canceled" {
		t.Fatalf("running job: %s", s)
	}
	if s := jobStatus(t, e.st, queued.ID); s != "canceled" {
		t.Fatalf("queued job: %s", s)
	}
	if s := jobStatus(t, e.st, finished.ID); s != "finished" {
		t.Fatalf("finished job: %s", s)
	}
	if _, err := os.Stat(e.svc.stagingDir(running.ID)); !os.IsNotExist(err) {
		t.Fatal("staging folder left behind")
	}
	deadline := time.Now().Add(15 * time.Second)
	for jobStatus(t, e.st, other.ID) != "finished" {
		if time.Now().After(deadline) {
			t.Fatalf("other user's job: %s", jobStatus(t, e.st, other.ID))
		}
		time.Sleep(10 * time.Millisecond)
	}

	userDir := filepath.Join(e.cfg.DeviceDir, strconv.FormatInt(e.userID, 10))
	if _, err := os.Stat(userDir); err != nil {
		t.Fatalf("device folder before: %v", err)
	}
	if err := e.svc.RemoveUserFiles(e.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(userDir); !os.IsNotExist(err) {
		t.Fatal("device folder left behind")
	}
	if _, err := os.Stat(filepath.Join(e.cfg.DeviceDir, strconv.FormatInt(bob, 10))); err != nil {
		t.Fatalf("other user's folder: %v", err)
	}
	if err := e.svc.RemoveUserFiles(0); err == nil {
		t.Fatal("RemoveUserFiles(0) would remove nothing sensible; want an error")
	}
}

// TestJobFinishingAfterUserRowsDeleted: a job claimed after StopUserJobs
// keeps running until it ends, but once the user's rows are gone it can't
// record anything, and it removes the device files it produced.
func TestJobFinishingAfterUserRowsDeleted(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	ctx := context.Background()
	release := filepath.Join(t.TempDir(), "release")
	v := e.create("https://media.example/wait?file="+release, ytdlp.Options{})
	e.wait(v.ID, func(v View) bool { return v.Status == "running" })

	if err := e.st.WriteTx(ctx, func(tx *sql.Tx) error { return store.DeleteUserData(ctx, tx, e.userID) }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.waitIdle(v.ID)
	if _, err := store.GetJob(ctx, e.st.R, v.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("job row came back: %v", err)
	}
	var n int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM job_files WHERE job_id = ?`, v.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("job_files: %d %v", n, err)
	}
	if _, err := os.Stat(e.svc.deviceJobDir(e.userID, v.ID)); !os.IsNotExist(err) {
		t.Fatal("device files of a deleted user's job left behind")
	}
	if _, err := os.Stat(e.svc.stagingDir(v.ID)); !os.IsNotExist(err) {
		t.Fatal("staging folder left behind")
	}
}

func TestStopUserJobsWaitIsBounded(t *testing.T) {
	e := newEnv(t, nil)
	old := purgeWait
	purgeWait = 50 * time.Millisecond
	t.Cleanup(func() { purgeWait = old })

	// A worker that doesn't react to the cancel (as during a move into a
	// host destination).
	stuck := &activeJob{job: store.Job{ID: 999, UserID: e.userID}, cancel: func(error) {}}
	e.svc.mu.Lock()
	e.svc.active[999] = stuck
	e.svc.mu.Unlock()

	start := time.Now()
	if err := e.svc.StopUserJobs(context.Background(), e.userID); !errors.Is(err, ErrJobsStillRunning) {
		t.Fatalf("StopUserJobs: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("waited %v", d)
	}
	// Other users' jobs don't hold it up.
	if err := e.svc.StopUserJobs(context.Background(), e.addUser("bob")); err != nil {
		t.Fatalf("other user: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	purgeWait = time.Hour
	if err := e.svc.StopUserJobs(ctx, e.userID); err == nil {
		t.Fatal("a canceled context didn't end the wait")
	}
}
