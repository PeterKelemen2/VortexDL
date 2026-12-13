package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/events"
	"github.com/PeterKelemen2/VortexDL/internal/jobs"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

func (h *handlers) jobRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /jobs/downloads", h.user(h.createJob))
	mux.HandleFunc("GET /jobs", h.user(h.listJobs))
	mux.HandleFunc("GET /jobs/usage", h.user(h.jobUsage))
	mux.HandleFunc("GET /jobs/{job_id}", h.user(h.getJob))
	mux.HandleFunc("DELETE /jobs/{job_id}", h.user(h.deleteJob))
	mux.HandleFunc("POST /jobs/{job_id}/cancel", h.user(h.cancelJob))
	mux.HandleFunc("POST /jobs/{job_id}/retry", h.user(h.retryJob))
	mux.HandleFunc("GET /jobs/{job_id}/files/{index}", h.user(h.downloadJobFile))
	mux.HandleFunc("GET /jobs/{job_id}/archive", h.user(h.downloadJobArchive))
	mux.HandleFunc("GET /jobs/{job_id}/thumbnail", h.user(h.jobThumbnail))
	mux.HandleFunc("GET /events", h.user(h.events))

	mux.HandleFunc("GET /destinations", h.admin(h.listDestinations))
	mux.HandleFunc("GET /destinations/{name}/browse", h.admin(h.browseDestination))
	mux.HandleFunc("POST /destinations/{name}/folders", h.admin(h.createDestinationFolder))
}

func requester(p *auth.Principal) jobs.Requester {
	return jobs.Requester{UserID: p.User.ID, Admin: p.IsAdmin()}
}

// jobError writes the response for a jobs service error.
func (h *handlers) jobError(w http.ResponseWriter, r *http.Request, err error) {
	var ve *jobs.ValidationError
	switch {
	case errors.As(err, &ve):
		writeValidation(w, ve.Fields)
	case errors.Is(err, jobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "No such job.")
	case errors.Is(err, jobs.ErrDestinationForbidden):
		writeError(w, http.StatusForbidden, "destination_forbidden", "Only admins can save to host folders.")
	case errors.Is(err, jobs.ErrDestinationNotFound):
		writeError(w, http.StatusNotFound, "destination_not_found", "No such destination.")
	case errors.Is(err, jobs.ErrQuotaExceeded):
		writeError(w, http.StatusConflict, "quota_exceeded", "Your downloads waiting on the server use up your quota. Save or delete some first.")
	case errors.Is(err, jobs.ErrJobMoving):
		writeError(w, http.StatusConflict, "job_finishing", "The files are already moving into the destination; the job can't be canceled now.")
	case errors.Is(err, jobs.ErrJobFinished):
		writeError(w, http.StatusConflict, "job_finished", "The job has already stopped.")
	case errors.Is(err, jobs.ErrJobActive):
		writeError(w, http.StatusConflict, "job_active", "Cancel the job before deleting it.")
	case errors.Is(err, jobs.ErrNotRetryable):
		writeError(w, http.StatusConflict, "job_not_retryable", "Only failed or canceled jobs can be retried.")
	case errors.Is(err, jobs.ErrJobNotFinished):
		writeError(w, http.StatusConflict, "job_not_finished", "The job hasn't finished.")
	case errors.Is(err, jobs.ErrFileExpired):
		writeError(w, http.StatusGone, "file_expired", "The file was deleted from the server after the retention period.")
	case errors.Is(err, jobs.ErrFileMissing):
		writeError(w, http.StatusGone, "file_missing", "The file is no longer on the server.")
	default:
		h.internalError(w, r, err)
	}
}

func pathID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id, err == nil && id > 0
}

type jobCreateRequest struct {
	URL         string         `json:"url"`
	Options     *ytdlp.Options `json:"options"`
	Destination string         `json:"destination"`
	Subfolder   *string        `json:"subfolder"`
}

