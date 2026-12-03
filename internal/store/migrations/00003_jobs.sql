-- Jobs for the Go worker pool and device downloads.
--
-- 1. New job columns. Options stay in the legacy `payload` JSON and the
--    title, uploader and similar stay in `result`, as before.
-- 2. job_files lists every file a job produced (playlists included), with
--    paths relative to the job's folder, never absolute server paths.
-- 3. Unfinished jobs that were meant for a remote machine can't run any more
--    (SSH delivery was removed), so they fail with an explanation.
--
-- +goose Up
ALTER TABLE jobs ADD COLUMN destination VARCHAR(64) NOT NULL DEFAULT 'device';
ALTER TABLE jobs ADD COLUMN subfolder TEXT;
ALTER TABLE jobs ADD COLUMN error_code VARCHAR(64);
ALTER TABLE jobs ADD COLUMN ytdlp_version VARCHAR(64);
ALTER TABLE jobs ADD COLUMN files_expire_at DATETIME;
ALTER TABLE jobs ADD COLUMN files_deleted_at DATETIME;

UPDATE jobs
SET status = 'failed',
    error_code = 'destination_unavailable',
    error = 'Delivery to remote machines was removed in VortexDL 2. Download again to your device or a host folder.',
    finished_at = strftime('%Y-%m-%d %H:%M:%f000', 'now')
WHERE destination_type = 'remote' AND status IN ('queued', 'running');

CREATE TABLE job_files (
	id INTEGER NOT NULL,
	job_id INTEGER NOT NULL,
	idx INTEGER NOT NULL,
	path TEXT NOT NULL,
	size_bytes INTEGER NOT NULL,
	media_type VARCHAR(127),
	PRIMARY KEY (id),
	CONSTRAINT uq_job_files_job_idx UNIQUE (job_id, idx),
	FOREIGN KEY(job_id) REFERENCES jobs (id) ON DELETE CASCADE
);

CREATE INDEX ix_jobs_user_id_id ON jobs (user_id, id DESC);
CREATE INDEX ix_jobs_files_expire_at ON jobs (files_expire_at)
	WHERE files_expire_at IS NOT NULL AND files_deleted_at IS NULL;
