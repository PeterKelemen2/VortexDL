// Package jobs is the download queue: the jobs table is the queue, a fixed
// pool of workers claims jobs from it and runs yt-dlp, and finished device
// downloads wait in the user's private area until the browser fetches them
// or they expire.
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/egress"
	"github.com/PeterKelemen2/VortexDL/internal/events"
	"github.com/PeterKelemen2/VortexDL/internal/library"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

// Errors returned to the HTTP layer.
var (
	ErrNotFound             = errors.New("job not found")
	ErrDestinationForbidden = errors.New("only admins can save to host folders")
	ErrDestinationNotFound  = errors.New("no such destination")
	ErrQuotaExceeded        = errors.New("device download quota exceeded")
	ErrJobFinished          = errors.New("job already finished")
	ErrJobActive            = errors.New("job is queued or running")
	ErrNotRetryable         = errors.New("only failed or canceled jobs can be retried")
	ErrJobNotFinished       = errors.New("job has not finished")
	ErrFileExpired          = errors.New("file expired")
	ErrFileMissing          = errors.New("file missing")
	ErrJobMoving            = errors.New("job is moving its files into the destination")
	ErrFolderCreation       = errors.New("folder creation is disabled")
)

// ValidationError lists invalid request fields.
type ValidationError struct{ Fields map[string]string }

func (e *ValidationError) Error() string { return "invalid job request" }

// EventJobUpdate is the SSE event name for job changes.
const EventJobUpdate = "job_update"

// Requester is who asks: the role decides which destinations are allowed.
type Requester struct {
	UserID int64
	Admin  bool
}

// CreateRequest is a new download (JobCreate in the API).
type CreateRequest struct {
	URL         string
	Options     ytdlp.Options
	Destination string
	Subfolder   string
}

// Service runs the queue.
type Service struct {
	st      *store.Store
	log     *slog.Logger
	cfg     config.Downloads
	hub     *events.Hub
	locator ytdlp.Locator
	proxy   *egress.Proxy
	lib     *library.Library
	now     func() time.Time

	wake chan struct{}

	mu       sync.Mutex
	active   map[int64]*activeJob
	stopping bool
	stop     context.CancelFunc
	wg       sync.WaitGroup
}

// New returns a service; call Start to run the workers. lib holds the host
// destinations; nil means there are none.
func New(st *store.Store, cfg config.Downloads, hub *events.Hub, locator ytdlp.Locator, proxy *egress.Proxy, lib *library.Library, log *slog.Logger) *Service {
	return &Service{
		st: st, log: log, cfg: cfg, hub: hub, locator: locator, proxy: proxy, lib: lib, now: time.Now,
		wake:   make(chan struct{}, max(cfg.Workers, 1)),
		active: map[int64]*activeJob{},
	}
}

// ValidateURL checks a download URL: http(s), a host, at most 2048 bytes,
// no spaces or control characters.
func ValidateURL(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "Enter a URL."
	}
	if len(raw) > 2048 {
		return "", "The URL is longer than 2048 characters."
	}
	if strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", "The URL contains spaces or control characters."
	}
	u, err := url.Parse(raw)
	if err != nil || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") || u.Hostname() == "" {
		return "", "Only http:// and https:// URLs are supported."
	}
	return raw, ""
}

// checkDestination applies the destination rules and returns the
// destination and the cleaned subfolder. Only admins may name a host
// destination; for anyone else the answer doesn't reveal whether it exists.
func (s *Service) checkDestination(req Requester, dest, subfolder string) (string, string, error) {
	if dest == "" {
		dest = store.DestinationDevice
	}
	if dest == store.DestinationDevice {
		if subfolder != "" {
			return "", "", &ValidationError{Fields: map[string]string{"subfolder": "A subfolder can only be given with a host destination."}}
		}
		return dest, "", nil
	}
	if !req.Admin {
		return "", "", ErrDestinationForbidden
	}
	if _, ok := s.lib.Get(dest); !ok {
		return "", "", ErrDestinationNotFound
	}
	clean, err := library.CleanSubfolder(subfolder, s.cfg.FilenameMode == config.FilenameWindows)
	if err == nil {
		err = s.lib.CheckSubfolder(dest, clean)
	}
	var pe *library.PathError
	if errors.As(err, &pe) {
		return "", "", &ValidationError{Fields: map[string]string{"subfolder": pe.Reason}}
	}
	if err != nil {
		// Unavailable right now: the job fails with a clear message when it
		// runs, which is more useful than refusing it.
		s.log.Warn("check subfolder", "destination", dest, "err", err)
	}
	return dest, clean, nil
}

