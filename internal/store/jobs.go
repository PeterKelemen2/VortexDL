package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Job statuses.
const (
	JobQueued   = "queued"
	JobRunning  = "running"
	JobFinished = "finished"
	JobFailed   = "failed"
	JobCanceled = "canceled"
)

// DestinationDevice is the per-user device download area.
const DestinationDevice = "device"

// Job is a jobs row. Payload holds the URL and options as JSON, Result the
// metadata yt-dlp reported (title, uploader, …) as JSON.
type Job struct {
	ID             int64
	UserID         int64
	Status         string
	Payload        sql.NullString
	Result         sql.NullString
	Error          sql.NullString
	ErrorCode      sql.NullString
	Progress       int
	Destination    string
	Subfolder      sql.NullString
	YtdlpVersion   sql.NullString
	CreatedAt      Time
	StartedAt      sql.Null[Time]
	FinishedAt     sql.Null[Time]
	FilesExpireAt  sql.Null[Time]
	FilesDeletedAt sql.Null[Time]
	// Stage is "moving" while files move into a host destination, else NULL.
	Stage sql.NullString
	// Palette is a JSON array of "#rrggbb" colours from the thumbnail, or
	// NULL when unknown.
	Palette sql.NullString
	// HasThumbnail reports whether a copy of the thumbnail is stored. The
	// image itself is read only by GetJobThumbnail.
	HasThumbnail bool
}

// Terminal reports whether the job has stopped for good.
func (j Job) Terminal() bool {
	return j.Status == JobFinished || j.Status == JobFailed || j.Status == JobCanceled
}

// JobFile is a job_files row. Path is slash-separated and relative to the
// job's folder (device jobs) or the destination root (host jobs).
type JobFile struct {
	JobID     int64
	Index     int
	Path      string
	Size      int64
	MediaType sql.NullString
}

const jobCols = `id, user_id, status, payload, result, error, error_code, progress, destination,
	subfolder, ytdlp_version, created_at, started_at, finished_at, files_expire_at, files_deleted_at, stage, palette,
	thumbnail IS NOT NULL`

func jobDest(j *Job) []any {
	return []any{&j.ID, &j.UserID, &j.Status, &j.Payload, &j.Result, &j.Error, &j.ErrorCode, &j.Progress,
		&j.Destination, &j.Subfolder, &j.YtdlpVersion, &j.CreatedAt, &j.StartedAt, &j.FinishedAt,
		&j.FilesExpireAt, &j.FilesDeletedAt, &j.Stage, &j.Palette, &j.HasThumbnail}
}

