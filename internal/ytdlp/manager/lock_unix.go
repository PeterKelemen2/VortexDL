//go:build unix

package manager

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// errLocked means another process (or another install in this one) holds
// the lock.
var errLocked = errors.New("YTDLP_DIR is locked by another install")

// lockDir takes an exclusive, non-blocking flock on YTDLP_DIR/.lock. flock
// locks belong to the open file, so two lockDir calls conflict even inside
// one process. The returned function releases the lock.
func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLocked
		}
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