// Usage is a user's device storage: the bytes of finished device files the
// server still keeps for them, and the limits that apply.
type Usage struct {
	DeviceBytes int64 `json:"device_bytes"`
	// QuotaBytes is 0 when there is no limit.
	QuotaBytes int64 `json:"quota_bytes"`
	// RetentionSeconds is 0 when device files are kept until the job is removed.
	RetentionSeconds int64 `json:"retention_seconds"`
}

// Usage reports the user's device storage and limits.
func (s *Service) Usage(ctx context.Context, userID int64) (Usage, error) {
	used, err := store.DeviceBytesInUse(ctx, s.st.R, userID)
	if err != nil {
		return Usage{}, err
	}
	return Usage{DeviceBytes: used, QuotaBytes: s.cfg.Quota, RetentionSeconds: int64(s.cfg.Retention / time.Second)}, nil
}

func (s *Service) checkQuota(ctx context.Context, q store.Querier, userID int64, dest string) error {
	if dest != store.DestinationDevice || s.cfg.Quota <= 0 {
		return nil
	}
	used, err := store.DeviceBytesInUse(ctx, q, userID)
	if err != nil {
		return err
	}
	if used >= s.cfg.Quota {
		return ErrQuotaExceeded
	}
	return nil
}

// Create queues a download.
func (s *Service) Create(ctx context.Context, req Requester, r CreateRequest) (View, error) {
	fields := map[string]string{}
	u, msg := ValidateURL(r.URL)
	if msg != "" {
		fields["url"] = msg
	}
	opts := r.Options.WithDefaults()
	for k, v := range opts.Validate() {
		fields["options."+k] = v
	}
	if len(fields) > 0 {
		return View{}, &ValidationError{Fields: fields}
	}
	dest, sub, err := s.checkDestination(req, r.Destination, r.Subfolder)
	if err != nil {
		return View{}, err
	}
	pl, err := json.Marshal(payload{URL: u, Options: opts})
	if err != nil {
		return View{}, err
	}

	var j store.Job
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if err := s.checkQuota(ctx, tx, req.UserID, dest); err != nil {
			return err
		}
		id, err := store.InsertJob(ctx, tx, store.NewJob{
			UserID: req.UserID, Payload: string(pl), Destination: dest, Subfolder: sub,
			Now: store.NewTime(s.now()),
		})
		if err != nil {
			return err
		}
		j, err = store.GetJob(ctx, tx, id)
		return err
	})
	if err != nil {
		return View{}, err
	}
	s.signal()
	v := s.waitStage(ctx, view(j, nil, nil, s.now()))
	s.hub.Publish(j.UserID, EventJobUpdate, v)
	return v, nil
}

// ytdlpReady reports whether a yt-dlp binary is there to run jobs. Only a
// locator that implements ytdlp.Readier (the version manager) can say no.
func (s *Service) ytdlpReady(ctx context.Context) bool {
	r, ok := s.locator.(ytdlp.Readier)
	return !ok || r.Ready(ctx)
}

// waitStage shows a queued job as waiting_for_ytdlp while no yt-dlp version
// is installed yet.
func (s *Service) waitStage(ctx context.Context, v View) View {
	if v.Stage == StageQueued && !s.ytdlpReady(ctx) {
		v.Stage = StageWaitingYtdlp
	}
	return v
}

// WakeAll wakes every idle worker, for example when yt-dlp becomes ready.
func (s *Service) WakeAll() {
	for range cap(s.wake) {
		s.signal()
	}
}

// signal wakes one idle worker.
func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// liveState returns a copy of a running job's in-memory state.
func (s *Service) liveState(id int64) *live {
	s.mu.Lock()
	a := s.active[id]
	s.mu.Unlock()
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	lv := a.live
	return &lv
}

