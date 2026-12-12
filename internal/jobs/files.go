package jobs

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// Layout of DEVICE_DOWNLOAD_DIR:
//
//	.staging/<job>/        yt-dlp's working folder while the job runs
//	.staging/<job>.jsonl   metadata yt-dlp reports per finished file
//	.staging/<job>.thumb/  the job's thumbnails, read for its palette, then deleted
//	<user>/<job>/          finished files, until they expire or the job is deleted

func (s *Service) stagingRoot() string { return filepath.Join(s.cfg.DeviceDir, ".staging") }

func (s *Service) stagingDir(jobID int64) string {
	return filepath.Join(s.stagingRoot(), strconv.FormatInt(jobID, 10))
}

// thumbnailDir is where yt-dlp puts a job's thumbnails, for every
// destination: outside the staging folder, so they never count as files.
func (s *Service) thumbnailDir(jobID int64) string { return s.stagingDir(jobID) + ".thumb" }

func (s *Service) deviceJobDir(userID, jobID int64) string {
	return filepath.Join(s.cfg.DeviceDir, strconv.FormatInt(userID, 10), strconv.FormatInt(jobID, 10))
}

// stagingFor returns a job's staging folder: in the device area, or inside
// its host destination (same filesystem, so the final move is a rename).
func (s *Service) stagingFor(j store.Job) (string, error) {
	if j.Destination == store.DestinationDevice {
		return s.stagingDir(j.ID), nil
	}
	return s.lib.StagingPath(j.Destination, j.ID)
}

func (s *Service) removeStaging(j store.Job) {
	dir, err := s.stagingFor(j)
	if err != nil {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		s.log.Warn("remove staging folder", "path", dir, "err", err)
	}
	_ = os.Remove(dir + ".jsonl")
}

func (s *Service) removeDeviceFiles(userID, jobID int64) {
	dir := s.deviceJobDir(userID, jobID)
	if err := os.RemoveAll(dir); err != nil {
		s.log.Warn("remove device files", "path", dir, "err", err)
	}
	_ = os.Remove(filepath.Dir(dir)) // the user's folder, if now empty
}

// cleanStaging removes staging folders that no running job owns, in the
// device area and in every destination.
func (s *Service) cleanStaging() {
	s.lib.CleanStaging(s.isActive)
	entries, err := os.ReadDir(s.stagingRoot())
	if err != nil {
		return
	}
	for _, e := range entries {
		idStr := strings.TrimSuffix(strings.TrimSuffix(e.Name(), ".jsonl"), ".thumb")
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			continue
		}
		if s.isActive(id) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(s.stagingRoot(), e.Name()))
	}
}

func (s *Service) isActive(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.active[id]
	return ok
}

