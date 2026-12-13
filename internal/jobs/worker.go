package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/library"
	"github.com/PeterKelemen2/VortexDL/internal/media"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

var errUserCanceled = errors.New("canceled by the user")

// idlePoll is how often an idle worker looks at the queue without a signal.
const idlePoll = 30 * time.Second

// progressInterval and progressStep throttle job_update events.
const (
	progressInterval = 500 * time.Millisecond
	progressStep     = 1
)

type activeJob struct {
	job    store.Job
	cancel context.CancelCauseFunc

	mu          sync.Mutex
	live        live
	lastPublish time.Time
	lastPercent int

	// paletteMu serialises the palette attempts; paletteTried is set once
	// a thumbnail has been read.
	paletteMu    sync.Mutex
	paletteTried bool
}

// jobError is a failure with a stable code (JobError in the API).
type jobError struct {
	code, msg string
	result    string
}

func (e *jobError) Error() string { return e.code + ": " + e.msg }

func fail(code, msg string) *jobError { return &jobError{code: code, msg: msg} }

// Start prepares the folders, puts jobs that were running when the server
// stopped back in the queue, and starts the workers and the janitor.
func (s *Service) Start(ctx context.Context) error {
	for _, dir := range []string{s.cfg.DeviceDir, s.stagingRoot(), s.cfg.CacheDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	n, err := store.RequeueRunningJobs(ctx, s.st.W)
	if err != nil {
		return fmt.Errorf("requeue interrupted jobs: %w", err)
	}
	if n > 0 {
		s.log.Info("interrupted jobs queued again", "count", n)
	}
	s.cleanStaging()

	runCtx, stop := context.WithCancel(context.Background())
	s.mu.Lock()
	s.stop = stop
	s.mu.Unlock()
	workers := max(s.cfg.Workers, 1)
	s.wg.Add(workers + 1)
	for i := range workers {
		go func() {
			defer s.wg.Done()
			s.worker(runCtx, i)
		}()
	}
	go func() {
		defer s.wg.Done()
		s.janitorLoop(runCtx)
	}()
	return nil
}

// Stop cancels running jobs (they go back to the queue for the next start)
// and waits for the workers, at most until ctx ends.
func (s *Service) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.stopping = true
	stop := s.stop
	s.mu.Unlock()
	if stop == nil {
		return nil
	}
	stop()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) worker(ctx context.Context, n int) {
	log := s.log.With("worker", n)
	for {
		if ctx.Err() != nil {
			return
		}
		if !s.ytdlpReady(ctx) {
			// No yt-dlp yet (first run): leave the jobs queued. The
			// manager wakes the workers when a version becomes active.
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			case <-time.After(idlePoll):
			}
			continue
		}
		j, err := store.ClaimJob(ctx, s.st.W, store.NewTime(s.now()))
		if errors.Is(err, store.ErrNotFound) {
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			case <-time.After(idlePoll):
			}
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				log.Error("claim job", "err", err)
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
				}
			}
			continue
		}
		s.run(ctx, j, log.With("job_id", j.ID, "user_id", j.UserID))
	}
}

