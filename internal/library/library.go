// Package library manages the host destination folders (DESTINATIONS) that
// admins download into.
//
// Every read and write goes through an os.Root opened on the destination, so
// no path, including one that crosses a symlink, can reach outside it. Files
// are never overwritten: a name that is taken gets " (1)", " (2)", … added.
// Nothing here ever deletes a file in a destination, except the app's own
// staging folder.
package library

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PeterKelemen2/VortexDL/internal/config"
)

// StagingDir is the folder, inside each destination, where running jobs
// write. Being on the same filesystem makes the final move a rename, so a
// media server never sees a half-written file.
const StagingDir = ".vortexdl-staging"

// Errors.
var (
	ErrNotFound       = errors.New("no such destination")
	ErrFolderNotFound = errors.New("no such folder")
	ErrFolderExists   = errors.New("folder already exists")
	ErrUnavailable    = errors.New("destination unavailable")
)

// PathError is an invalid subfolder.
type PathError struct{ Reason string }

func (e *PathError) Error() string { return e.Reason }

// Library is the set of configured destinations.
type Library struct {
	dests      []config.Destination
	maxEntries int
	windows    bool
}

// New returns a library of dests. browseMax caps browse results; windows
// applies Windows file name rules (FILENAME_MODE=windows).
func New(dests []config.Destination, browseMax int, windows bool) *Library {
	return &Library{dests: dests, maxEntries: max(browseMax, 1), windows: windows}
}

// Check verifies every destination at startup: it must be a folder, the
// staging folder must exist, and writing must work.
func (l *Library) Check() error {
	var errs []error
	for _, d := range l.dests {
		if err := l.prepare(d); err != nil {
			errs = append(errs, fmt.Errorf("destination %q (%s): %w", d.Name, d.Path, err))
		}
	}
	return errors.Join(errs...)
}

func (l *Library) prepare(d config.Destination) error {
	fi, err := os.Stat(d.Path)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("not a folder")
	}
	root, err := os.OpenRoot(d.Path)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir(StagingDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return probe(root)
}

// probe creates and removes a file in the staging folder.
func probe(root *os.Root) error {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := path.Join(StagingDir, ".probe-"+hex.EncodeToString(b))
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("not writable: %w", err)
	}
	f.Close()
	return root.Remove(name)
}

// Names lists the destination names in configuration order.
func (l *Library) Names() []string {
	out := make([]string, len(l.dests))
	for i, d := range l.dests {
		out[i] = d.Name
	}
	return out
}

// Get returns a destination by name (exact match).
func (l *Library) Get(name string) (config.Destination, bool) {
	if l == nil {
		return config.Destination{}, false
	}
	for _, d := range l.dests {
		if d.Name == name {
			return d, true
		}
	}
	return config.Destination{}, false
}

func (l *Library) open(name string) (*os.Root, config.Destination, error) {
	d, ok := l.Get(name)
	if !ok {
		return nil, d, ErrNotFound
	}
	root, err := os.OpenRoot(d.Path)
	if err != nil {
		return nil, d, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return root, d, nil
}

// OpenRoot opens a destination; the caller closes it.
func (l *Library) OpenRoot(name string) (*os.Root, error) {
	root, _, err := l.open(name)
	return root, err
}

// Info describes a destination (the Destination schema).
type Info struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Writable   bool   `json:"writable"`
	FreeBytes  uint64 `json:"free_bytes"`
	TotalBytes uint64 `json:"total_bytes"`
}

// List returns every destination with its current state.
func (l *Library) List() []Info {
	if l == nil {
		return []Info{}
	}
	out := make([]Info, 0, len(l.dests))
	for _, d := range l.dests {
		in := Info{Name: d.Name, Path: d.Path}
		in.Writable = l.Available(d.Name) == nil
		in.FreeBytes, in.TotalBytes, _ = diskSpace(d.Path)
		out = append(out, in)
	}
	return out
}