// List returns a page of the user's jobs, newest first.
func (s *Service) List(ctx context.Context, userID int64, status string, page, pageSize int) ([]View, int, error) {
	rows, total, err := store.ListJobs(ctx, s.st.R, userID, status, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]int64, len(rows))
	for i, j := range rows {
		ids[i] = j.ID
	}
	files, err := store.JobFiles(ctx, s.st.R, ids...)
	if err != nil {
		return nil, 0, err
	}
	now := s.now()
	waiting := false
	for _, j := range rows {
		if j.Status == store.JobQueued {
			waiting = !s.ytdlpReady(ctx)
			break
		}
	}
	out := make([]View, len(rows))
	for i, j := range rows {
		out[i] = view(j, files[j.ID], s.liveState(j.ID), now)
		if waiting && out[i].Stage == StageQueued {
			out[i].Stage = StageWaitingYtdlp
		}
	}
	return out, total, nil
}

// Get returns one of the user's jobs.
func (s *Service) Get(ctx context.Context, userID, id int64) (View, error) {
	j, err := store.GetUserJob(ctx, s.st.R, id, userID)
	if err != nil {
		return View{}, notFound(err)
	}
	return s.viewOf(ctx, j)
}

// Thumbnail returns the small JPEG copy of the thumbnail of one of the
// user's jobs, or ErrNotFound when there is none.
func (s *Service) Thumbnail(ctx context.Context, userID, id int64) ([]byte, error) {
	b, err := store.GetJobThumbnail(ctx, s.st.R, id, userID)
	return b, notFound(err)
}

func (s *Service) viewOf(ctx context.Context, j store.Job) (View, error) {
	files, err := store.JobFiles(ctx, s.st.R, j.ID)
	if err != nil {
		return View{}, err
	}
	return s.waitStage(ctx, view(j, files[j.ID], s.liveState(j.ID), s.now())), nil
}

func notFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// Cancel stops a queued or running job. A running job's processes are
// killed; its status stays canceled.
func (s *Service) Cancel(ctx context.Context, userID, id int64) (View, error) {
	var j store.Job
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := store.CancelJob(ctx, tx, id, userID, store.NewTime(s.now())); err != nil {
			return err
		}
		var err error
		j, err = store.GetJob(ctx, tx, id)
		return err
	})
	switch {
	case errors.Is(err, store.ErrJobTerminal):
		return View{}, ErrJobFinished
	case errors.Is(err, store.ErrJobMoving):
		return View{}, ErrJobMoving
	case err != nil:
		return View{}, notFound(err)
	}
	// The worker re-checks the status after registering, so a job claimed
	// just before this commit is stopped either here or there.
	s.mu.Lock()
	if a := s.active[id]; a != nil {
		a.cancel(errUserCanceled)
	}
	s.mu.Unlock()
	v, err := s.viewOf(ctx, j)
	if err != nil {
		return View{}, err
	}
	s.hub.Publish(userID, EventJobUpdate, v)
	return v, nil
}

// Retry queues a failed or canceled job again, with the same options. The
// destination rules and the quota are checked again.
func (s *Service) Retry(ctx context.Context, req Requester, id int64) (View, error) {
	var j store.Job
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := store.GetUserJob(ctx, tx, id, req.UserID)
		if err != nil {
			return err
		}
		if cur.Status != store.JobFailed && cur.Status != store.JobCanceled {
			return ErrNotRetryable
		}
		if _, _, err := s.checkDestination(req, cur.Destination, cur.Subfolder.String); err != nil {
			return err
		}
		if err := s.checkQuota(ctx, tx, req.UserID, cur.Destination); err != nil {
			return err
		}
		if err := store.RequeueFinishedJob(ctx, tx, id, store.NewTime(s.now())); err != nil {
			return err
		}
		j, err = store.GetJob(ctx, tx, id)
		return err
	})
	if err != nil {
		return View{}, notFound(err)
	}
	s.signal()
	v := s.waitStage(ctx, view(j, nil, nil, s.now()))
	s.hub.Publish(req.UserID, EventJobUpdate, v)
	return v, nil
}

// Delete removes a terminal job and its device files. Files in host
// destinations are never touched.
func (s *Service) Delete(ctx context.Context, userID, id int64) error {
	var j store.Job
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		j, err = store.DeleteJob(ctx, tx, id, userID)
		return err
	})
	switch {
	case errors.Is(err, store.ErrJobActive):
		return ErrJobActive
	case err != nil:
		return notFound(err)
	}
	if j.Destination == store.DestinationDevice {
		s.removeDeviceFiles(j.UserID, j.ID)
	}
	return nil
}
