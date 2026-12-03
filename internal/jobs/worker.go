package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/config"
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
	case errors.Is(context.Cause(jctx), errUserCanceled):
		log.Info("job canceled")
		s.removeStaging(j.ID)
	case ctx.Err() != nil:
		s.removeStaging(j.ID)
		if err := store.RequeueJob(bg, s.st.W, j.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Error("requeue job at shutdown", "err", err)
		}
		log.Info("job interrupted by shutdown; queued again")
		return
	case err != nil:
		var je *jobError
		if !errors.As(err, &je) {
			log.Error("job failed unexpectedly", "err", err)
			je = fail("download_failed", "The download failed because of a server error.")
		}
		s.removeStaging(j.ID)
		if err := store.FailJob(bg, s.st.W, j.ID, je.code, je.msg, je.result, now); err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Error("record job failure", "err", err)
		}
		log.Warn("job failed", "code", je.code, "message", je.msg)
	default:
		var expire sql.Null[store.Time]
		if s.cfg.Retention > 0 {
			expire = sql.Null[store.Time]{V: store.NewTime(now.Add(s.cfg.Retention)), Valid: true}
		}
		err := s.st.WriteTx(bg, func(tx *sql.Tx) error {
			return store.FinishJob(bg, tx, j.ID, store.JobOutcome{Result: res, Files: files, FilesExpireAt: expire, Now: now})
		})
		if err != nil {
			// Canceled at the last moment, or a database error: either way
			// the files must not stay behind without a job that owns them.
			s.removeDeviceFiles(j.UserID, j.ID)
			if !errors.Is(err, store.ErrNotFound) {
				log.Error("record finished job", "err", err)
			}
			break
		}
		log.Info("job finished", "files", len(files), "duration_ms", s.now().Sub(started).Milliseconds())
	}
	s.publish(j.ID)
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

// execute runs yt-dlp for the job and moves its files into place. It
// returns the files and the result JSON.
func (s *Service) execute(ctx context.Context, a *activeJob) ([]store.JobFile, string, error) {
	j := a.job
	p, err := decodePayload(j.Payload.String)
	if err != nil || p.URL == "" {
		return nil, "", fail("invalid_job", "The job's URL or options can't be read.")
	}
	if j.Destination != store.DestinationDevice {
		return nil, "", fail("destination_unavailable", "Saving to host folders isn't available yet.")
	}
	if free, ok := freeBytes(s.cfg.DeviceDir); ok && free < uint64(max(s.cfg.MinFreeBytes, 0)) {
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

	staging := s.stagingDir(j.ID)
	infoFile := staging + ".jsonl"
	_ = os.RemoveAll(staging)
	_ = os.Remove(infoFile)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return nil, "", err
	}

	grant := s.proxy.Grant()
	defer grant.Close()
	res, err := ytdlp.Run(ctx, ytdlp.RunConfig{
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
		Env:              ytdlp.Env(s.cfg.CacheDir),
	}, func(pr ytdlp.Progress) { s.onProgress(a, pr) })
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
	resultJSON := buildResult(res.Infos, p.Options.AllowPlaylist)

	blocked, target := grant.Blocked()
	if res.ExitCode != 0 {
		je := classify(res, blocked, target, staging)
		je.result = resultJSON
		if len(res.StderrTail) > 0 {
			s.log.Info("yt-dlp failed", "job_id", j.ID, "exit_code", res.ExitCode, "stderr", strings.Join(res.StderrTail, "\n"))
		}
		return nil, "", je
	}

	found, err := scanFiles(staging)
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

// buildResult turns yt-dlp's metadata into the result JSON.
func buildResult(infos []ytdlp.Info, playlist bool) string {
	if len(infos) == 0 {
		return ""
	}
	first := infos[0]
	r := result{Title: first.Title, Uploader: first.Uploader, Duration: first.Duration, WebpageURL: first.WebpageURL}
	if playlist && len(infos) > 1 && first.PlaylistTitle != "" {
		r.PlaylistTitle = first.PlaylistTitle
		r.Duration = nil
	}
	b, _ := json.Marshal(r)
	return string(b)
}

func blockedError(target string) *jobError {
	host := target
	if h, _, ok := strings.Cut(target, ":"); ok && !strings.HasPrefix(target, "[") {
		host = h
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
	msg := res.Error
	msg = strings.ReplaceAll(msg, staging+string(os.PathSeparator), "")
	msg = strings.ReplaceAll(msg, staging, "")
	if len(msg) > 500 {
		msg = msg[:500] + "…"
	}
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