func (h *handlers) createJob(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if ok, wait := h.deps.Limits.Download.Allow("user:" + strconv.FormatInt(p.User.ID, 10)); !ok {
		writeRateLimited(w, wait)
		return
	}
	var req jobCreateRequest
	if !readJSON(w, r, &req) {
		return
	}
	cr := jobs.CreateRequest{URL: req.URL, Destination: req.Destination}
	if req.Options != nil {
		cr.Options = *req.Options
	}
	if req.Subfolder != nil {
		cr.Subfolder = *req.Subfolder
	}
	v, err := h.deps.Jobs.Create(r.Context(), requester(p), cr)
	if err != nil {
		h.jobError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, v)
}

var jobStatuses = map[string]bool{
	store.JobQueued: true, store.JobRunning: true, store.JobFinished: true, store.JobFailed: true, store.JobCanceled: true,
}

// paging reads page and page_size.
func paging(r *http.Request, defSize, maxSize int) (page, size int, f fields) {
	f = fields{}
	page, size = 1, defSize
	if v := r.URL.Query().Get("page"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			f["page"] = "must be a whole number of at least 1"
		}
		page = n
	}
	if v := r.URL.Query().Get("page_size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxSize {
			f["page_size"] = "must be between 1 and " + strconv.Itoa(maxSize)
		}
		size = n
	}
	return page, size, f
}