func scanJobs(rows *sql.Rows) ([]Job, error) {
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var j Job
		if err := rows.Scan(jobDest(&j)...); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// NewJob holds the fields of a job to insert.
type NewJob struct {
	UserID      int64
	Payload     string
	Destination string
	Subfolder   string
	Now         Time
}

// InsertJob inserts a queued download job and returns its ID.
func InsertJob(ctx context.Context, q Querier, j NewJob) (int64, error) {
	// destination_type is the Python-era column; 'local' keeps old code happy.
	res, err := q.ExecContext(ctx, `INSERT INTO jobs
		(user_id, job_type, status, payload, progress, created_at, destination_type, destination, subfolder)
		VALUES (?, 'download', 'queued', ?, 0, ?, 'local', ?, ?)`,
		j.UserID, j.Payload, j.Now, j.Destination, nullString(j.Subfolder))
	if err != nil {
		return 0, fmt.Errorf("insert job: %w", err)
	}
	return res.LastInsertId()
}

// GetJob returns a job by ID.
func GetJob(ctx context.Context, q Querier, id int64) (Job, error) {
	var j Job
	err := q.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id).Scan(jobDest(&j)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

// GetUserJob returns a job by ID if userID owns it.
func GetUserJob(ctx context.Context, q Querier, id, userID int64) (Job, error) {
	j, err := GetJob(ctx, q, id)
	if err == nil && j.UserID != userID {
		return Job{}, ErrNotFound
	}
	return j, err
}

// ListJobs returns a page of the user's jobs, newest first, and the total.
// An empty status means all statuses.
func ListJobs(ctx context.Context, q Querier, userID int64, status string, limit, offset int) ([]Job, int, error) {
	where, args := `user_id = ?`, []any{userID}
	if status != "" {
		where += ` AND status = ?`
		args = append(args, status)
	}
	var total int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	jobs, err := scanJobs(rows)
	return jobs, total, err
}

// JobFiles returns the files of the given jobs, keyed by job ID and ordered
// by index.
func JobFiles(ctx context.Context, q Querier, jobIDs ...int64) (map[int64][]JobFile, error) {
	out := make(map[int64][]JobFile, len(jobIDs))
	if len(jobIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(jobIDs))
	for i, id := range jobIDs {
		args[i] = id
	}
	rows, err := q.QueryContext(ctx, `SELECT job_id, idx, path, size_bytes, media_type FROM job_files
		WHERE job_id IN (?`+strings.Repeat(",?", len(jobIDs)-1)+`) ORDER BY job_id, idx`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f JobFile
		if err := rows.Scan(&f.JobID, &f.Index, &f.Path, &f.Size, &f.MediaType); err != nil {
			return nil, err
		}
		out[f.JobID] = append(out[f.JobID], f)
	}
	return out, rows.Err()
}

// ClaimJob moves the oldest queued job to running and returns it, or
// ErrNotFound when the queue is empty.
func ClaimJob(ctx context.Context, q Querier, now Time) (Job, error) {
	var j Job
	err := q.QueryRowContext(ctx, `UPDATE jobs SET status = 'running', started_at = ?, progress = 0, stage = NULL
		WHERE id = (SELECT id FROM jobs WHERE status = 'queued' ORDER BY id LIMIT 1)
		RETURNING `+jobCols, now).Scan(jobDest(&j)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

// RequeueRunningJobs puts every running job back in the queue. It runs at
// startup, when no worker can own a running job.
func RequeueRunningJobs(ctx context.Context, q Querier) (int64, error) {
	res, err := q.ExecContext(ctx, `UPDATE jobs SET status = 'queued', started_at = NULL, progress = 0, stage = NULL WHERE status = 'running'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RequeueJob puts one running job back in the queue (used at shutdown).
func RequeueJob(ctx context.Context, q Querier, id int64) error {
	return execOne(ctx, q, `UPDATE jobs SET status = 'queued', started_at = NULL, progress = 0, stage = NULL
		WHERE id = ? AND status = 'running'`, id)
}

// SetJobYtdlpVersion records the yt-dlp version a running job uses.
func SetJobYtdlpVersion(ctx context.Context, q Querier, id int64, version string) error {
	_, err := q.ExecContext(ctx, `UPDATE jobs SET ytdlp_version = ? WHERE id = ?`, nullString(version), id)
	return err
}

// SetJobCover stores the colours of a running job's thumbnail (a JSON
// array, or "" to keep the stored ones) and a small JPEG copy of it. It
// returns ErrNotFound if the job is no longer running.
func SetJobCover(ctx context.Context, q Querier, id int64, palette string, thumbnail []byte) error {
	return execOne(ctx, q, `UPDATE jobs SET palette = coalesce(?, palette), thumbnail = ?
		WHERE id = ? AND status = 'running'`, nullString(palette), thumbnail, id)
}

// GetJobThumbnail returns the stored thumbnail copy of userID's job, or
// ErrNotFound when the job doesn't exist, isn't theirs or has none.
func GetJobThumbnail(ctx context.Context, q Querier, id, userID int64) ([]byte, error) {
	var b []byte
	err := q.QueryRowContext(ctx, `SELECT thumbnail FROM jobs WHERE id = ? AND user_id = ? AND thumbnail IS NOT NULL`,
		id, userID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

// JobOutcome is what a finished job stores.
type JobOutcome struct {
	Result        string
	Files         []JobFile
	FilesExpireAt sql.Null[Time]
	Now           Time
}

// FinishJob marks a running job finished and stores its files. It returns
// ErrNotFound if the job is no longer running (canceled meanwhile), so a
// cancel is never overwritten.
func FinishJob(ctx context.Context, q Querier, id int64, o JobOutcome) error {
	if err := execOne(ctx, q, `UPDATE jobs SET status = 'finished', progress = 100, result = ?, stage = NULL,
		error = NULL, error_code = NULL, finished_at = ?, files_expire_at = ?, files_deleted_at = NULL
		WHERE id = ? AND status = 'running'`, nullString(o.Result), o.Now, o.FilesExpireAt, id); err != nil {
		return err
	}
	for _, f := range o.Files {
		if _, err := q.ExecContext(ctx, `INSERT INTO job_files (job_id, idx, path, size_bytes, media_type) VALUES (?, ?, ?, ?, ?)`,
			id, f.Index, f.Path, f.Size, f.MediaType); err != nil {
			return fmt.Errorf("insert job file: %w", err)
		}
	}
	return nil
}

// FailJob marks a running job failed. Like FinishJob, it returns
// ErrNotFound if the job is no longer running.
func FailJob(ctx context.Context, q Querier, id int64, code, message, result string, now Time) error {
	return execOne(ctx, q, `UPDATE jobs SET status = 'failed', stage = NULL, error_code = ?, error = ?,
		result = coalesce(?, result), finished_at = ?
		WHERE id = ? AND status = 'running'`, code, message, nullString(result), now, id)
}

// CancelJob cancels a queued or running job of userID and returns the
// status it had. A job in a terminal state is returned unchanged with
// ErrJobTerminal.
func CancelJob(ctx context.Context, q Querier, id, userID int64, now Time) (prev string, err error) {
	j, err := GetUserJob(ctx, q, id, userID)
	if err != nil {
		return "", err
	}
	if j.Terminal() {
		return j.Status, ErrJobTerminal
	}
	if j.Stage.String == StageMoving {
		return j.Status, ErrJobMoving
	}
	err = execOne(ctx, q, `UPDATE jobs SET status = 'canceled', finished_at = ?
		WHERE id = ? AND status IN ('queued', 'running') AND stage IS NULL`, now, id)
	return j.Status, err
}

// StageMoving is the stored stage while files move into a destination.
const StageMoving = "moving"

// ErrJobMoving is returned when a job is moving files and can't be canceled.
var ErrJobMoving = errors.New("job is moving its files")

// MarkJobMoving records that a running job starts moving files into a
// destination. It returns ErrNotFound if the job was canceled meanwhile.
func MarkJobMoving(ctx context.Context, q Querier, id int64) error {
	return execOne(ctx, q, `UPDATE jobs SET stage = 'moving' WHERE id = ? AND status = 'running'`, id)
}

// ErrJobTerminal is returned when a job has already stopped.
var ErrJobTerminal = errors.New("job already finished")

// ErrJobActive is returned when a job is still queued or running.
var ErrJobActive = errors.New("job still active")

// RequeueFinishedJob resets a failed or canceled job to queued.
func RequeueFinishedJob(ctx context.Context, q Querier, id int64, now Time) error {
	return execOne(ctx, q, `UPDATE jobs SET status = 'queued', stage = NULL, progress = 0, result = NULL, error = NULL,
		error_code = NULL, ytdlp_version = NULL, started_at = NULL, finished_at = NULL, created_at = ?,
		files_expire_at = NULL, files_deleted_at = NULL
		WHERE id = ? AND status IN ('failed', 'canceled')`, now, id)
}

// DeleteJob deletes a terminal job of userID (its files rows go with it).
func DeleteJob(ctx context.Context, q Querier, id, userID int64) (Job, error) {
	j, err := GetUserJob(ctx, q, id, userID)
	if err != nil {
		return Job{}, err
	}
	if !j.Terminal() {
		return j, ErrJobActive
	}
	return j, execOne(ctx, q, `DELETE FROM jobs WHERE id = ?`, id)
}

// DeviceBytesInUse sums the sizes of the user's device files that are
// still kept on the server.
func DeviceBytesInUse(ctx context.Context, q Querier, userID int64) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT coalesce(sum(f.size_bytes), 0)
		FROM job_files f JOIN jobs j ON j.id = f.job_id
		WHERE j.user_id = ? AND j.destination = 'device' AND j.status = 'finished' AND j.files_deleted_at IS NULL`,
		userID).Scan(&n)
	return n, err
}

// ExpiredDeviceJob identifies a device job whose files are due for deletion.
type ExpiredDeviceJob struct{ ID, UserID int64 }

// ExpiredDeviceJobs lists device jobs whose files expired at or before now.
func ExpiredDeviceJobs(ctx context.Context, q Querier, now Time) ([]ExpiredDeviceJob, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, user_id FROM jobs
		WHERE files_expire_at IS NOT NULL AND files_deleted_at IS NULL AND files_expire_at <= ? AND destination = 'device'`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExpiredDeviceJob
	for rows.Next() {
		var e ExpiredDeviceJob
		if err := rows.Scan(&e.ID, &e.UserID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MarkJobFilesDeleted records that a job's device files are gone.
func MarkJobFilesDeleted(ctx context.Context, q Querier, id int64, now Time) error {
	_, err := q.ExecContext(ctx, `UPDATE jobs SET files_deleted_at = ? WHERE id = ? AND files_deleted_at IS NULL`, now, id)
	return err
}

// KeptDeviceJobs returns the IDs of device jobs, by user, whose files should
// still be on disk. The janitor removes every other folder.
func KeptDeviceJobs(ctx context.Context, q Querier) (map[int64]map[int64]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT user_id, id FROM jobs
		WHERE destination = 'device' AND status = 'finished' AND files_deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[int64]bool{}
	for rows.Next() {
		var uid, id int64
		if err := rows.Scan(&uid, &id); err != nil {
			return nil, err
		}
		if out[uid] == nil {
			out[uid] = map[int64]bool{}
		}
		out[uid][id] = true
	}
	return out, rows.Err()
}

// RunningYtdlpVersions returns the yt-dlp versions that running jobs use.
func RunningYtdlpVersions(ctx context.Context, q Querier) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT ytdlp_version FROM jobs WHERE status = 'running' AND ytdlp_version IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out[v] = true
	}
	return out, rows.Err()
}
