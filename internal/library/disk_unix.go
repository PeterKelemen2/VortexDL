//go:build unix

package library

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

func diskSpace(dir string) (free, total uint64, ok bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0, false
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), true
}

func isNotDir(err error) bool { return errors.Is(err, syscall.ENOTDIR) }
