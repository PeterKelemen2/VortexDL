-- A few colours taken from the job's thumbnail, so the UI can tint the job.
-- A JSON array of "#rrggbb" strings, most representative first; NULL when
-- unknown (every job made before this migration).
--
-- +goose Up
ALTER TABLE jobs ADD COLUMN palette TEXT;