// Available checks that a destination can be written to now. Mounts can
// disappear while the server runs.
func (l *Library) Available(name string) error {
	root, d, err := l.open(name)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := l.prepare(d); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil
}

// FreeBytes returns the free space of a destination's filesystem.
func (l *Library) FreeBytes(name string) (uint64, bool) {
	d, ok := l.Get(name)
	if !ok {
		return 0, false
	}
	free, _, ok := diskSpace(d.Path)
	return free, ok
}

// StagingPath returns the absolute staging folder of a job in a destination.
// The worker gives it to yt-dlp, which runs outside the os.Root.
func (l *Library) StagingPath(name string, jobID int64) (string, error) {
	d, ok := l.Get(name)
	if !ok {
		return "", ErrNotFound
	}
	return path.Join(d.Path, StagingDir, strconv.FormatInt(jobID, 10)), nil
}

// CleanStaging removes staging entries of jobs for which active is false.
func (l *Library) CleanStaging(active func(int64) bool) {
	if l == nil {
		return
	}
	for _, d := range l.dests {
		root, err := os.OpenRoot(d.Path)
		if err != nil {
			continue
		}
		entries, err := fs.ReadDir(root.FS(), StagingDir)
		for _, e := range entries {
			id, perr := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".jsonl"), 10, 64)
			if err != nil || perr != nil || active(id) {
				continue
			}
			_ = root.RemoveAll(path.Join(StagingDir, e.Name()))
		}
		root.Close()
	}
}

// CleanSubfolder validates a subfolder and returns its normal form: segments
// joined by "/", "" for the root. It rejects absolute paths, "." and ".."
// segments, hidden segments (a leading "."), backslashes, control
// characters, invalid UTF-8, segments over 255 bytes and paths over 1024
// bytes. With windows, characters Windows forbids are rejected too.
// A trailing "/" and repeated "/" are tolerated.
func CleanSubfolder(s string, windows bool) (string, error) {
	switch {
	case len(s) > 1024:
		return "", &PathError{"The path is longer than 1024 bytes."}
	case !utf8.ValidString(s):
		return "", &PathError{"The path isn't valid UTF-8."}
	case strings.HasPrefix(s, "/"):
		return "", &PathError{"The path must be relative to the destination (no leading /)."}
	case strings.ContainsRune(s, '\\'):
		return "", &PathError{`Use "/" between folder names, not "\".`}
	}
	var segs []string
	for _, seg := range strings.Split(s, "/") {
		if seg == "" {
			continue
		}
		if err := checkSegment(seg, windows); err != nil {
			return "", err
		}
		segs = append(segs, seg)
	}
	return strings.Join(segs, "/"), nil
}

const windowsForbidden = `<>:"|?*`

func checkSegment(seg string, windows bool) error {
	switch {
	case seg == "." || seg == "..":
		return &PathError{`"." and ".." aren't allowed in a path.`}
	case strings.HasPrefix(seg, "."):
		return &PathError{"Folder names may not start with a dot."}
	case len(seg) > 255:
		return &PathError{"A folder name is longer than 255 bytes."}
	case strings.IndexFunc(seg, unicode.IsControl) >= 0:
		return &PathError{"The path contains control characters."}
	}
	if windows {
		if strings.ContainsAny(seg, windowsForbidden) {
			return &PathError{`Folder names may not contain any of < > : " | ? * (FILENAME_MODE=windows).`}
		}
		if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") {
			return &PathError{"Folder names may not end with a space or a dot (FILENAME_MODE=windows)."}
		}
	}
	return nil
}

// SafeName turns a title (for example a playlist's) into a folder name: path
// separators and control characters become "_", leading dots and spaces
// and trailing dots and spaces are removed, and it is cut to 200 bytes.
func SafeName(s string, windows bool) string {
	s = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || unicode.IsControl(r) || windows && strings.ContainsRune(windowsForbidden, r) {
			return '_'
		}
		return r
	}, strings.ToValidUTF8(s, "_"))
	s = strings.TrimLeft(s, ". ")
	if len(s) > 200 {
		cut := 200
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	s = strings.TrimRight(s, ". ")
	if s == "" {
		return "Playlist"
	}
	return s
}

