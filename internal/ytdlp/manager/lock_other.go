//go:build !unix

package manager

import (
	"errors"
	"sync"
)

var errLocked = errors.New("YTDLP_DIR is locked by another install")

var lockMu sync.Mutex
var locked = map[string]bool{}

// lockDir is an in-process lock where flock isn't available. The server
// only runs on Linux; this keeps the package building elsewhere.
func lockDir(dir string) (func(), error) {
	lockMu.Lock()
	defer lockMu.Unlock()
	if locked[dir] {
		return nil, errLocked
	}
	locked[dir] = true
	return func() {
		lockMu.Lock()
		delete(locked, dir)
		lockMu.Unlock()
	}, nil
}
