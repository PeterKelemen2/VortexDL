-- Profile images re-encoded by the Go backend (plan §3.7).
--
-- storage_version 1 marks Python-era rows: their original sits under
-- PROFILE_IMAGE_UPLOAD_DIR and is imported (re-encoded, metadata removed)
-- once at startup. Version 2 rows live under PROFILE_IMAGE_DIR as a master
-- and, once cropped, the avatar, thumbnail and preview sizes; mime_type is
-- the master's format. The original upload is never kept.
--
-- A user has at most one active image. The Python backend didn't enforce
-- that, so extra active rows keep only the newest.

-- +goose Up
ALTER TABLE user_images ADD COLUMN storage_version INTEGER NOT NULL DEFAULT 1;

UPDATE user_images SET is_active = 0
WHERE is_active = 1
  AND id NOT IN (SELECT MAX(id) FROM user_images WHERE is_active = 1 GROUP BY user_id);

CREATE UNIQUE INDEX ux_user_images_active ON user_images (user_id) WHERE is_active = 1;
CREATE INDEX ix_user_images_user_id ON user_images (user_id, created_at);
