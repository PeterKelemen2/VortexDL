package jobs

import (
	"database/sql"
	"encoding/json"
	"path"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/media"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

// View is the Job schema of api/openapi.yaml. The same JSON goes out in
// responses and in job_update events.
type View struct {
	ID              int64         `json:"id"`
	Status          string        `json:"status"`
	Stage           string        `json:"stage"`
	URL             string        `json:"url"`
	Options         ytdlp.Options `json:"options"`
	Destination     string        `json:"destination"`
	Subfolder       *string       `json:"subfolder"`
	Progress        ProgressView  `json:"progress"`
	Title           *string       `json:"title"`
	Uploader        *string       `json:"uploader"`
	DurationSeconds *float64      `json:"duration_seconds"`
	SourceURL       *string       `json:"source_url"`
	// Palette holds up to 4 "#rrggbb" colours from the thumbnail, the most
	// representative first. Empty while unknown.
	Palette []string `json:"palette"`
	// HasThumbnail: GET /jobs/{id}/thumbnail serves a small copy of it.
	HasThumbnail  bool          `json:"has_thumbnail"`
	Files         []FileView    `json:"files"`
	FilesExpireAt *time.Time    `json:"files_expire_at"`
	Error         *ErrorView    `json:"error"`
	Warnings      []WarningView `json:"warnings"`
	YtdlpVersion  *string       `json:"ytdlp_version"`
	CreatedAt     time.Time     `json:"created_at"`
	StartedAt     *time.Time    `json:"started_at"`
	FinishedAt    *time.Time    `json:"finished_at"`
}

// ProgressView is the JobProgress schema.
type ProgressView struct {
	Percent         int      `json:"percent"`
	DownloadedBytes *int64   `json:"downloaded_bytes"`
	TotalBytes      *int64   `json:"total_bytes"`
	SpeedBps        *float64 `json:"speed_bps"`
	EtaSeconds      *int64   `json:"eta_seconds"`
	PlaylistIndex   *int     `json:"playlist_index"`
	PlaylistCount   *int     `json:"playlist_count"`
}

// FileView is the JobFile schema.
type FileView struct {
	Index        int     `json:"index"`
	Name         string  `json:"name"`
	SizeBytes    int64   `json:"size_bytes"`
	MediaType    *string `json:"media_type"`
	RelativePath *string `json:"relative_path"`
	Available    bool    `json:"available"`
}

// ErrorView is the JobError schema.
type ErrorView struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WarningView is the JobWarning schema: something that went wrong in a job
// that still finished, such as a playlist entry that was skipped.
type WarningView struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Warning codes (JobWarning.code in the API).
const (
	// WarnEntrySkipped: a playlist entry couldn't be downloaded (private,
	// deleted, blocked in the region, ...). One per entry, up to a limit.
	WarnEntrySkipped = "entry_skipped"
	// WarnFileTooLarge: at least one playlist entry was over the size limit.
	WarnFileTooLarge = "file_too_large"
)

// Stages (JobStage in the API).
const (
	StageQueued         = "queued"
	StageWaitingYtdlp   = "waiting_for_ytdlp"
	StageDownloading    = ytdlp.StageDownloading
	StagePostprocessing = ytdlp.StagePostprocessing
	StageMoving         = "moving"
	StageDone           = "done"
)

// payload is the jobs.payload JSON: the URL and the options. The two legacy
// fields are read from jobs the Python backend created.
type payload struct {
	URL string `json:"url"`
	ytdlp.Options
	EmbedMusicMetadata bool `json:"embed_music_metadata,omitempty"`
	WriteThumbnail     bool `json:"write_thumbnail,omitempty"`
}

func decodePayload(s string) (payload, error) {
	var p payload
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		return payload{}, err
	}
	p.EmbedMetadata = p.EmbedMetadata || p.EmbedMusicMetadata
	p.EmbedThumbnail = p.EmbedThumbnail || p.WriteThumbnail
	p.EmbedMusicMetadata, p.WriteThumbnail = false, false
	p.Options = p.Options.WithDefaults()
	return p, nil
}

// result is the jobs.result JSON. The Python backend used the same keys
// (plus an absolute "filepath", which is never read).
type result struct {
	Title         string   `json:"title,omitempty"`
	Uploader      string   `json:"uploader,omitempty"`
	Duration      *float64 `json:"duration,omitempty"`
	WebpageURL    string   `json:"webpage_url,omitempty"`
	PlaylistTitle string   `json:"playlist_title,omitempty"`
	// Warnings of a finished job (the Python backend had none).
	Warnings []WarningView `json:"warnings,omitempty"`
}