// skipFile reports yt-dlp's temporary files, which never count as output.
func skipFile(name string) bool {
	lower := strings.ToLower(name)
	for _, suffix := range []string{".part", ".ytdl", ".temp", ".tmp"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return strings.Contains(lower, ".part-frag") || strings.HasPrefix(name, ".")
}

// scanFiles lists the finished files in a staging folder, sorted by path.
func scanFiles(dir string) ([]store.JobFile, error) {
	var out []store.JobFile
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || skipFile(d.Name()) {
			return nil // directories, symlinks and temporary files
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, store.JobFile{
			Path: filepath.ToSlash(rel), Size: info.Size(),
			MediaType: sql.NullString{String: mediaType(d.Name()), Valid: mediaType(d.Name()) != ""},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Path < out[k].Path })
	for i := range out {
		out[i].Index = i
	}
	return out, nil
}

var mediaTypes = map[string]string{
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mkv": "video/x-matroska", ".webm": "video/webm", ".mov": "video/quicktime",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac", ".opus": "audio/ogg",
	".ogg": "audio/ogg", ".wav": "audio/wav",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp",
	".vtt": "text/vtt", ".srt": "application/x-subrip", ".ass": "text/x-ssa",
}

// mediaType returns the type for a known media extension, or "".
func mediaType(name string) string { return mediaTypes[strings.ToLower(path.Ext(name))] }

// File is an open job file, ready to serve.
type File struct {
	*os.File
	Name      string
	MediaType string
	ModTime   time.Time
	Size      int64
}

// checkFiles loads a job and checks that its files can be served. Files in
// a host destination are served only to a current admin.
func (s *Service) checkFiles(ctx context.Context, req Requester, id int64) (store.Job, []store.JobFile, error) {
	j, err := store.GetUserJob(ctx, s.st.R, id, req.UserID)
	if err != nil {
		return store.Job{}, nil, notFound(err)
	}
	if j.Status != store.JobFinished {
		return store.Job{}, nil, ErrJobNotFinished
	}
	files, err := store.JobFiles(ctx, s.st.R, j.ID)
	if err != nil {
		return store.Job{}, nil, err
	}
	if j.Destination != store.DestinationDevice && !req.Admin {
		return store.Job{}, nil, ErrDestinationForbidden
	}
	if len(files[j.ID]) == 0 {
		return store.Job{}, nil, ErrFileMissing // Python-era jobs have no file list
	}
	if !filesAvailable(j, s.now()) {
		return store.Job{}, nil, ErrFileExpired
	}
	return j, files[j.ID], nil
}

// openRoot opens the folder a job's file paths are relative to: the device
// job's folder, or the destination root. Every file is opened through it,
// so a stored path can't reach outside, not even through a symlink.
func (s *Service) openRoot(j store.Job) (*os.Root, error) {
	if j.Destination != store.DestinationDevice {
		root, err := s.lib.OpenRoot(j.Destination)
		if err != nil {
			return nil, ErrFileMissing // destination removed from DESTINATIONS, or unmounted
		}
		return root, nil
	}
	root, err := os.OpenRoot(s.deviceJobDir(j.UserID, j.ID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrFileMissing
	}
	return root, err
}

func openIn(root *os.Root, f store.JobFile) (File, error) {
	fh, err := root.Open(filepath.FromSlash(f.Path))
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, ErrFileMissing
	}
	if err != nil {
		return File{}, err
	}
	st, err := fh.Stat()
	if err != nil || !st.Mode().IsRegular() {
		fh.Close()
		return File{}, ErrFileMissing
	}
	return File{File: fh, Name: path.Base(f.Path), MediaType: f.MediaType.String, ModTime: st.ModTime(), Size: st.Size()}, nil
}

// OpenFile opens file number index of the user's finished job.
func (s *Service) OpenFile(ctx context.Context, req Requester, id int64, index int) (File, error) {
	j, files, err := s.checkFiles(ctx, req, id)
	if err != nil {
		return File{}, err
	}
	if index < 0 || index >= len(files) {
		return File{}, ErrNotFound
	}
	root, err := s.openRoot(j)
	if err != nil {
		return File{}, err
	}
	defer root.Close()
	return openIn(root, files[index])
}

// Archive checks that a job's files can be served and returns the zip's
// file name and a function that streams the zip to w.
func (s *Service) Archive(ctx context.Context, req Requester, id int64) (string, func(w io.Writer) error, error) {
	j, files, err := s.checkFiles(ctx, req, id)
	if err != nil {
		return "", nil, err
	}
	root, err := s.openRoot(j)
	if err != nil {
		return "", nil, err
	}
	// Fail before the response starts if a file is gone.
	for _, f := range files {
		if st, err := root.Stat(filepath.FromSlash(f.Path)); err != nil || !st.Mode().IsRegular() {
			root.Close()
			return "", nil, ErrFileMissing
		}
	}
	name := "vortexdl-job-" + strconv.FormatInt(j.ID, 10)
	if v := view(j, nil, nil, s.now()); v.Title != nil {
		name = *v.Title
	}
	write := func(w io.Writer) error {
		defer root.Close()
		zw := zip.NewWriter(w)
		for _, f := range files {
			fh, err := openIn(root, f)
			if err != nil {
				return err
			}
			hdr := &zip.FileHeader{Name: f.Path, Method: zip.Store, Modified: fh.ModTime}
			hdr.SetMode(0o644)
			dst, err := zw.CreateHeader(hdr)
			if err == nil {
				_, err = io.Copy(dst, fh)
			}
			fh.Close()
			if err != nil {
				return err
			}
		}
		return zw.Close()
	}
	return name + ".zip", write, nil
}
