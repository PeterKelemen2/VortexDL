package reaper

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// scanInterval is a fallback in case a SIGCHLD is coalesced or missed.
const scanInterval = 30 * time.Second

// Enable makes this process a child subreaper and reaps adopted orphans
// until ctx ends. It reports whether reaping is active.
func Enable(ctx context.Context, log *slog.Logger) bool {
	pid1 := os.Getpid() == 1
	if !pid1 {
		if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
			log.Warn("could not become a child subreaper; run the container with init: true", "err", err)
			return false
		}
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGCHLD)
	go func() {
		defer signal.Stop(sigs)
		t := time.NewTicker(scanInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-sigs:
			case <-t.C:
			}
			if n := reap(); n > 0 {
				log.Debug("reaped orphaned processes", "count", n)
			}
		}
	}()
	return true
}

// reap waits for every zombie child that os/exec didn't start.
func reap() int {
	mu.Lock()
	defer mu.Unlock()
	self := os.Getpid()
	n := 0
	for _, pid := range zombieChildren(self) {
		if own[pid] {
			continue
		}
		var ws syscall.WaitStatus
		if got, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); err == nil && got == pid {
			n++
		}
	}
	return n
}

// zombieChildren lists the PIDs in /proc whose parent is ppid and whose
// state is Z.
func zombieChildren(ppid int) []int {
	matches, _ := filepath.Glob("/proc/[0-9]*/stat")
	var out []int
	for _, path := range matches {
		b, err := os.ReadFile(path)
		if err != nil {
			continue // the process is gone
		}
		pid, state, parent, ok := parseStat(b)
		if ok && parent == ppid && state == 'Z' {
			out = append(out, pid)
		}
	}
	return out
}

// parseStat reads pid, state and ppid from /proc/<pid>/stat. The command
// name is in parentheses and may contain spaces or parentheses itself, so
// the fields after it are found from the last ')'.
func parseStat(b []byte) (pid int, state byte, ppid int, ok bool) {
	open := bytes.IndexByte(b, '(')
	end := bytes.LastIndexByte(b, ')')
	if open < 1 || end < open || end+4 > len(b) {
		return 0, 0, 0, false
	}
	pid, err := strconv.Atoi(string(bytes.TrimSpace(b[:open])))
	if err != nil {
		return 0, 0, 0, false
	}
	fields := bytes.Fields(b[end+1:])
	if len(fields) < 2 || len(fields[0]) != 1 {
		return 0, 0, 0, false
	}
	ppid, err = strconv.Atoi(string(fields[1]))
	if err != nil {
		return 0, 0, 0, false
	}
	return pid, fields[0][0], ppid, true
}