// Folder is one entry of a browse result.
type Folder struct {
	Name       string     `json:"name"`
	ModifiedAt *time.Time `json:"modified_at"`
}

// BrowseResult is the BrowseResult schema.
type BrowseResult struct {
	Destination string   `json:"destination"`
	Path        string   `json:"path"`
	Folders     []Folder `json:"folders"`
	Truncated   bool     `json:"truncated"`
}

// Browse lists the subfolders of sub in a destination, sorted ignoring case.
// Hidden folders (including the staging folder) are left out. A symlink is
// listed only if it leads to a folder inside the destination.
func (l *Library) Browse(name, sub string) (BrowseResult, error) {
	clean, err := CleanSubfolder(sub, false)
	if err != nil {
		return BrowseResult{}, err
	}
	root, _, err := l.open(name)
	if err != nil {
		return BrowseResult{}, err
	}
	defer root.Close()
	dir := clean
	if dir == "" {
		dir = "."
	}
	entries, err := fs.ReadDir(root.FS(), dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || isNotDir(err) || isEscape(err) {
			return BrowseResult{}, ErrFolderNotFound
		}
		return BrowseResult{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	res := BrowseResult{Destination: name, Path: clean, Folders: []Folder{}}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		switch {
		case e.IsDir():
		case e.Type()&fs.ModeSymlink != 0:
			if fi, err := root.Stat(path.Join(dir, e.Name())); err != nil || !fi.IsDir() {
				continue // dangling, not a folder, or leading outside
			}
		default:
			continue
		}
		names = append(names, e.Name())
	}
	sort.Slice(names, func(i, k int) bool {
		a, b := strings.ToLower(names[i]), strings.ToLower(names[k])
		if a == b {
			return names[i] < names[k]
		}
		return a < b
	})
	if len(names) > l.maxEntries {
		names, res.Truncated = names[:l.maxEntries], true
	}
	for _, n := range names {
		f := Folder{Name: n}
		if fi, err := root.Stat(path.Join(dir, n)); err == nil {
			t := fi.ModTime().UTC()
			f.ModifiedAt = &t
		}
		res.Folders = append(res.Folders, f)
	}
	return res, nil
}

// Mkdir creates sub (and missing parents) in a destination and returns its
// normal form.
func (l *Library) Mkdir(name, sub string) (string, error) {
	clean, err := CleanSubfolder(sub, l.windows)
	if err != nil {
		return "", err
	}
	if clean == "" {
		return "", &PathError{"Enter a folder name."}
	}
	root, _, err := l.open(name)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if _, err := root.Lstat(clean); err == nil {
		return "", ErrFolderExists
	}
	if err := root.MkdirAll(clean, 0o777); err != nil {
		if isEscape(err) || isNotDir(err) {
			return "", &PathError{"A folder on the way is a file or a link that leads outside the destination."}
		}
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return clean, nil
}

// CheckSubfolder reports whether a clean subfolder can be used: the part
// of it that already exists must be folders inside the destination (not a
// file, and not a symlink leading outside). Missing folders are fine; they
// are created when the files move.
func (l *Library) CheckSubfolder(name, clean string) error {
	if clean == "" {
		return nil
	}
	root, _, err := l.open(name)
	if err != nil {
		return err
	}
	defer root.Close()
	fi, err := root.Stat(clean)
	switch {
	case err == nil && !fi.IsDir():
		return &PathError{"That path is a file, not a folder."}
	case err == nil, errors.Is(err, fs.ErrNotExist):
		return nil
	case isEscape(err) || isNotDir(err):
		return &PathError{"A folder on the way is a file or a link that leads outside the destination."}
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, err)
}

// isEscape reports os.Root refusing a path that leaves the root.
func isEscape(err error) bool {
	return err != nil && strings.Contains(err.Error(), "path escapes from parent")
}