type jobPage struct {
	Items    []jobs.View `json:"items"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

func (h *handlers) listJobs(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	page, size, f := paging(r, 20, 100)
	status := r.URL.Query().Get("status")
	if status != "" && !jobStatuses[status] {
		f["status"] = "must be queued, running, finished, failed or canceled"
	}
	if len(f) > 0 {
		writeValidation(w, f)
		return
	}
	items, total, err := h.deps.Jobs.List(r.Context(), p.User.ID, status, page, size)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, jobPage{Items: items, Total: total, Page: page, PageSize: size})
}

func (h *handlers) jobUsage(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	u, err := h.deps.Jobs.Usage(r.Context(), p.User.ID)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (h *handlers) getJob(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "job_id")
	if !ok {
		h.jobError(w, r, jobs.ErrNotFound)
		return
	}
	v, err := h.deps.Jobs.Get(r.Context(), p.User.ID, id)
	if err != nil {
		h.jobError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handlers) deleteJob(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "job_id")
	if !ok {
		h.jobError(w, r, jobs.ErrNotFound)
		return
	}
	if err := h.deps.Jobs.Delete(r.Context(), p.User.ID, id); err != nil {
		h.jobError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) cancelJob(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "job_id")
	if !ok {
		h.jobError(w, r, jobs.ErrNotFound)
		return
	}
	v, err := h.deps.Jobs.Cancel(r.Context(), p.User.ID, id)
	if err != nil {
		h.jobError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handlers) retryJob(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "job_id")
	if !ok {
		h.jobError(w, r, jobs.ErrNotFound)
		return
	}
	if ok, wait := h.deps.Limits.Download.Allow("user:" + strconv.FormatInt(p.User.ID, 10)); !ok {
		writeRateLimited(w, wait)
		return
	}
	v, err := h.deps.Jobs.Retry(r.Context(), requester(p), id)
	if err != nil {
		h.jobError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, v)
}

// attachment builds a Content-Disposition header; non-ASCII names are
// encoded as RFC 5987 filename*.
func attachment(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' || r == '"' {
			return '_'
		}
		return r
	}, name)
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return "attachment"
}

// servedType keeps the stored media type only for audio, video and images.
// Anything else is served as an opaque download.
func servedType(mt string) string {
	if strings.HasPrefix(mt, "video/") || strings.HasPrefix(mt, "audio/") || strings.HasPrefix(mt, "image/") {
		return mt
	}
	return "application/octet-stream"
}

// fileHeaders are set on every downloaded file: always an attachment, and
// sandboxed in case a browser renders it anyway.
func fileHeaders(w http.ResponseWriter, contentType, name string) {
	hd := w.Header()
	hd.Set("Content-Type", contentType)
	hd.Set("Content-Disposition", attachment(name))
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	hd.Set("Cache-Control", "private, no-cache")
}

func (h *handlers) downloadJobFile(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "job_id")
	index, err := strconv.Atoi(r.PathValue("index"))
	if !ok || err != nil || index < 0 {
		h.jobError(w, r, jobs.ErrNotFound)
		return
	}
	f, err := h.deps.Jobs.OpenFile(r.Context(), requester(p), id, index)
	if err != nil {
		h.jobError(w, r, err)
		return
	}
	defer f.Close()
	fileHeaders(w, servedType(f.MediaType), f.Name)
	// ServeContent handles Range (resumable downloads) and conditional requests.
	http.ServeContent(w, r, "", f.ModTime, f.File)
}

// jobThumbnail serves the small JPEG copy of a job's thumbnail. A retried
// job can get a new one under the same URL, so the browser revalidates it
// (ETag) instead of caching it for a time.
func (h *handlers) jobThumbnail(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "job_id")
	if !ok {
		h.jobError(w, r, jobs.ErrNotFound)
		return
	}
	b, err := h.deps.Jobs.Thumbnail(r.Context(), p.User.ID, id)
	if err != nil {
		h.jobError(w, r, err)
		return
	}
	sum := sha256.Sum256(b)
	hd := w.Header()
	hd.Set("Content-Type", "image/jpeg")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "private, no-cache")
	hd.Set("ETag", `"`+hex.EncodeToString(sum[:12])+`"`)
	// Opened directly as a page, the image can't run anything.
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

func (h *handlers) downloadJobArchive(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "job_id")
	if !ok {
		h.jobError(w, r, jobs.ErrNotFound)
		return
	}
	name, write, err := h.deps.Jobs.Archive(r.Context(), requester(p), id)
	if err != nil {
		h.jobError(w, r, err)
		return
	}
	fileHeaders(w, "application/zip", name)
	w.WriteHeader(http.StatusOK)
	if err := write(w); err != nil {
		if r.Context().Err() == nil {
			h.deps.Log.Warn("zip stream failed", "job_id", id, "err", err)
		}
		// Abort the connection so the browser reports a failed download
		// instead of saving a truncated zip as complete.
		panic(http.ErrAbortHandler)
	}
}

// sseHeartbeat is the interval of keep-alive comments and session checks.
var sseHeartbeat = 20 * time.Second

type sseReady struct {
	ServerVersion string `json:"server_version"`
}

// events streams Server-Sent Events. The session is checked again on every
// heartbeat, so a revoked session (from any device, or the CLI) ends the
// stream with session_revoked within one interval.
func (h *handlers) events(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	rc := http.NewResponseController(w)
	hd := w.Header()
	hd.Set("Content-Type", "text/event-stream")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Accel-Buffering", "no") // nginx and similar proxies

	sub := h.deps.Hub.Subscribe(p.User.ID, p.IsAdmin())
	defer h.deps.Hub.Unsubscribe(sub)
	// A role change between this request's authentication and Subscribe
	// would miss Hub.Recheck, so the session is checked once more now.
	token := auth.TokenFromRequest(r)
	if cur, err := h.deps.Sessions.Authenticate(r.Context(), token); err != nil {
		h.deps.Hub.SetAdmin(sub, false)
		sub.Recheck <- struct{}{} // the loop below ends the stream
	} else {
		h.deps.Hub.SetAdmin(sub, cur.IsAdmin())
	}

	write := func(b []byte) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := w.Write(b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	ready, _ := events.Frame("ready", sseReady{ServerVersion: h.deps.Version})
	if !write(append([]byte("retry: 5000\n\n"), ready...)) {
		return
	}

	tick := time.NewTicker(sseHeartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case frame, ok := <-sub.C:
			if !ok {
				return // too far behind, or shutting down: the client reconnects
			}
			if !write(frame) {
				return
			}
		case <-sub.Recheck:
			cur, err := h.deps.Sessions.Authenticate(r.Context(), token)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					frame, _ := events.Frame("session_revoked", struct{}{})
					write(frame)
				}
				return
			}
			h.deps.Hub.SetAdmin(sub, cur.IsAdmin())
		case <-tick.C:
			cur, err := h.deps.Sessions.Authenticate(r.Context(), token)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					frame, _ := events.Frame("session_revoked", struct{}{})
					write(frame)
				}
				return
			}
			h.deps.Hub.SetAdmin(sub, cur.IsAdmin())
			if !write([]byte(": ping\n\n")) {
				return
			}
		}
	}
}
