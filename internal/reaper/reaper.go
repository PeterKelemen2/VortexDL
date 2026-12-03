// Package reaper collects orphaned child processes (plan §7, "Zombie
// processes"). yt-dlp can leave ffmpeg processes behind; once their parent
// is gone they are re-parented to the nearest subreaper, which is this
// server when Enable succeeded (or when it runs as PID 1 without an init).
//
// A plain wait(-1) would also reap the children that os/exec started and is
// about to Wait for, which would then fail with ECHILD. So every exec.Cmd
// the server starts goes through Start, which records its PID under the
// same lock the reaper scans with: a zombie child that isn't recorded can
// only be an adopted orphan.
package reaper

import (
	"os/exec"
	"sync"
)

var (
	mu  sync.Mutex
	own = map[int]bool{}
)

// Start starts cmd and records it as a child that os/exec will wait for.
// Call Done after cmd.Wait returns.
func Start(cmd *exec.Cmd) error {
	mu.Lock()
	defer mu.Unlock()
	if err := cmd.Start(); err != nil {
		return err
	}
	own[cmd.Process.Pid] = true
	return nil
}

// Done forgets cmd once it has been waited for.
func Done(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	mu.Lock()
	delete(own, cmd.Process.Pid)
	mu.Unlock()
}

// Run starts cmd, waits for it and forgets it, like cmd.Run.
func Run(cmd *exec.Cmd) error {
	if err := Start(cmd); err != nil {
		return err
	}
	defer Done(cmd)
	return cmd.Wait()
}
