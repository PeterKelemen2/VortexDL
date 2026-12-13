-- A small JPEG copy of the job's thumbnail, for the job list. It is made
-- together with the palette (migration 00007) and replaced the same way;
-- NULL when there is none (every job made before this migration).
--
-- +goose Up
ALTER TABLE jobs ADD COLUMN thumbnail BLOB;
