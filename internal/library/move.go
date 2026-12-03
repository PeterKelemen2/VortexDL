package library

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
)

// MoveRequest moves a finished job's files from its staging folder into a
// destination.
type MoveRequest struct {
	Destination string
	JobID       int64
	// Subfolder must already be clean (CleanSubfolder).
	Subfolder string
	// Folder is an extra folder below Subfolder (a playlist's title), as a
	// raw title; it is made safe here. Empty for none.
	Folder string
	// Files are paths relative to the staging folder, slash-separated.
	Files []string
}

// maxSuffix bounds the " (n)" search.
const maxSuffix = 10000

// Move moves the files into Subfolder[/Folder] and returns their paths
// relative to the destination root, in the same order. Existing files are
// never overwritten. If a file can't be moved, the files moved so far go
// back to the staging folder, so the library is left as it was.
func (l *Library) Move(req MoveRequest) ([]string, error) {
	root, _, err := l.open(req.Destination)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	sub, err := CleanSubfolder(req.Subfolder, l.windows)
	if err != nil {
		return nil, err
	}
	target := sub
	if req.Folder != "" {
		target = path.Join(sub, SafeName(req.Folder, l.windows))
	}
	if target != "" {
		if err := root.MkdirAll(target, 0o777); err != nil {
			return nil, fmt.Errorf("%w: create %q: %v", ErrUnavailable, target, err)
		}
		if fi, err := root.Stat(target); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("%w: %q is not a folder inside the destination", ErrUnavailable, target)
		}
	}
	staging := path.Join(StagingDir, strconv.FormatInt(req.JobID, 10))
	type moved struct{ src, dst string }
	var done []moved
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			_ = root.Rename(done[i].dst, done[i].src)
		}
	}
	out := make([]string, 0, len(req.Files))
	for _, f := range req.Files {
		src := path.Join(staging, f)
		dst, err := placeNoReplace(root, src, target, path.Base(f))
		if err != nil {
			rollback()
			return nil, fmt.Errorf("%w: move %q: %v", ErrUnavailable, path.Base(f), err)
		}
		done = append(done, moved{src, dst})
		out = append(out, dst)
	}
	return out, nil
}

// placeNoReplace moves src into dir under name, or "name (n).ext" if taken,
// and returns the new path.
func placeNoReplace(root *os.Root, src, dir, name string) (string, error) {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 0; n < maxSuffix; n++ {
		candidate := name
		if n > 0 {
			candidate = stem + " (" + strconv.Itoa(n) + ")" + ext
		}
		dst := path.Join(dir, candidate)
		err := renameNoReplace(root, src, dst)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return dst, err
	}
	return "", errors.New("too many files with the same name")
}

// renameNoReplace renames without ever replacing dst. A hard link fails
// atomically if dst exists; filesystems without hard links (some network
// shares) fall back to a check followed by a rename.
func renameNoReplace(root *os.Root, src, dst string) error {
	err := root.Link(src, dst)
	switch {
	case err == nil:
		return root.Remove(src)
	case errors.Is(err, fs.ErrExist):
		return err
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP),
		errors.Is(err, syscall.EXDEV), errors.Is(err, syscall.EMLINK), errors.Is(err, syscall.ENOSYS):
		if _, err := root.Lstat(dst); err == nil {
			return fs.ErrExist
		}
		return root.Rename(src, dst)
	}
	return err
}