// run executes one claimed job and records the outcome.
func (s *Service) run(ctx context.Context, j store.Job, log *slog.Logger) {
	jctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	a := &activeJob{job: j, cancel: cancel, live: live{stage: StageDownloading}}
	s.mu.Lock()
	s.active[j.ID] = a
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, j.ID)
		s.mu.Unlock()
	}()

	// A cancel that committed before this job was registered is caught here.
	if cur, err := store.GetJob(ctx, s.st.R, j.ID); err != nil || cur.Status != store.JobRunning {
		return
	}
	s.publish(j.ID)
	log.Info("job started")
	started := s.now()

	files, res, err := s.execute(jctx, a)

	bg := context.WithoutCancel(ctx)
	now := store.NewTime(s.now())
	switch {
	case err == nil:
		// Recorded even during shutdown: the files are already in place.
		if err := s.finish(bg, j, files, res, now); err != nil {
			// Canceled at the last moment, or a database error. Device
			// files must not stay behind without a job that owns them;
			// files in a host destination are never deleted.
			if j.Destination == store.DestinationDevice {
				s.removeDeviceFiles(j.UserID, j.ID)
			}
			if !errors.Is(err, store.ErrNotFound) {
				log.Error("record finished job", "err", err)
			}
			break
		}
		log.Info("job finished", "files", len(files), "duration_ms", s.now().Sub(started).Milliseconds())
	case errors.Is(context.Cause(jctx), errUserCanceled), errors.Is(err, errUserCanceled):
		log.Info("job canceled")
		s.removeStaging(j)
	case ctx.Err() != nil:
		s.removeStaging(j)
		if err := store.RequeueJob(bg, s.st.W, j.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Error("requeue job at shutdown", "err", err)
		}
		log.Info("job interrupted by shutdown; queued again")
		return
	default:
		var je *jobError
		if !errors.As(err, &je) {
			log.Error("job failed unexpectedly", "err", err)
			je = fail("download_failed", "The download failed because of a server error.")
		}
		s.removeStaging(j)
		if err := store.FailJob(bg, s.st.W, j.ID, je.code, je.msg, je.result, now); err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Error("record job failure", "err", err)
		}
		log.Warn("job failed", "code", je.code, "message", je.msg)
	}
	s.publish(j.ID)
}

// finish records a finished job. A host-destination job also gets an audit
// row with the files it wrote, in the same transaction.
func (s *Service) finish(ctx context.Context, j store.Job, files []store.JobFile, res string, now store.Time) error {
	var expire sql.Null[store.Time]
	if j.Destination == store.DestinationDevice && s.cfg.Retention > 0 {
		expire = sql.Null[store.Time]{V: store.NewTime(now.Add(s.cfg.Retention)), Valid: true}
	}
	return s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := store.FinishJob(ctx, tx, j.ID, store.JobOutcome{Result: res, Files: files, FilesExpireAt: expire, Now: now}); err != nil {
			return err
		}
		if j.Destination == store.DestinationDevice {
			return nil
		}
		u, err := store.GetUserByID(ctx, tx, j.UserID)
		if err != nil {
			return err
		}
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = f.Path
		}
		return audit.Record(ctx, tx, audit.Actor{Type: audit.ActorUser, UserID: u.ID, Username: u.Username},
			audit.Event{Action: audit.JobCompletedToDestination, Target: audit.JobTarget(j.ID), Details: map[string]any{
				"destination": j.Destination, "subfolder": j.Subfolder.String, "files": paths,
			}}, now.Time)
	})
}

// checkAdmin fails a host-destination job whose owner is no longer an admin.
func (s *Service) checkAdmin(ctx context.Context, userID int64) error {
	u, err := store.GetUserByID(ctx, s.st.R, userID)
	if err != nil {
		return err
	}
	if u.Role != store.RoleAdmin {
		return fail("destination_forbidden", "You're no longer an admin, so the files can't be saved to a host folder.")
	}
	return nil
}

// publish sends the job's current state to its owner.
func (s *Service) publish(id int64) {
	ctx := context.Background()
	j, err := store.GetJob(ctx, s.st.R, id)
	if err != nil {
		return
	}
	v, err := s.viewOf(ctx, j)
	if err != nil {
		return
	}
	s.hub.Publish(j.UserID, EventJobUpdate, v)
}