// live is the in-memory state of a running job.
type live struct {
	stage    string
	progress ytdlp.Progress
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func timePtr(t store.Time) *time.Time {
	u := t.UTC()
	return &u
}

func optTime(t sql.Null[store.Time]) *time.Time {
	if !t.Valid {
		return nil
	}
	return timePtr(t.V)
}

// decodePalette reads the jobs.palette JSON. Anything that isn't a list of
// "#rrggbb" colours counts as unknown.
func decodePalette(s sql.NullString) []string {
	var p []string
	if !s.Valid || json.Unmarshal([]byte(s.String), &p) != nil || len(p) > media.PaletteSize {
		return []string{}
	}
	for _, c := range p {
		if !validColour(c) {
			return []string{}
		}
	}
	return p
}

func validColour(c string) bool {
	if len(c) != 7 || c[0] != '#' {
		return false
	}
	for _, r := range c[1:] {
		if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f') {
			return false
		}
	}
	return true
}

// filesAvailable reports whether a finished job's files can still be
// served. Device files expire; files in a host destination don't.
func filesAvailable(j store.Job, now time.Time) bool {
	if j.Status != store.JobFinished || j.FilesDeletedAt.Valid {
		return false
	}
	return !j.FilesExpireAt.Valid || j.FilesExpireAt.V.After(now)
}

// view builds the API representation of a job.
func view(j store.Job, files []store.JobFile, lv *live, now time.Time) View {
	v := View{
		ID:           j.ID,
		Status:       j.Status,
		Destination:  j.Destination,
		Subfolder:    strPtr(j.Subfolder.String),
		Files:        []FileView{},
		Warnings:     []WarningView{},
		Palette:      decodePalette(j.Palette),
		HasThumbnail: j.HasThumbnail,
		YtdlpVersion: strPtr(j.YtdlpVersion.String),
		CreatedAt:    j.CreatedAt.UTC(),
		StartedAt:    optTime(j.StartedAt),
		FinishedAt:   optTime(j.FinishedAt),
		Progress:     ProgressView{Percent: min(max(j.Progress, 0), 100)},
	}
	if p, err := decodePayload(j.Payload.String); err == nil {
		v.URL, v.Options = p.URL, p.Options
	} else {
		v.Options = ytdlp.Options{}.WithDefaults()
	}
	var r result
	if j.Result.Valid && json.Unmarshal([]byte(j.Result.String), &r) == nil {
		v.Title = strPtr(r.Title)
		if r.PlaylistTitle != "" {
			v.Title = &r.PlaylistTitle
		}
		v.Uploader = strPtr(r.Uploader)
		v.DurationSeconds = r.Duration
		v.SourceURL = strPtr(r.WebpageURL)
		if j.Status == store.JobFinished && len(r.Warnings) > 0 {
			v.Warnings = r.Warnings
		}
	}

	switch j.Status {
	case store.JobQueued:
		v.Stage = StageQueued
		v.Progress.Percent = 0
	case store.JobRunning:
		v.Stage = StageDownloading
		if j.Stage.String == store.StageMoving {
			v.Stage = StageMoving
		}
		if lv != nil {
			if lv.stage != "" {
				v.Stage = lv.stage
			}
			p := lv.progress
			v.Progress = ProgressView{
				Percent: p.Percent, DownloadedBytes: p.Downloaded, TotalBytes: p.Total, SpeedBps: p.Speed,
				EtaSeconds: p.ETA, PlaylistIndex: p.PlaylistIndex, PlaylistCount: p.PlaylistCount,
			}
		}
	default:
		v.Stage = StageDone
	}
	if j.Status == store.JobFinished {
		v.Progress.Percent = 100
	}
	if j.Status == store.JobFailed {
		code := j.ErrorCode.String
		if code == "" {
			code = "download_failed" // Python-era failures have only a message
		}
		msg := j.Error.String
		if msg == "" {
			msg = "The download failed."
		}
		v.Error = &ErrorView{Code: code, Message: msg}
	}

	device := j.Destination == store.DestinationDevice
	available := filesAvailable(j, now)
	for _, f := range files {
		fv := FileView{
			Index: f.Index, Name: path.Base(f.Path), SizeBytes: f.Size, MediaType: strPtr(f.MediaType.String),
			Available: available,
		}
		if !device {
			fv.RelativePath = &f.Path
		}
		v.Files = append(v.Files, fv)
	}
	if device && len(files) > 0 && j.FilesExpireAt.Valid {
		v.FilesExpireAt = timePtr(j.FilesExpireAt.V)
	}
	return v
}
