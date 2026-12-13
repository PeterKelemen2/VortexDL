package manager

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// maxUnpacked caps what unpacking a release archive may write. yt-dlp's
// one-folder build is about 100 MB unpacked.
const maxUnpacked = 1 << 30

// maxEntries caps the number of files and folders in a release archive.
// yt-dlp's one-folder build has fewer than 200.
const maxEntries = 10000

// errBadArchive marks an archive that unpack refuses.
var errBadArchive = errors.New("bad archive")

// isArchive reports whether the asset is yt-dlp's one-folder build: a zip
// with the program and its _internal folder.
func isArchive(asset string) bool { return strings.HasSuffix(asset, ".zip") }

// unpack extracts the zip file src into the folder dst. Only regular files
// and folders are accepted, and every path must stay inside dst (os.Root
// enforces that as well). Files keep only their execute bit from the
// archive. The archive has been checked against the signed checksum before
// this runs; the limits are a second line of defence.
func unpack(src, dst string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("%w: %v", errBadArchive, err)
	}
	defer zr.Close()
	if len(zr.File) > maxEntries {
		return fmt.Errorf("%w: more than %d entries", errBadArchive, maxEntries)
	}
	root, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer root.Close()

	budget := int64(maxUnpacked)
	for _, f := range zr.File {
		name := f.Name
		clean := path.Clean(name)
		if name == "" || strings.Contains(name, `\`) || path.IsAbs(name) || clean == "." ||
			clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("%w: entry %q", errBadArchive, name)
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := root.MkdirAll(clean, 0o755); err != nil {
				return err
			}
			continue
		case !mode.IsRegular():
			return fmt.Errorf("%w: %q is not a regular file", errBadArchive, name)
		}
		if dir := path.Dir(clean); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		perm := os.FileMode(0o644)
		if mode&0o100 != 0 {
			perm = 0o755
		}
		n, err := writeEntry(root, clean, perm, f, budget)
		if err != nil {
			return err
		}
		budget -= n
	}
	return nil
}

// writeEntry writes one file and returns its size. More than budget bytes
// is an error, whatever the archive's header claims.
func writeEntry(root *os.Root, name string, perm os.FileMode, f *zip.File, budget int64) (int64, error) {
	r, err := f.Open()
	if err != nil {
		return 0, fmt.Errorf("%w: %q: %v", errBadArchive, f.Name, err)
	}
	defer r.Close()
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if errors.Is(err, fs.ErrExist) {
		return 0, fmt.Errorf("%w: %q is in it twice", errBadArchive, f.Name)
	}
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(r, budget+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil && !errors.Is(err, zip.ErrChecksum) && !errors.Is(err, zip.ErrFormat):
		return 0, err
	case err != nil:
		return 0, fmt.Errorf("%w: %q: %v", errBadArchive, f.Name, err)
	case n > budget:
		return 0, fmt.Errorf("%w: more than %d bytes unpacked", errBadArchive, int64(maxUnpacked))
	}
	return n, nil
}