// onProgress records progress and publishes it, throttled.
func (s *Service) onProgress(a *activeJob, p ytdlp.Progress) {
	a.mu.Lock()
	stageChanged := p.Stage != a.live.stage
	a.live.stage, a.live.progress = p.Stage, p
	now := s.now()
	due := stageChanged || (now.Sub(a.lastPublish) >= progressInterval && abs(p.Percent-a.lastPercent) >= progressStep)
	if due {
		a.lastPublish, a.lastPercent = now, p.Percent
	}
	lv, j := a.live, a.job
	a.mu.Unlock()
	if due {
		s.hub.Publish(j.UserID, EventJobUpdate, view(j, nil, &lv, now))
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// setPalette takes the job's colours and a small copy of the first
// thumbnail yt-dlp wrote, stores them and publishes the job. It does nothing
// once a thumbnail has been read. A thumbnail problem only leaves the
// palette and the copy empty; it never fails the job.
func (s *Service) setPalette(ctx context.Context, a *activeJob, rc ytdlp.RunConfig) {
	a.paletteMu.Lock()
	defer a.paletteMu.Unlock()
	if a.paletteTried {
		return
	}
	f, err := ytdlp.OpenThumbnail(rc)
	if err != nil {
		return // none (yet)
	}
	a.paletteTried = true
	colours, thumb, err := media.Cover(ctx, f)
	f.Close()
	if err != nil {
		if ctx.Err() == nil {
			s.log.Info("no palette from the thumbnail", "job_id", a.job.ID, "err", err)
		}
		return
	}
	var palette string
	if len(colours) > 0 {
		b, err := json.Marshal(colours)
		if err != nil {
			return
		}
		palette = string(b)
	}
	if err := store.SetJobCover(ctx, s.st.W, a.job.ID, palette, thumb.Data); err != nil {
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			s.log.Warn("store palette", "job_id", a.job.ID, "err", err)
		}
		return
	}
	a.mu.Lock()
	if palette != "" {
		a.job.Palette = sql.NullString{String: palette, Valid: true}
	}
	a.job.HasThumbnail = true
	lv, j := a.live, a.job
	a.mu.Unlock()
	s.hub.Publish(j.UserID, EventJobUpdate, view(j, nil, &lv, s.now()))
}

// execute runs yt-dlp for the job and moves its files into place. It
// returns the files and the result JSON.
func (s *Service) execute(ctx context.Context, a *activeJob) ([]store.JobFile, string, error) {
	j := a.job
	p, err := decodePayload(j.Payload.String)
	if err != nil || p.URL == "" {
		return nil, "", fail("invalid_job", "The job's URL or options can't be read.")
	}
	host := j.Destination != store.DestinationDevice
	if host {
		if err := s.checkAdmin(ctx, j.UserID); err != nil {
			return nil, "", err
		}
		if _, ok := s.lib.Get(j.Destination); !ok {
			return nil, "", fail("destination_unavailable", fmt.Sprintf("The destination %q no longer exists.", j.Destination))
		}
		if err := s.lib.Available(j.Destination); err != nil {
			s.log.Warn("destination unavailable", "destination", j.Destination, "err", err)
			return nil, "", fail("destination_unavailable", fmt.Sprintf("The destination %q can't be written to right now.", j.Destination))
		}
		if free, ok := s.lib.FreeBytes(j.Destination); ok && free < uint64(max(s.cfg.MinFreeBytes, 0)) {
			return nil, "", fail("insufficient_space", fmt.Sprintf("The destination %q is low on disk space, so the download didn't start.", j.Destination))
		}
	} else if free, ok := freeBytes(s.cfg.DeviceDir); ok && free < uint64(max(s.cfg.MinFreeBytes, 0)) {
		return nil, "", fail("insufficient_space", "The server is low on disk space, so the download didn't start.")
	}
	bin, err := s.locator.Locate(ctx)
	if err != nil {
		s.log.Warn("yt-dlp unavailable", "err", err)
		return nil, "", fail("ytdlp_unavailable", "yt-dlp isn't installed or can't run. An admin needs to check the server.")
	}
	if err := store.SetJobYtdlpVersion(ctx, s.st.W, j.ID, bin.Version); err != nil {
		return nil, "", err
	}
	a.mu.Lock()
	a.job.YtdlpVersion = sql.NullString{String: bin.Version, Valid: true}
	a.mu.Unlock()

	staging, err := s.stagingFor(j)
	if err != nil {
		return nil, "", err
	}
	infoFile := staging + ".jsonl"
	_ = os.RemoveAll(staging)
	_ = os.Remove(infoFile)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return nil, "", err
	}

	// The thumbnail, for the palette and the job list, goes to a folder of
	// its own, never among the job's files. Without it the job just has no
	// palette and no picture.
	thumbDir := s.thumbnailDir(j.ID)
	_ = os.RemoveAll(thumbDir)
	if err := os.MkdirAll(thumbDir, 0o700); err != nil {
		s.log.Warn("create thumbnail folder", "path", thumbDir, "err", err)
		thumbDir = ""
	} else {
		defer os.RemoveAll(thumbDir)
	}

	grant := s.proxy.Grant()
	defer grant.Close()
	rc := ytdlp.RunConfig{
		Binary:           bin.Path,
		URL:              p.URL,
		Options:          p.Options,
		Dir:              staging,
		InfoFile:         infoFile,
		Proxy:            grant.URL(),
		MaxFileSize:      s.cfg.MaxFileSize,
		PlaylistMaxItems: s.cfg.PlaylistMaxItems,
		FFmpegPath:       s.cfg.FFmpegPath,
		CacheDir:         s.cfg.CacheDir,
		WindowsFilenames: s.cfg.FilenameMode == config.FilenameWindows,
		ThumbnailDir:     thumbDir,
		Env:              ytdlp.Env(s.cfg.CacheDir),
	}
	var palette sync.WaitGroup
	var paletteStarted atomic.Bool
	defer palette.Wait() // before the thumbnail folder goes, and before the final publish
	res, err := ytdlp.Run(ctx, rc, func(pr ytdlp.Progress) {
		s.onProgress(a, pr)
		// yt-dlp writes the thumbnail before the download starts, so it is
		// complete by the first progress line.
		if thumbDir != "" && paletteStarted.CompareAndSwap(false, true) {
			palette.Go(func() { s.setPalette(ctx, a, rc) })
		}
	})
	if ctx.Err() != nil {
		return nil, "", context.Cause(ctx)
	}
	if errors.Is(err, ytdlp.ErrStart) {
		s.log.Warn("yt-dlp could not start", "err", err, "path", bin.Path)
		return nil, "", fail("ytdlp_unavailable", "yt-dlp couldn't be started. An admin needs to check the server.")
	}
	if err != nil {
		return nil, "", err
	}
	if thumbDir != "" {
		palette.Wait()
		s.setPalette(ctx, a, rc) // a run without progress lines, or a thumbnail the first try missed
		ytdlp.RemoveLeftoverThumbnails(rc, res)
	}
	blocked, target := grant.Blocked()
	var found []store.JobFile
	var warnings []WarningView
	if res.ExitCode != 0 {
		if len(res.StderrTail) > 0 {
			s.log.Info("yt-dlp failed", "job_id", j.ID, "exit_code", res.ExitCode, "stderr", strings.Join(res.StderrTail, "\n"))
		}
		found, err = keepFinishedEntries(p.Options, res, blocked, staging)
		if err != nil {
			return nil, "", err
		}
		if len(found) == 0 {
			je := classify(res, blocked, target, staging)
			je.result = buildResult(res.Infos, p.Options.AllowPlaylist, nil)
			return nil, "", je
		}
		warnings = skippedWarnings(res, staging)
		s.log.Info("playlist finished with skipped entries", "job_id", j.ID, "kept", len(found), "skipped", res.ErrorCount)
	} else {
		found, err = scanFiles(staging)
		if err != nil {
			return nil, "", err
		}
		if len(found) == 0 {
			switch {
			case res.TooLarge:
				return nil, "", fail("file_too_large", fmt.Sprintf("The file is larger than the %s limit.", humanBytes(s.cfg.MaxFileSize)))
			case blocked > 0:
				return nil, "", blockedError(target)
			}
			return nil, "", fail("download_failed", "yt-dlp finished without saving a file.")
		}
	}
	// yt-dlp skips a file over --max-filesize without an error. In a
	// playlist the other entries still finish, so say what is missing.
	if res.TooLarge && p.Options.AllowPlaylist {
		warnings = append(warnings, WarningView{Code: WarnFileTooLarge, Message: fmt.Sprintf(
			"At least one entry was larger than the %s limit and was skipped.", humanBytes(s.cfg.MaxFileSize))})
	}
	resultJSON := buildResult(res.Infos, p.Options.AllowPlaylist, warnings)

	if host {
		return s.moveToDestination(ctx, a, p, res.Infos, found, resultJSON)
	}
	a.mu.Lock()
	a.live.stage = StageMoving
	a.mu.Unlock()
	final := s.deviceJobDir(j.UserID, j.ID)
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return nil, "", err
	}
	_ = os.RemoveAll(final)
	if err := os.Rename(staging, final); err != nil {
		return nil, "", fmt.Errorf("move files into place: %w", err)
	}
	_ = os.Remove(infoFile)
	return found, resultJSON, nil
}

