package ytdlp

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// runTempPrefix names the per-run temporary folders.
const runTempPrefix = "vortexdl-ytdlp-"

// tempRoot is the folder under which each yt-dlp process gets its own
// TMPDIR; nil leaves TMPDIR as the server's.
var tempRoot atomic.Pointer[string]

// SetTempRoot makes every later yt-dlp process use a fresh TMPDIR under
// dir, removed when the process ends. The standalone yt-dlp build unpacks
// itself into TMPDIR at every start and runs code from there, so dir must
// allow running programs; and a killed yt-dlp can't clean up after itself,
// so the folder is removed for it. An empty dir leaves TMPDIR alone again.
func SetTempRoot(dir string) {
	if dir == "" {
		tempRoot.Store(nil)
		return
	}
	tempRoot.Store(&dir)
}

// TempRoot returns the folder set by SetTempRoot, or "".
func TempRoot() string {
	if p := tempRoot.Load(); p != nil {
		return *p
	}
	return ""
}

// CleanTempRoot removes per-run folders that a crash left in dir.
func CleanTempRoot(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), runTempPrefix) {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// runTempDir creates the TMPDIR for one process. Without a temp root it
// returns "" and a no-op.
func runTempDir() (string, func(), error) {
	root := tempRoot.Load()
	if root == nil {
		return "", func() {}, nil
	}
	dir, err := os.MkdirTemp(*root, runTempPrefix)
	if err != nil {
		return "", nil, err
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// withTempDir returns env with TMPDIR set to dir (unchanged when dir is "").
func withTempDir(env []string, dir string) []string {
	if dir == "" {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "TMPDIR=") {
			out = append(out, kv)
		}
	}
	return append(out, "TMPDIR="+dir)
}
