package reaper

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseStat(t *testing.T) {
	for _, tc := range []struct {
		in        string
		pid, ppid int
		state     byte
		ok        bool
	}{
		{"123 (sh) S 1 123 123 0", 123, 1, 'S', true},
		{"77 (we ird) (x)) Z 42 0 0", 77, 42, 'Z', true},
		{"5 (ffmpeg) R", 0, 0, 0, false},
		{"garbage", 0, 0, 0, false},
		{"", 0, 0, 0, false},
		{"x (a) Z 1", 0, 0, 0, false},
	} {
		pid, state, ppid, ok := parseStat([]byte(tc.in))
		if ok != tc.ok || ok && (pid != tc.pid || state != tc.state || ppid != tc.ppid) {
			t.Errorf("parseStat(%q) = %d %c %d %v", tc.in, pid, state, ppid, ok)
		}
	}
}

func FuzzParseStat(f *testing.F) {
	f.Add([]byte("1 (init) S 0 1 1"))
	f.Add([]byte("2 ()) Z 1"))
	f.Fuzz(func(t *testing.T, b []byte) { parseStat(b) })
}

// TestReapsOrphansButNotOwnChildren runs shells that leave an orphan behind
// (re-parented to this test process, a subreaper), while other goroutines
// run commands through os/exec. The orphans must be reaped, and no os/exec
// Wait may lose its child to the reaper.
func TestReapsOrphansButNotOwnChildren(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !Enable(ctx, slog.New(slog.DiscardHandler)) {
		t.Skip("cannot become a subreaper here")
	}

	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				// The background sleep outlives its shell and is adopted.
				if err := Run(exec.Command("sh", "-c", "sleep 0.05 & exit 0")); err != nil {
					errs <- err
				}
				// Wait only after the child is a zombie, as Run in package
				// ytdlp does after draining the pipes: the reaper must leave
				// it alone.
				cmd := exec.Command("sh", "-c", "exit 3")
				if err := Start(cmd); err != nil {
					errs <- err
					continue
				}
				time.Sleep(30 * time.Millisecond)
				err := cmd.Wait()
				Done(cmd)
				if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("own child lost or failed: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		left := zombiesOf(t, os.Getpid())
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("zombies not reaped: %v", left)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// zombiesOf lists zombie children of ppid, independently of the code under
// test.
func zombiesOf(t *testing.T, ppid int) []string {
	t.Helper()
	paths, _ := filepath.Glob("/proc/[0-9]*/stat")
	var out []string
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		s := string(b)
		f := strings.Fields(s[strings.LastIndex(s, ")")+1:])
		if len(f) > 1 && f[0] == "Z" && f[1] == strconv.Itoa(ppid) {
			out = append(out, p)
		}
	}
	return out
}