// moveToDestination moves a host job's files into its destination. From
// here on the job can't be canceled (the database refuses), so a cancel
// never leaves half a playlist in the library.
func (s *Service) moveToDestination(ctx context.Context, a *activeJob, p payload, infos []ytdlp.Info, found []store.JobFile, resultJSON string) ([]store.JobFile, string, error) {
	j := a.job
	// The role is checked again: the user may have been demoted while the
	// job waited or ran.
	if err := s.checkAdmin(ctx, j.UserID); err != nil {
		return nil, "", err
	}
	if ctx.Err() != nil {
		return nil, "", context.Cause(ctx)
	}
	if err := store.MarkJobMoving(context.WithoutCancel(ctx), s.st.W, j.ID); errors.Is(err, store.ErrNotFound) {
		return nil, "", errUserCanceled
	} else if err != nil {
		return nil, "", err
	}
	a.mu.Lock()
	a.live.stage = StageMoving
	a.mu.Unlock()
	s.publish(j.ID)

	folder := ""
	if p.Options.AllowPlaylist && len(found) > 1 && len(infos) > 0 && infos[0].PlaylistTitle != "" {
		folder = infos[0].PlaylistTitle // playlists get their own folder
	}
	rel := make([]string, len(found))
	for i, f := range found {
		rel[i] = f.Path
	}
	paths, err := s.lib.Move(library.MoveRequest{
		Destination: j.Destination, JobID: j.ID, Subfolder: j.Subfolder.String, Folder: folder, Files: rel,
	})
	if err != nil {
		s.log.Warn("move into destination failed", "job_id", j.ID, "destination", j.Destination, "err", err)
		return nil, "", fail("destination_unavailable", fmt.Sprintf("The files couldn't be moved into %q. Nothing was changed there.", j.Destination))
	}
	files := make([]store.JobFile, len(found))
	for i, f := range found {
		f.Path = paths[i]
		files[i] = f
	}
	s.removeStaging(j) // now empty, plus the metadata file
	return files, resultJSON, nil
}

// buildResult turns yt-dlp's metadata and the job's warnings into the
// result JSON.
func buildResult(infos []ytdlp.Info, playlist bool, warnings []WarningView) string {
	if len(infos) == 0 && len(warnings) == 0 {
		return ""
	}
	r := result{Warnings: warnings}
	if len(infos) > 0 {
		first := infos[0]
		r.Title, r.Uploader, r.Duration, r.WebpageURL = first.Title, first.Uploader, first.Duration, first.WebpageURL
		if playlist && len(infos) > 1 && first.PlaylistTitle != "" {
			r.PlaylistTitle = first.PlaylistTitle
			r.Duration = nil
		}
	}
	b, _ := json.Marshal(r)
	return string(b)
}

// keepFinishedEntries handles a playlist run that exited with an error.
// yt-dlp skips an entry it can't download (private, deleted, blocked in the
// region) and goes on with the next one, but exits non-zero at the end.
// The entries that finished are kept: those with an after_move metadata
// line whose file is in the staging folder. Everything else in the folder,
// such as the leftovers of a failed entry, is deleted.
//
// It returns no files, and the job fails as a whole, for a single video, a
// run the egress proxy blocked, a yt-dlp too old for the options, or when
// no entry finished.
func keepFinishedEntries(opts ytdlp.Options, res ytdlp.Result, blocked int64, staging string) ([]store.JobFile, error) {
	if !opts.AllowPlaylist || blocked > 0 || res.UnknownOption {
		return nil, nil
	}
	done := make(map[string]bool)
	for _, in := range res.Infos {
		if rel, ok := stagingRel(staging, in.Filepath); ok {
			done[rel] = true
		}
	}
	if len(done) == 0 {
		return nil, nil
	}
	all, err := scanFiles(staging)
	if err != nil {
		return nil, err
	}
	var kept []store.JobFile
	for _, f := range all {
		if done[f.Path] {
			f.Index = len(kept)
			kept = append(kept, f)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	if err := pruneStaging(staging, done); err != nil {
		return nil, err
	}
	return kept, nil
}

// stagingRel turns a file path yt-dlp reported into a slash-separated path
// relative to the staging folder. It fails for a path outside the folder.
func stagingRel(staging, p string) (string, bool) {
	if p == "" {
		return "", false
	}
	if filepath.IsAbs(p) {
		r, err := filepath.Rel(staging, p)
		if err != nil {
			return "", false
		}
		p = r
	}
	p = filepath.Clean(p)
	if p == "." || p == ".." || strings.HasPrefix(p, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(p), true
}

// pruneStaging deletes every file in the staging folder that isn't in keep
// (slash-separated paths relative to the folder).
func pruneStaging(staging string, keep map[string]bool) error {
	return filepath.WalkDir(staging, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(staging, p)
		if err != nil {
			return err
		}
		if keep[filepath.ToSlash(rel)] {
			return nil
		}
		return os.Remove(p)
	})
}

// skippedWarnings lists the playlist entries yt-dlp couldn't download, one
// warning per "ERROR:" line, up to ytdlp.MaxErrors, then one for the rest.
func skippedWarnings(res ytdlp.Result, staging string) []WarningView {
	var w []WarningView
	for _, msg := range res.Errors {
		w = append(w, WarningView{Code: WarnEntrySkipped, Message: cleanMessage(msg, staging)})
	}
	if more := res.ErrorCount - len(res.Errors); more > 0 {
		w = append(w, WarningView{Code: WarnEntrySkipped, Message: fmt.Sprintf("%d more entries couldn't be downloaded.", more)})
	}
	if len(w) == 0 {
		w = append(w, WarningView{Code: WarnEntrySkipped, Message: fmt.Sprintf(
			"yt-dlp stopped with exit code %d before the playlist was complete, so some entries may be missing.", res.ExitCode)})
	}
	return w
}

// cleanMessage removes the staging folder from a yt-dlp message, so no
// server path reaches the user, and shortens it.
func cleanMessage(msg, staging string) string {
	msg = strings.ReplaceAll(msg, staging+string(os.PathSeparator), "")
	msg = strings.ReplaceAll(msg, staging, "")
	if len(msg) > 500 {
		msg = msg[:500] + "…"
	}
	return msg
}

func blockedError(target string) *jobError {
	host := target
	if h, _, err := net.SplitHostPort(target); err == nil {
		host = h // also unwraps [::1]:8080
	}
	return fail("private_address_blocked",
		"The download tried to reach "+host+", which is a private or local network address. Downloads can only reach the internet.")
}

// classify maps a failed run to an error code and a message for the user.
func classify(res ytdlp.Result, blocked int64, target, staging string) *jobError {
	if blocked > 0 {
		return blockedError(target)
	}
	if res.UnknownOption {
		return fail("ytdlp_unavailable", "The installed yt-dlp is too old for VortexDL. An admin needs to update it.")
	}
	msg := cleanMessage(res.Error, staging)
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "unsupported url"):
		return fail("unsupported_url", "This site or URL isn't supported by yt-dlp.")
	case strings.Contains(lower, "no space left"):
		return fail("insufficient_space", "The server ran out of disk space during the download.")
	case strings.Contains(lower, "requested format is not available"):
		return fail("format_unavailable", "The requested quality isn't available for this video. Try another quality.")
	case strings.Contains(lower, "ffmpeg") && strings.Contains(lower, "not found"):
		return fail("postprocessing_failed", "ffmpeg is missing on the server, so the files couldn't be merged or converted.")
	case strings.HasPrefix(lower, "postprocessing:"):
		return fail("postprocessing_failed", msg)
	case msg == "":
		return fail("download_failed", "yt-dlp exited with code "+strconv.Itoa(res.ExitCode)+".")
	}
	return fail("download_failed", msg)
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
